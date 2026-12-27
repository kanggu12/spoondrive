// Package mcp speaks the Model Context Protocol over standard input and output: JSON-RPC 2.0, one
// message on a line, with a list of tools and a way to call them. It knows nothing of what the tools do.
package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
)

// The revisions of the protocol come in two kinds. Since 2026-07-28 every request says by itself which
// revision it is of. Before, a client opened with initialize, and the answer held for the connection.
// Clients of both kinds are in use, and each request is answered in the way it was asked.
const (
	modern = "2026-07-28"
	// legacy is the newest of the revisions that open with initialize.
	legacy = "2025-11-25"
)

// older are the revisions that open with initialize. For a server that has only tools they differ in
// batches, which the first two of them had.
var older = []string{legacy, "2025-06-18", "2025-03-26", "2024-11-05"}

// supported are all revisions, the newest first.
var supported = append([]string{modern}, older...)

// What a modern request says about itself is under these names.
const (
	metaVersion      = "io.modelcontextprotocol/protocolVersion"
	metaCapabilities = "io.modelcontextprotocol/clientCapabilities"
	metaServer       = "io.modelcontextprotocol/serverInfo"
)

// The errors of JSON-RPC and of the protocol.
const (
	notJSON        = -32700
	notRequest     = -32600
	noMethod       = -32601
	wrongParams    = -32602
	internal       = -32603
	unknownVersion = -32022
)

// Server is a set of tools with a name.
type Server struct {
	Name, Version string
	// About tells a model what all of this is. Clients show it before anything else.
	About string
	Tools []Tool
	// Broke is told when a tool panics.
	Broke func(tool string, why any)
}

// message is what a client sends: a request, a notification (without an id), or an answer.
type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
	Result  json.RawMessage `json:"result"`
	Error   json.RawMessage `json:"error"`
}

// asks says whether a message wants an answer.
func (m *message) asks() bool { return m.Method != "" && len(m.ID) > 0 }

// params are the parts of a request that matter here.
type params struct {
	Meta      map[string]json.RawMessage `json:"_meta"`
	Version   string                     `json:"protocolVersion"`
	Name      string                     `json:"name"`
	Arguments json.RawMessage            `json:"arguments"`
	RequestID json.RawMessage            `json:"requestId"`
}

// version is the revision that a modern request says it is of, or "".
func (p *params) version() (v string) {
	_ = json.Unmarshal(p.Meta[metaVersion], &v)
	return v
}

type reply struct {
	JSONRPC string `json:"jsonrpc"`
	// ID is left out when it could not be read.
	ID     json.RawMessage `json:"id,omitempty"`
	Result map[string]any  `json:"result,omitempty"`
	Error  *fault          `json:"error,omitempty"`
}

// fault is an error of the protocol. What goes wrong inside a tool is a result of the tool.
type fault struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func refuse(id json.RawMessage, code int, text string) *reply {
	return &reply{JSONRPC: "2.0", ID: id, Error: &fault{Code: code, Message: text}}
}

// read takes a message apart. The reply is the answer to give when it is none.
func read(raw []byte) (*message, *params, *reply) {
	var m message
	if !json.Valid(raw) {
		return nil, nil, refuse(nil, notJSON, "The message is not JSON.")
	}
	err := json.Unmarshal(raw, &m)
	m.ID = bytes.TrimSpace(m.ID)
	if err != nil || m.JSONRPC != "2.0" || m.Method == "" && m.Result == nil && m.Error == nil || !validID(m.ID) {
		return nil, nil, refuse(nil, notRequest, "The message is not a JSON-RPC 2.0 request.")
	}
	var p params
	if len(m.Params) > 0 && json.Unmarshal(m.Params, &p) != nil {
		return nil, nil, refuse(m.ID, wrongParams, "The parameters are not what "+m.Method+" takes.")
	}
	return &m, &p, nil
}

// validID says whether an id is one that the protocol has: a text, a number, or none.
func validID(id json.RawMessage) bool {
	return len(id) == 0 || id[0] == '"' || id[0] == '-' || id[0] >= '0' && id[0] <= '9'
}

// isModern says in which of the two ways a request was asked.
func isModern(m *message, p *params) bool {
	v := p.version()
	return v != "" && !slices.Contains(older, v) || v == "" && m.Method == "server/discover"
}

// checkModern looks at what a modern request has to say of itself.
func checkModern(m *message, p *params) *reply {
	switch v := p.version(); {
	case v == "":
		return refuse(m.ID, wrongParams, "The request's _meta does not say its "+metaVersion+".")
	case v != modern:
		r := refuse(m.ID, unknownVersion, "Unsupported protocol version")
		r.Error.Data = map[string]any{"supported": supported, "requested": v}
		return r
	}
	if c := bytes.TrimSpace(p.Meta[metaCapabilities]); len(c) == 0 || c[0] != '{' {
		return refuse(m.ID, wrongParams, "The request's _meta does not say its "+metaCapabilities+".")
	}
	return nil
}

// answer does what a request asks.
func (s *Server) answer(ctx context.Context, m *message, p *params) *reply {
	now := isModern(m, p)
	if now {
		if bad := checkModern(m, p); bad != nil {
			return bad
		}
	}
	// The list of the tools stays the same for as long as this runs.
	can := map[string]any{"tools": map[string]any{}}
	info := map[string]any{"name": s.Name, "title": s.Name, "version": s.Version}
	var result map[string]any
	switch {
	case m.Method == "initialize" && !now:
		v := p.Version
		if !slices.Contains(older, v) {
			v = legacy
		}
		result = map[string]any{"protocolVersion": v, "capabilities": can, "serverInfo": info, "instructions": s.About}
	case m.Method == "ping" && !now:
		result = map[string]any{}
	case m.Method == "server/discover" && now:
		result = map[string]any{"supportedVersions": supported, "capabilities": can, "instructions": s.About}
	case m.Method == "tools/list":
		all := make([]map[string]any, 0, len(s.Tools))
		for _, t := range s.Tools {
			all = append(all, t.listed())
		}
		result = map[string]any{"tools": all}
	case m.Method == "tools/call":
		at := slices.IndexFunc(s.Tools, func(t Tool) bool { return t.Name == p.Name })
		if at < 0 {
			return refuse(m.ID, wrongParams, "Unknown tool: "+p.Name)
		}
		result = s.call(ctx, &s.Tools[at], p.Arguments)
	default:
		return refuse(m.ID, noMethod, "There is no method "+m.Method+".")
	}
	if now {
		result["resultType"] = "complete"
		result["_meta"] = map[string]any{metaServer: info}
		if m.Method != "tools/call" {
			result["ttlMs"], result["cacheScope"] = 300_000, "private"
		}
	}
	return &reply{JSONRPC: "2.0", ID: m.ID, Result: result}
}

// call runs a tool. The answer is JSON, and so is what went wrong.
func (s *Server) call(ctx context.Context, t *Tool, arguments json.RawMessage) (result map[string]any) {
	fail := func(why any) map[string]any {
		return map[string]any{"content": []any{text(short(why))}, "isError": true}
	}
	defer func() {
		// A mistake in one tool ends that call, and not the calls beside it.
		if why := recover(); why != nil {
			if s.Broke != nil {
				s.Broke(t.Name, why)
			}
			result = fail(map[string]string{"error": fmt.Sprint("the tool broke: ", why)})
		}
	}()
	given, err := t.take(arguments)
	if err != nil {
		return fail(map[string]string{"error": err.Error(), "kind": "usage"})
	}
	from := 0
	if t.Rows {
		from = given.Number("offset", 0)
	}
	answer, notes, err := t.Do(ctx, given)
	if err != nil {
		var told interface{ Told() any }
		if errors.As(err, &told) {
			return fail(told.Told())
		}
		return fail(map[string]string{"error": err.Error()})
	}
	said := short(answer)
	if t.Rows {
		said = rows(answer, from)
	}
	content := []any{text(said)}
	for _, note := range notes {
		content = append(content, text(note))
	}
	return map[string]any{"content": content}
}

func text(s string) map[string]any { return map[string]any{"type": "text", "text": s} }

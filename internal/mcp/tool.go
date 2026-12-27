package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Tool is one thing that a client can call.
type Tool struct {
	Name, Title string
	// About tells a model what the tool does.
	About string
	// Reads is a tool that changes nothing, and Destroys one that takes something away or stops
	// something. Repeats is one that does nothing more the second time. Outside is one that asks a server.
	Reads, Destroys, Repeats, Outside bool
	Takes                             []Param
	// Rows is a tool whose answer is a list. A long one comes in parts.
	Rows bool
	// Do returns the answer, and lines that go beside it.
	Do func(context.Context, Given) (answer any, notes []string, err error)
}

// Kind is what a parameter is.
type Kind string

// The kinds of parameters.
const (
	Text   Kind = "string"
	Texts  Kind = "array"
	Yes    Kind = "boolean"
	Number Kind = "integer"
)

// Param is a parameter of a tool.
type Param struct {
	Name  string `json:"name"`
	Kind  Kind   `json:"type"`
	Needs bool   `json:"required,omitempty"`
	What  string `json:"what"`
}

// Given are the arguments of a call. Each is a string, a []string, a bool or an int.
type Given map[string]any

// Text returns an argument, or "".
func (g Given) Text(name string) string { s, _ := g[name].(string); return s }

// Texts returns an argument that is a list.
func (g Given) Texts(name string) []string { s, _ := g[name].([]string); return s }

// Yes returns an argument that is true or false.
func (g Given) Yes(name string) bool { b, _ := g[name].(bool); return b }

// Number returns an argument, or what it is when it was left out.
func (g Given) Number(name string, otherwise int) int {
	if n, is := g[name].(int); is {
		return n
	}
	return otherwise
}

// offset is the parameter that every tool with rows has.
var offset = Param{Name: "offset", Kind: Number, What: "how many rows to pass over, to read on where an answer ended"}

func (t *Tool) params() []Param {
	if t.Rows {
		return append(slices.Clone(t.Takes), offset)
	}
	return t.Takes
}

// listed is a tool as clients read about it.
func (t *Tool) listed() map[string]any {
	properties, needed := map[string]any{}, []string{}
	for _, p := range t.params() {
		one := map[string]any{"type": p.Kind, "description": p.What}
		if p.Kind == Texts {
			one["items"] = map[string]any{"type": Text}
			if p.Needs {
				one["minItems"] = 1
			}
		}
		if p.Kind == Number {
			one["minimum"] = 0
		}
		properties[p.Name] = one
		if p.Needs {
			needed = append(needed, p.Name)
		}
	}
	schema := map[string]any{"type": "object", "properties": properties, "additionalProperties": false}
	if len(needed) > 0 {
		schema["required"] = needed
	}
	return map[string]any{"name": t.Name, "title": t.Title, "description": t.About, "inputSchema": schema,
		// All of them, because what is left out means yes for some.
		"annotations": map[string]any{"title": t.Title, "readOnlyHint": t.Reads, "destructiveHint": t.Destroys,
			"idempotentHint": t.Reads || t.Repeats, "openWorldHint": t.Outside}}
}

// take reads the arguments of a call. Where there is no doubt what a model meant, it is taken for
// that: one text where a list goes, and a number or a yes in quotes.
func (t *Tool) take(raw json.RawMessage) (Given, error) {
	all := map[string]any{}
	if raw = bytes.TrimSpace(raw); len(raw) > 0 && !bytes.Equal(raw, []byte("null")) {
		if err := json.Unmarshal(raw, &all); err != nil {
			return nil, fmt.Errorf("the arguments of %s are not a JSON object", t.Name)
		}
	}
	for name, v := range all {
		if v == nil && t.Destroys {
			// It can be a variable that nobody set, and left out it can mean everything.
			return nil, fmt.Errorf("%s is null, and %s takes no chances with that", name, t.Name)
		}
	}
	return Take(t.Name, t.params(), all)
}

// Take checks arguments against the parameters. who is what takes them, for the errors.
func Take(who string, params []Param, all map[string]any) (Given, error) {
	given := Given{}
	for name, v := range all {
		at := slices.IndexFunc(params, func(p Param) bool { return p.Name == name })
		if at < 0 {
			var names []string
			for _, p := range params {
				names = append(names, p.Name)
			}
			if len(names) == 0 {
				return nil, fmt.Errorf("%s takes no parameters, and got %q", who, name)
			}
			return nil, fmt.Errorf("%s has no parameter %q, only %s", who, name, strings.Join(names, ", "))
		}
		if v == nil {
			continue
		}
		p := params[at]
		is, ok := meant(p.Kind, v)
		if !ok {
			return nil, fmt.Errorf("%s has to be %s", p.Name, map[Kind]string{Text: "a text", Texts: "a list of texts", Yes: "true or false", Number: "a whole number from 0"}[p.Kind])
		}
		given[name] = is
	}
	for _, p := range params {
		if _, there := given[p.Name]; p.Needs && !there {
			return nil, fmt.Errorf("%s needs %s: %s", who, p.Name, p.What)
		}
	}
	return given, nil
}

// meant turns a value into what a parameter wants.
func meant(k Kind, v any) (any, bool) {
	switch k {
	case Text:
		switch v := v.(type) {
		case string:
			return v, true
		case []any:
			if len(v) == 1 {
				return meant(k, v[0])
			}
		}
	case Texts:
		one, is := v.(string)
		if is {
			return []string{one}, true
		}
		all, is := v.([]any)
		texts := make([]string, 0, len(all))
		for _, x := range all {
			s, is := x.(string)
			if !is {
				return nil, false
			}
			texts = append(texts, s)
		}
		return texts, is
	case Yes:
		switch v := v.(type) {
		case bool:
			return v, true
		case string:
			b, err := strconv.ParseBool(v)
			return b, err == nil
		}
	case Number:
		switch v := v.(type) {
		case float64:
			return int(v), v >= 0 && v < 1<<31 && v == float64(int(v))
		case string:
			n, err := strconv.ParseUint(v, 10, 31)
			return int(n), err == nil
		}
	}
	return nil, false
}

// most is how many bytes an answer has at most. A model reads all of it.
const most = 40_000

// Long is an answer that can be made shorter, and then says itself how to get the rest.
type Long interface {
	// Len is how many rows it has, or bytes of text, and First returns it with the first n of them only.
	Len() int
	First(n int) any
}

// fit writes a long answer with as much of it as there is room for.
func fit(v Long) string {
	all := v.Len()
	said := encode(v)
	for n := all; len(said) > most && n > 1; {
		// What it takes is about in proportion. A little less each time, so that it ends.
		n = max(1, min(n-1, n*most/len(said)*95/100))
		said = encode(v.First(n))
	}
	return string(said)
}

// short writes a value as JSON of at most that size, or so. What is too long loses the ends of its
// lists, the longest ones first, and says how many are left out.
func short(v any) string {
	if v, is := v.(Long); is {
		return fit(v)
	}
	said := encode(v)
	if len(said) <= most {
		return string(said)
	}
	var all any
	d := json.NewDecoder(bytes.NewReader(said))
	// Sizes stay as they are written.
	d.UseNumber()
	if d.Decode(&all) == nil {
		if list, is := all.([]any); is {
			all = map[string]any{"rows": list}
		}
		for len(said) > most {
			in, name := longestList(all)
			if in == nil {
				break
			}
			list := in[name].([]any)
			before, _ := in[name+"_left_out"].(int)
			in[name], in[name+"_left_out"] = list[:len(list)/2], before+len(list)-len(list)/2
			said = encode(all)
		}
	}
	if len(said) <= most {
		return string(said)
	}
	at := most
	for !utf8.RuneStart(said[at]) {
		at--
	}
	return string(said[:at]) + fmt.Sprintf(" ... and %d bytes more", len(said)-at)
}

// longestList finds the list that takes the most room, and what it is in. When most of that is one list
// inside of it, it is that one: a library with thousands of files does not cost the other libraries.
func longestList(v any) (in map[string]any, name string) {
	size := 0
	var look func(any)
	look = func(v any) {
		switch v := v.(type) {
		case map[string]any:
			for key, one := range v {
				if list, is := one.([]any); is && len(list) > 0 {
					if n := len(encode(list)); n > size {
						in, name, size = v, key, n
					}
				} else {
					look(one)
				}
			}
		case []any:
			for _, one := range v {
				look(one)
			}
		}
	}
	look(v)
	if in == nil {
		return nil, ""
	}
	outer, outerName, whole := in, name, size
	in, size = nil, 0
	look(outer[outerName])
	if in != nil && size > whole/2 {
		return in, name
	}
	return outer, outerName
}

// rows writes a list from a row on, up to that size, and how to get the rest.
func rows(v any, from int) string {
	list := reflect.ValueOf(v)
	if list.Kind() != reflect.Slice {
		return short(v)
	}
	total := list.Len()
	from = min(from, total)
	var b bytes.Buffer
	fmt.Fprintf(&b, `{"total":%d,"rows":[`, total)
	at := from
	for ; at < total; at++ {
		row := encode(list.Index(at).Interface())
		// The first one goes in whatever its size, or the next call would stop at it again.
		if at > from && b.Len()+len(row) > most {
			break
		}
		if at > from {
			b.WriteByte(',')
		}
		b.Write(row)
	}
	b.WriteByte(']')
	if at < total {
		fmt.Fprintf(&b, `,"next":{"offset":%d}`, at)
	}
	b.WriteByte('}')
	return b.String()
}

// encode writes a value as JSON in one line. Names have '&' in them, and this is not for a web page.
func encode(v any) []byte {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		panic(err)
	}
	return bytes.TrimSpace(b.Bytes())
}

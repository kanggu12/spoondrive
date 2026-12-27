package cli

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kanggu12/spoondrive/internal/mcp"
	"github.com/kanggu12/spoondrive/internal/service"
	"github.com/kanggu12/spoondrive/internal/version"
)

// operation is what a program can ask for: as a tool over MCP, on the socket of the service, or both.
// Either way the command runs that a person would type, so that all of them do the same.
type operation struct {
	mcp.Tool
	// at is the method and the path on the socket, or "" for what needs a person or the drive to be down.
	at string
	// own is what the service answers by itself. The commands ask it that way too.
	own bool
	// runs is the command, and words are what follows it.
	runs  string
	words func(mcp.Given) []string
}

// operations is made here because it looks into the commands, and they into it.
var operations []operation

func init() {
	none := func(mcp.Given) []string { return nil }
	names := func(g mcp.Given) []string { return append([]string{"--"}, g.Texts("names")...) }
	// optional is a word that may be left out. An empty one is not left out, and the command refuses it.
	optional := func(name string) func(mcp.Given) []string {
		return func(g mcp.Given) []string {
			if _, there := g[name]; !there {
				return nil
			}
			return []string{"--", g.Text(name)}
		}
	}
	operations = []operation{
		{at: "GET /api/status", own: true, runs: "status", words: none, Tool: mcp.Tool{Name: "get_status", Title: "Status of the drive", Reads: true,
			About: "Says how everything stands: the folder that the libraries are in, who is signed in, which libraries are on with their paths and states, the files being read, and the copies on this disk."}},
		{at: "GET /api/libraries", runs: "ls", Tool: mcp.Tool{Name: "list_libraries", Title: "Libraries", Reads: true, Outside: true, Rows: true,
			About: "Lists the document libraries that the person can open on SharePoint, and which of them are on.",
			Takes: []mcp.Param{{Name: "words", Kind: mcp.Text, What: "only libraries whose names contain all of these words"},
				{Name: "refresh", Kind: mcp.Yes, What: "ask SharePoint again; otherwise the list is up to 10 minutes old"}}},
			words: func(g mcp.Given) (words []string) {
				if g.Yes("refresh") {
					words = append(words, "--refresh")
				}
				if g.Text("words") != "" {
					words = append(words, "--", g.Text("words"))
				}
				return words
			}},
		{at: "POST /api/on", runs: "on", words: names, Tool: mcp.Tool{Name: "turn_on", Title: "Turn libraries on", Repeats: true, Outside: true,
			About: "Shows libraries in the folder, starts the drive if it is down, and says at which path each library is. If one of the names is not found or fits several libraries, nothing changes.",
			Takes: []mcp.Param{{Name: "names", Kind: mcp.Texts, Needs: true, What: "libraries by name, such as Finance/Documents or a part of it that fits only one, or by an address: of a library, of a folder in one, or a sharing link"}}}},
		{at: "POST /api/off", runs: "off", words: names, Tool: mcp.Tool{Name: "turn_off", Title: "Turn libraries off", Repeats: true,
			About: "Takes libraries out of the folder. Nothing on SharePoint changes, and files that are open can be read to their end.",
			Takes: []mcp.Param{{Name: "names", Kind: mcp.Texts, Needs: true, What: "libraries that are on, by name or address"}}}},
		{runs: "open", words: optional("name"), Tool: mcp.Tool{Name: "open_folder", Title: "Open the file manager", Repeats: true,
			About: "Opens the folder, or a library in it, in the file manager on the screen of the person.",
			Takes: []mcp.Param{{Name: "name", Kind: mcp.Text, What: "a library that is on"}}}},
		{runs: "login", words: func(g mcp.Given) []string {
			// Many models fill in what they could leave out. This one takes nothing away.
			if g.Text("address") == "" {
				return nil
			}
			return []string{"--", g.Text("address")}
		}, Tool: mcp.Tool{Name: "sign_in", Title: "Sign in", Outside: true,
			About: "Opens a browser window on the screen of the person, who signs in there, and waits for that. If it takes longer than the wait, the window stays open, and another call waits on. No password or cookie goes through this tool.",
			Takes: []mcp.Param{{Name: "address", Kind: mcp.Text, What: "the SharePoint server, such as contoso.sharepoint.com; left out, that of the person's company"},
				{Name: "wait_seconds", Kind: mcp.Number, What: "how long to wait for the person, at most 600; 50 if left out"}}}},
		{at: "PUT /api/renew", runs: "renew", words: func(g mcp.Given) []string { return []string{"--", g.Text("how")} }, Tool: mcp.Tool{Name: "set_renewal", Title: "What happens when a sign-in ends", Repeats: true,
			About: "Chooses what happens when a sign-in has ended and a program reads from the folder. auto signs in again without a window as long as Microsoft remembers the person, and asks with a notification when it does not. ask always asks with a notification. off does nothing.",
			Takes: []mcp.Param{{Name: "how", Kind: mcp.Text, Needs: true, What: "auto, ask or off"}}}},
		{at: "DELETE /api/accounts", runs: "logout", words: optional("address"), Tool: mcp.Tool{Name: "sign_out", Title: "Sign out", Destroys: true, Repeats: true,
			About: "Signs out on this computer: deletes the sign-ins, the browser profile made for them, the list of libraries and the copies on this disk. Signing in again takes the person.",
			Takes: []mcp.Param{{Name: "address", Kind: mcp.Text, What: "sign out of this server only; left out, of all"}}}},
		{runs: "reset", words: func(mcp.Given) []string { return []string{"--yes"} }, Tool: mcp.Tool{Name: "reset", Title: "Start over", Destroys: true, Repeats: true,
			About: "Takes spoondrive back to how it was after the installation: signs out, stops the drive, and deletes the settings, the copies and the log on this computer. If programs use the folder, nothing changes and the answer names them. A drive in a container stays up, with nothing in it. Nothing on SharePoint changes."}},
		{runs: "up", words: none, Tool: mcp.Tool{Name: "start_drive", Title: "Start the drive", Repeats: true,
			About: "Starts the drive, or starts it again if it hangs. Libraries that were on are back in the folder."}},
		{at: "POST /api/stop", own: true, runs: "down", Tool: mcp.Tool{Name: "stop_drive", Title: "Stop the drive", Destroys: true, Repeats: true,
			About: "Takes the folder off this computer until the drive is started again. If programs use it, nothing changes and the answer names them.",
			Takes: []mcp.Param{{Name: "now", Kind: mcp.Yes, What: "stop even while programs use the folder; they get errors"}}},
			words: func(g mcp.Given) []string {
				if g.Yes("now") {
					return []string{"--now"}
				}
				return nil
			}},
		{runs: "folder", words: optional("path"), Tool: mcp.Tool{Name: "set_folder", Title: "Move the folder", Repeats: true,
			About: "Changes where the libraries appear. The drive goes down and up again for it.",
			Takes: []mcp.Param{{Name: "path", Kind: mcp.Text, Needs: true, What: "a folder that is empty or does not exist yet, beginning with / or ~/"}}}},
		{at: "PUT /api/copies", runs: "cache size", Tool: mcp.Tool{Name: "limit_copies", Title: "Limit the copies", Destroys: true, Repeats: true,
			About: "Sets how much the copies of files on this disk may take. If they take more, the ones not used for the longest time are deleted; they are read from SharePoint again when needed.",
			Takes: []mcp.Param{{Name: "size", Kind: mcp.Text, Needs: true, What: "a size with its unit, such as 10G or 500M"}}},
			words: func(g mcp.Given) []string { return []string{"--", g.Text("size")} }},
		{at: "DELETE /api/copies", own: true, runs: "cache clear", words: none, Tool: mcp.Tool{Name: "clear_copies", Title: "Delete the copies", Destroys: true, Repeats: true,
			About: "Deletes all copies of files on this disk. Nothing on SharePoint changes, and what is read again is downloaded again."}},
		{at: "GET /api/log", runs: "log", Tool: mcp.Tool{Name: "get_log", Title: "Recent events", Reads: true, Rows: true,
			About: "Says what happened, the newest last: libraries turned on or off, sign-ins that expired, servers that did not answer, files that could not be read.",
			Takes: []mcp.Param{{Name: "lines", Kind: mcp.Number, What: "how many lines; 20 if left out"}}},
			words: func(g mcp.Given) []string { return []string{"-n", strconv.Itoa(g.Number("lines", 20))} }},
		{at: "GET /api/doctor", runs: "doctor", words: none, Tool: mcp.Tool{Name: "check_computer", Title: "Check for problems", Reads: true, Outside: true,
			About: "Checks all that the drive stands on: the system, the folder, the browser, the disk, the service and the sign-in. Each problem comes with the command that fixes it."}},
		// No tool: the commands tell the service by themselves.
		{at: "POST /api/reload", own: true, Tool: mcp.Tool{About: "Reads the settings again after something else than spoondrive changed them, and answers with the status."}},
	}
}

// quietly runs a command for a program: nobody watches, and nobody can sign in or paste something. It
// returns the answer, and what was said beside it.
func (a *app) quietly(ctx context.Context, command string, words []string) (any, []string, error) {
	q := &app{ui: &ui{out: io.Discard, err: io.Discard, now: time.Now}, ctx: ctx, places: a.places, client: a.client, alone: true, flags: map[string]string{}}
	args := strings.Fields(command)
	err := q.dispatch(slices.Concat(args[:1], []string{"--json"}, args[1:], words))
	if err == nil {
		return q.answer, q.notes, nil
	}
	p := *explain(err)
	if p.told {
		return q.answer, q.notes, nil
	}
	p.answer, p.notes = q.answer, q.notes
	return nil, nil, &p
}

// routes adds the operations to what the service answers on its socket.
func (a *app) routes(m *http.ServeMux) {
	refuse := func(w http.ResponseWriter, code int, p problem) { service.Send(w, code, p.Told()) }
	for _, o := range operations {
		if o.at == "" || o.own {
			continue
		}
		m.HandleFunc(o.at, func(w http.ResponseWriter, r *http.Request) {
			given, err := parameters(o, r)
			if err != nil {
				refuse(w, http.StatusBadRequest, problem{code: misused, text: err.Error(), try: "GET /api"})
				return
			}
			answer, notes, err := a.quietly(r.Context(), o.runs, o.words(given))
			if p := (*problem)(nil); errors.As(err, &p) {
				code := http.StatusUnprocessableEntity
				switch p.code {
				case misused:
					code = http.StatusBadRequest
				case needLogin:
					code = http.StatusUnauthorized
				}
				refuse(w, code, *p)
				return
			}
			for _, n := range notes {
				w.Header().Add("Note", n)
			}
			service.Send(w, http.StatusOK, answer)
		})
	}
	m.HandleFunc("GET /api", func(w http.ResponseWriter, _ *http.Request) {
		type one struct {
			Method string      `json:"method"`
			Path   string      `json:"path"`
			What   string      `json:"what"`
			Takes  []mcp.Param `json:"parameters,omitempty"`
		}
		var all []one
		for _, o := range operations {
			if method, path, there := strings.Cut(o.at, " "); there {
				all = append(all, one{method, path, o.About, o.Takes})
			}
		}
		service.Send(w, http.StatusOK, map[string]any{"version": version.Version, "operations": all,
			"parameters": "In the query, or for POST and PUT also in a form. An array is its name several times: names=A&names=B."})
	})
	m.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		refuse(w, http.StatusNotFound, problem{code: misused, text: "there is no " + r.Method + " " + r.URL.Path, try: "GET /api"})
	})
}

// parameters reads what a request gives: in the query, or for POST and PUT also as a form.
func parameters(o operation, r *http.Request) (mcp.Given, error) {
	if err := service.Form(r); err != nil {
		return nil, err
	}
	all := map[string]any{}
	for name, values := range r.Form {
		list := make([]any, len(values))
		for i, v := range values {
			list[i] = v
		}
		all[name] = list
		if len(values) == 1 {
			all[name] = values[0]
		}
	}
	return mcp.Take(o.at, o.Takes, all)
}

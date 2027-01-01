package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os/exec"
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
	// also are parameters that only the socket takes. A tool has no word about them, so no model comes upon them.
	also []mcp.Param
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
	// unsentToo goes on although something would stay behind.
	unsentToo := mcp.Param{Name: "now", Kind: mcp.Yes, What: "go on although files are not on SharePoint yet. They are moved to spoondrive-unsent in the home folder and are not sent any more, so only when the person says so"}
	withNow := func(words func(mcp.Given) []string) func(mcp.Given) []string {
		return func(g mcp.Given) []string {
			if g.Yes("now") {
				return append([]string{"--now"}, words(g)...)
			}
			return words(g)
		}
	}
	limit := mcp.Param{Name: "limit", Kind: mcp.Number, What: "at most so many; 50 if left out"}
	offset := mcp.Param{Name: "offset", Kind: mcp.Number, What: "pass over so many, to read on where an answer ended: its next"}
	// which are the parameters that say which files are meant, beside the words.
	which := []mcp.Param{{Name: "in", Kind: mcp.Text, What: "only in this library or folder, as a path from another answer"},
		{Name: "types", Kind: mcp.Texts, What: "only these endings, such as docx; or folder, or file"},
		{Name: "newer", Kind: mcp.Text, What: "changed since then: a day such as 2026-12-19 or yesterday, or 7d, 2w, 3m, 1y ago"},
		{Name: "older", Kind: mcp.Text, What: "not changed since then, with the same words"},
		{Name: "larger", Kind: mcp.Text, What: "at least so large, such as 10M"},
		{Name: "smaller", Kind: mcp.Text, What: "at most so large"},
		{Name: "wait_seconds", Kind: mcp.Number, What: "how long to wait for the names in a library that was never looked at, at most 600; 50 if left out"}}
	filters := func(more ...string) []string {
		for _, p := range which {
			more = append(more, p.Name)
		}
		return more
	}
	// options turns parameters into the options of the command. What is empty was filled in by a model that could have
	// left it out.
	options := func(names []string) func(mcp.Given) []string {
		return func(g mcp.Given) (words []string) {
			for _, name := range names {
				value := g.Text(name)
				switch name {
				case "types":
					value = strings.Join(g.Texts(name), ",")
				case "limit", "offset", "wait_seconds":
					// A limit of 0 is an answer with nothing in it, which nobody asks for.
					if _, there := g[name]; there && (name != "limit" || g.Number(name, 0) > 0) {
						value = strconv.Itoa(g.Number(name, 0))
					} else {
						value = ""
					}
				}
				if strings.TrimSpace(value) != "" {
					words = append(words, map[string]string{"types": "--type", "limit": "-n", "wait_seconds": "--wait"}[name], value)
					if words[len(words)-2] == "" {
						words[len(words)-2] = "--" + name
					}
				}
			}
			if g.Text("words") != "" {
				words = append(words, "--", g.Text("words"))
			}
			return words
		}
	}
	operations = []operation{
		{at: "GET /api/status", own: true, runs: "status", words: none, Tool: mcp.Tool{Name: "get_status", Title: "Status of the drive", Reads: true,
			About: "Says how everything stands: the folder that the libraries are in, who is signed in, which libraries are on with their paths and states, the files being read, the folders that are open for changes, those that are kept on this computer as a whole and how far each is, what is not on SharePoint yet, and the copies on this disk."}},
		{at: "GET /api/libraries", runs: "ls", Tool: mcp.Tool{Name: "list_libraries", Title: "Libraries", Reads: true, Outside: true, Rows: true,
			About: "Lists the document libraries that the person can open on SharePoint, and which of them are on.",
			Takes: []mcp.Param{{Name: "words", Kind: mcp.Text, What: "only libraries whose names contain all of these words"},
				{Name: "refresh", Kind: mcp.Yes, What: "ask SharePoint again; otherwise the list is up to a day old"}}},
			words: func(g mcp.Given) (words []string) {
				if g.Yes("refresh") {
					words = append(words, "--refresh")
				}
				if g.Text("words") != "" {
					words = append(words, "--", g.Text("words"))
				}
				return words
			}},
		{at: "POST /api/on", runs: "on", words: func(g mcp.Given) []string {
			if g.Yes("whole") {
				return append([]string{"--whole"}, names(g)...)
			}
			return names(g)
		}, Tool: mcp.Tool{Name: "turn_on", Title: "Turn libraries on", Repeats: true, Outside: true,
			About: "Shows libraries in the folder, starts the drive if it is down, and says at which path each library is. If one of the names is not found or fits several libraries, nothing changes.",
			Takes: []mcp.Param{{Name: "names", Kind: mcp.Texts, Needs: true, What: "libraries by name, such as Finance/Documents or a part of it that fits only one, or by an address: of a library, of a folder in one, or a sharing link"},
				{Name: "whole", Kind: mcp.Yes, What: "for the address of a folder, turn on the library that it is in, and not that folder alone"}}}},
		{at: "POST /api/off", runs: "off", words: withNow(names), Tool: mcp.Tool{Name: "turn_off", Title: "Turn libraries off", Repeats: true,
			About: "Takes libraries out of the folder. Nothing on SharePoint changes, and files that are open can be read to their end. While files that were saved there are not on SharePoint yet, nothing changes and the answer names them.",
			Takes: []mcp.Param{{Name: "names", Kind: mcp.Texts, Needs: true, What: "libraries that are on, by name or address"}, unsentToo}}},
		{at: "POST /api/write", runs: "write on", words: func(g mcp.Given) []string {
			// What nobody said something about stays as it is.
			how := "--" + asIs
			if _, said := g["delete"]; said {
				how = "--json"
				if g.Yes("delete") {
					how = "--delete"
				}
			}
			return []string{how, "--", g.Text("folder")}
		}, also: []mcp.Param{{Name: "delete", Kind: mcp.Yes, What: "true lets programs also rename, move and delete there, false takes that away, and left out it stays as it is"}}, Tool: mcp.Tool{Name: "open_for_changes", Title: "Let programs save in a folder", Destroys: true, Repeats: true, Outside: true,
			About: "Opens a folder of a library for changes. Every program on this computer can then add files and folders in it and change files, at the path in the answer, and everybody who can open the folder on SharePoint sees that. Renaming, moving and deleting there is something else, which only the person turns on, with spoondrive write on --delete. Ask the person before opening a folder that they did not name.",
			Takes: []mcp.Param{{Name: "folder", Kind: mcp.Text, Needs: true, What: "a folder, as a path from another answer or by its address. The name of a library opens all of it"}}}},
		{at: "DELETE /api/write", runs: "write off", words: withNow(optional("folder")), Tool: mcp.Tool{Name: "close_for_changes", Title: "Make a folder read-only again", Repeats: true,
			About: "Closes a folder that open_for_changes opened. While files that were saved there are not on SharePoint yet, nothing changes and the answer names them.",
			Takes: []mcp.Param{{Name: "folder", Kind: mcp.Text, What: "the folder; left out, all that are open"}, unsentToo}}},
		{at: "POST /api/offline", runs: "offline on", words: func(g mcp.Given) []string { return []string{"--", g.Text("folder")} }, Tool: mcp.Tool{Name: "keep_offline", Title: "Keep a folder on this computer", Repeats: true, Outside: true,
			About: "Downloads a folder of a library with all that is in it, in the background, and keeps it on this computer up to date, so that it opens without a connection too. The answer says how far each such folder is, and so does get_status later. It takes as much room on the disk as the files have: count_files says how much that is.",
			Takes: []mcp.Param{{Name: "folder", Kind: mcp.Text, Needs: true, What: "a folder, as a path from another answer or by its address. The name of a library stands for all of it"}}}},
		{at: "DELETE /api/offline", runs: "offline off", words: optional("folder"), Tool: mcp.Tool{Name: "stop_offline", Title: "Keep a folder on this computer no more", Repeats: true,
			About: "Takes back what keep_offline did, and deletes what was kept of the folder on this disk. Nothing on SharePoint changes, and its files are downloaded again when somebody opens them.",
			Takes: []mcp.Param{{Name: "folder", Kind: mcp.Text, What: "the folder; left out, all of them"}}}},
		{at: "POST /api/send", own: true, runs: "send", words: func(g mcp.Given) []string { return []string{"--wait", strconv.Itoa(g.Number("wait_seconds", 50))} }, Tool: mcp.Tool{Name: "send_changes", Title: "Send changes now", Repeats: true, Outside: true,
			About: "Sends files that programs saved in the folder to SharePoint now, waits until they are there, and returns those that are not, with the reason. They go by themselves a few seconds after a program closes them; ask this to be sure of it.",
			Takes: []mcp.Param{{Name: "wait_seconds", Kind: mcp.Number, What: "how long to wait, at most 600; 50 if left out"}}}},
		{at: "GET /api/files", own: true, runs: "find", words: options(filters("sort", "limit", "offset")), Tool: mcp.Tool{Name: "find_files", Title: "Find files", Reads: true, Outside: true,
			About: "Finds files and folders by name, type, age and size, in all libraries that are on or in one place. It asks an index of the names on this computer: no folder is opened and no file read, so it is the way to look through large libraries. Without words, the newest files come first.",
			Takes: append([]mcp.Param{{Name: "words", Kind: mcp.Text, What: "words that all have to be in the name or in the folders and the library above it, and one of them in the name; *.docx stands for a whole name"}}, append(which,
				mcp.Param{Name: "sort", Kind: mcp.Text, What: "best, newest, oldest, largest, smallest or name; best with words, and newest without"}, limit, offset)...)}},
		{at: "GET /api/folder", own: true, runs: "find", words: func(g mcp.Given) []string {
			return append([]string{"--here"}, options([]string{"in", "limit", "offset"})(g)...)
		}, Tool: mcp.Tool{Name: "list_folder", Title: "List a folder", Reads: true, Outside: true,
			About: "Lists what is directly in one folder, as it is on SharePoint now. For many folders, find_files is faster.",
			Takes: []mcp.Param{{Name: "in", Kind: mcp.Text, What: "a library or a folder, as a path from another answer; left out, the libraries that are on"}, limit, offset}}},
		{at: "GET /api/count", own: true, runs: "find", words: func(g mcp.Given) []string {
			words := options(filters())(g)
			if by := g.Text("by"); by != "" {
				return append([]string{"--count-by", by}, words...)
			}
			return append([]string{"--count-by", "type"}, words...)
		}, Tool: mcp.Tool{Name: "count_files", Title: "Count files", Reads: true, Outside: true,
			About: "Counts files and adds up their sizes, in groups by type, folder, month or year. It gives an overview of a library before anything is read.",
			Takes: append([]mcp.Param{{Name: "by", Kind: mcp.Text, What: "type, folder, month or year"},
				{Name: "words", Kind: mcp.Text, What: "only files that find_files would find with these words"}}, which...)}},
		{at: "GET /api/search", own: true, runs: "search", words: options([]string{"in", "types", "limit", "offset"}), Tool: mcp.Tool{Name: "search_text", Title: "Search in files", Reads: true, Outside: true,
			About: "Finds files by what is in them, also in PDFs, with the search of SharePoint. The best come first, at most 500 in one answer, each with the places that have the words. Nothing is downloaded, so ask this before reading many files. What was saved a few minutes ago may be missing.",
			Takes: []mcp.Param{{Name: "words", Kind: mcp.Text, Needs: true, What: "words that all have to be in the file; \"in quotes\" for exactly these, and OR between words for one of them"}, which[0], {Name: "types", Kind: mcp.Texts, What: "only these endings, such as docx"}, limit, offset}}},
		{at: "GET /api/text", own: true, runs: "read", words: func(g mcp.Given) (words []string) {
			if g.Text("about") != "" {
				words = append(words, "--about", g.Text("about"))
			}
			most := 30_000
			if g.Text("about") != "" {
				most = 8_000
			}
			return append(words, "--offset", strconv.Itoa(g.Number("offset", 0)), "-n", strconv.Itoa(cmp.Or(g.Number("limit", 0), most)), "--", g.Text("path"))
		}, Tool: mcp.Tool{Name: "read_file", Title: "Read a document", Reads: true, Outside: true,
			About: "Returns the text of a document: Word, Excel, PowerPoint, PDF, and all that is text already. Only the parts with text in them are downloaded, and kept on this disk. With about, it returns only the passages that say the most about something, which is enough for most questions about a long document.",
			Takes: []mcp.Param{{Name: "path", Kind: mcp.Text, Needs: true, What: "the file, as a path from another answer"},
				{Name: "about", Kind: mcp.Text, What: "words; only the passages that say the most about them come back"},
				{Name: "limit", Kind: mcp.Number, What: "at most so many bytes of text; 30000 if left out, and 8000 with about"},
				{Name: "offset", Kind: mcp.Number, What: "begin at this byte, to read on where an answer ended: its next; not with about"}}}},
		{runs: "open", words: optional("name"), Tool: mcp.Tool{Name: "open_folder", Title: "Open the file manager", Repeats: true,
			About: "Opens the folder in the file manager on the screen of the person, or a library, a folder or a file in it. It also takes an address of SharePoint, and answers with the path on this computer that it leads to.",
			Takes: []mcp.Param{{Name: "name", Kind: mcp.Text, What: "a library that is on, a path from another answer, or an address or a link of SharePoint"}}}},
		{runs: "web", words: func(g mcp.Given) (words []string) {
			if !g.Yes("open") {
				words = append(words, "--print")
			}
			return append(words, "--", g.Text("path"))
		}, Tool: mcp.Tool{Name: "get_address", Title: "Address in the browser", Repeats: true, Outside: true,
			About: "Returns the address at which a browser shows a file or a folder, to give to somebody or to open. With open, it opens on the screen of the person too. Several people can write in a Word, Excel or PowerPoint file there at the same time.",
			Takes: []mcp.Param{{Name: "path", Kind: mcp.Text, Needs: true, What: "the file or folder, as a path from another answer"},
				{Name: "open", Kind: mcp.Yes, What: "open it in the browser of the person too"}}}},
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
		{at: "DELETE /api/accounts", runs: "logout", words: withNow(optional("address")), Tool: mcp.Tool{Name: "sign_out", Title: "Sign out", Destroys: true, Repeats: true,
			About: "Signs out on this computer: deletes the sign-ins, the browser profile made for them, the list of libraries and the copies on this disk. Signing in again takes the person. While files are not on SharePoint yet, nothing changes and the answer names them.",
			Takes: []mcp.Param{{Name: "address", Kind: mcp.Text, What: "sign out of this server only; left out, of all"}, unsentToo}}},
		{runs: "reset", words: func(mcp.Given) []string { return []string{"--yes"} }, Tool: mcp.Tool{Name: "reset", Title: "Start over", Destroys: true, Repeats: true,
			About: "Takes spoondrive back to how it was after the installation: signs out, stops the drive, and deletes the settings, the copies and the log on this computer. If programs use the folder, or files are not on SharePoint yet, nothing changes and the answer names them. A drive in a container stays up, with nothing in it. Nothing on SharePoint changes."}},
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
			About: "Sets how much the copies of files on this disk may take. If they take more, those that were read only once are deleted first; they are read from SharePoint again when needed.",
			Takes: []mcp.Param{{Name: "size", Kind: mcp.Text, Needs: true, What: "a size with its unit, such as 10G or 500M"}}},
			words: func(g mcp.Given) []string { return []string{"--", g.Text("size")} }},
		{at: "DELETE /api/copies", own: true, runs: "cache clear", words: none, Tool: mcp.Tool{Name: "clear_copies", Title: "Delete the copies", Destroys: true, Repeats: true,
			About: "Deletes all copies of files on this disk. Nothing on SharePoint changes, and what is read again is downloaded again."}},
		{at: "GET /api/log", runs: "log", Tool: mcp.Tool{Name: "get_log", Title: "Recent events", Reads: true, Rows: true,
			About: "Says what happened, the newest last: libraries turned on or off, files that did not get to SharePoint, sign-ins that expired, servers that did not answer, files that could not be read.",
			Takes: []mcp.Param{{Name: "lines", Kind: mcp.Number, What: "how many lines; 20 if left out"}}},
			words: func(g mcp.Given) []string { return []string{"-n", strconv.Itoa(g.Number("lines", 20))} }},
		{at: "GET /api/doctor", runs: "doctor", words: none, Tool: mcp.Tool{Name: "check_computer", Title: "Check for problems", Reads: true, Outside: true,
			About: "Checks all that the drive stands on: the system, the folder, the browser, the disk, the service and the sign-in. Each problem comes with the command that fixes it."}},
		// The tool can open the page too, and the drive opens nothing.
		{at: "GET /api/address", own: true, Tool: mcp.Tool{About: "Returns the address at which a browser shows a file, a folder, a library or a site.",
			Takes: []mcp.Param{{Name: "path", Kind: mcp.Text, Needs: true, What: "the file or folder, as a path from another answer"}}}},
		// The tool opens it too.
		{at: "GET /api/path", own: true, Tool: mcp.Tool{About: "Returns where the folder has what an address of SharePoint leads to, also a link that somebody has shared.",
			Takes: []mcp.Param{{Name: "address", Kind: mcp.Text, Needs: true, What: "the address, from a browser or from somebody"}}}},
		// No tool: it is about what a person sees, and no model has to know of it.
		{at: "PUT /api/tray", runs: "tray", words: func(g mcp.Given) []string { return []string{"--", g.Text("how")} }, Tool: mcp.Tool{Repeats: true,
			About: "Shows the icon in the taskbar of Windows, or hides it.",
			Takes: []mcp.Param{{Name: "how", Kind: mcp.Text, Needs: true, What: "on or off"}}}},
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
				all = append(all, one{method, path, o.About, slices.Concat(o.Takes, o.also)})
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
	return mcp.Take(o.at, slices.Concat(o.Takes, o.also), all)
}

// whyNot is what went wrong with a command that ran with --json, in words for a person. Such an error goes to the errors. A command that did a part has that
// in its answer, and the status says by itself what is missing. Then there is nothing to add.
func whyNot(answer []byte, err error) error {
	left := new(exec.ExitError)
	var said struct {
		Error string   `json:"error"`
		Kind  string   `json:"kind"`
		More  []string `json:"more"`
	}
	if errors.As(err, &left) && json.Unmarshal(left.Stderr, &said) == nil && said.Error != "" {
		if said.Kind == kinds[service.RunningCode] && len(said.More) > 0 {
			// Those are the programs. What else can be there is for somebody at a terminal.
			said.Error += ": " + strings.Join(said.More, ", ")
		}
		return errors.New(said.Error)
	}
	if len(answer) > 0 {
		return nil
	}
	return err
}

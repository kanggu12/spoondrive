// Package cli has the commands. Each does one thing, says in one line what came of it, and when
// something went wrong also what to type next.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"unicode"
	"unicode/utf8"

	"github.com/kanggu12/spoondrive/internal/config"
	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/place"
	"github.com/kanggu12/spoondrive/internal/service"
	"github.com/kanggu12/spoondrive/internal/sharepoint"
	"github.com/kanggu12/spoondrive/internal/signin"
	"github.com/kanggu12/spoondrive/internal/system"
	"github.com/kanggu12/spoondrive/internal/version"
)

// What a command ends with.
const (
	done      = 0
	failed    = 1
	misused   = 2
	needLogin = 3 // somebody has to sign in first
)

// problem is an error with what to do about it.
type problem struct {
	code int
	text string
	// more are lines under it, such as the names that were meant.
	more []string
	// try is a command that helps.
	try string
	// found are the libraries that an address can mean, to choose from.
	found []config.Known
	// told is whether the answer of the command has it all, for a program that reads that.
	told bool
	// answer is what was done all the same, for a program that asks over MCP or the socket, and notes
	// are what was said beside it.
	answer any
	notes  []string
	// final is whether the same words will never work, whatever happens on SharePoint.
	final bool
}

func (p *problem) Error() string { return p.text }

func wrong(try, format string, args ...any) error {
	return &problem{code: failed, text: fmt.Sprintf(format, args...), try: try}
}

// command is one of the commands, as the help, the manual and the completion have it too.
type command struct {
	group, name string
	// args is what follows it.
	args string
	// what says what it does, in one line.
	what string
	// more is what its own help adds.
	more  string
	flags []flag
	run   func(*app, []string) error
}

// flag is an option of a command.
type flag struct {
	name string
	// value is the name of what follows, or "" when nothing does.
	value string
	// what says what it does. An option without that is for programs of this repository, and no list has it.
	what string
}

// app is what a command works with.
type app struct {
	*ui
	ctx    context.Context
	places place.Places
	client *service.Client
	stdin  *os.File
	// keys is what comes from the terminal, once somebody is asked for something.
	keys *keyboard
	// barred are the libraries that the drive could not open, for a list of them, each with its state.
	barred map[string]string
	// alone is whether nobody is there who could sign in.
	alone bool
	// done is called with a sign-in that works, while its window is still there.
	done func(host, cookie string, who sharepoint.Person) error
	// hidden is whether a sign-in goes on without a window, with what Microsoft remembers.
	hidden bool
	// ended is the sign-in that a new one takes the place of, when the drive renews it by itself, and otherwise "".
	ended string
	// showed is whether the drive has opened a window for a sign-in.
	showed *atomic.Bool
	// chooses is whether a list of the libraries to choose from follows the sign-in.
	chooses bool
	// guided is whether somebody goes through the first steps, from the sign-in to the open folder.
	guided bool
	// choosing is whether libraries are turned on out of a list, where somebody goes on to type.
	choosing bool
	// guessed is whether the server of a sign-in is one that nobody named.
	guessed bool
	flags   map[string]string
	// answer is what the command found or did, for a program: --json prints it.
	answer any
	// notes are what was said beside it.
	notes []string
	// moved are the files that could not be sent any more when this command closed their folders, by where they are now.
	moved []string
}

// has says whether an option was given.
func (a *app) has(name string) bool { _, ok := a.flags[name]; return ok }

var commands []command

// The list is made here because help looks into it, and Go does not allow such a circle.
func init() {
	asJSON := flag{"json", "", "print JSON, for programs"}
	forPrograms := []flag{asJSON}
	notSent := flag{"now", "", "go on also while files are not on SharePoint yet, and keep them on this computer"}
	commands = []command{
		{"Account", "login", "[ADDRESS]", "sign in, in a browser window",
			"The first time, it goes on with a list of libraries to choose from.\n\nWithout an address, the sign-in leads to the SharePoint of your company. For another one, give it: contoso.sharepoint.com, or contoso for short.\n\nWhere no window can be shown, it says how to bring the sign-in from another computer. When that one has spoondrive too, either of these does it from there:\n\n  spoondrive login --copy\n  spoondrive login --print | ssh SERVER spoondrive login --stdin",
			[]flag{{"browser", "PATH", "use this browser: Chrome, Edge, Chromium, Brave or Vivaldi"},
				{"stdin", "", "sign in without a window, with what is pasted or piped in"},
				{"copy", "", "put the sign-in on the clipboard, for another computer, and keep nothing here"},
				{"print", "", "hand the sign-in to a pipe or a file, and keep nothing here"}, asJSON}, (*app).login},
		{"Account", "renew", "[auto | ask | off]", "choose what happens when a sign-in ends",
			"Your company decides how long a sign-in lasts. When it has ended and a program reads from the folder, the program waits, and this happens:\n\n  auto  sign in again without a window as long as Microsoft remembers you, and ask with a notification when it does not\n  ask   always ask with a notification, which opens the sign-in window\n  off   do nothing, and leave it to spoondrive login\n\nIt starts as auto. Nobody signs in while nothing is read.", forPrograms, (*app).renew},
		{"Account", "logout", "[ADDRESS]", "sign out on this computer",
			"Deletes the sign-ins, the browser profile that was made for them, and the copies on this disk. With an address, only that server is signed out. While files that were saved here are not on SharePoint yet, it names them and does nothing.", []flag{notSent, asJSON}, (*app).logout},
		{"Account", "reset", "", "start over, as after the installation",
			"Signs out, stops the drive, and deletes the settings, the copies and the log. It asks before that. Nothing on SharePoint changes. Files that were saved here and are not on SharePoint yet are never deleted.",
			[]flag{{"yes", "", "do not ask"}, {"now", "", "go on even while programs use the folder or files are not on SharePoint yet"}, asJSON}, (*app).reset},
		{"Libraries", "ls", "[WORDS]", "list the libraries you can open",
			"With WORDS, only libraries whose names contain all of them.",
			[]flag{{"refresh", "", "ask SharePoint again; otherwise the list is up to a day old"}, asJSON}, (*app).ls},
		{"Libraries", "on", "[NAME...]", "show libraries in your folder",
			"Without a name you get a list to choose from. Part of the name is enough if only one library matches. An address copied from the browser works too: of a library, of a folder in one, or a link for sharing. The address of a folder turns on that folder alone, and with --whole the library that it is in.",
			[]flag{{"whole", "", "with the address of a folder: turn on all of its library"}, asJSON}, (*app).on},
		{"Libraries", "off", "NAME...", "remove libraries from your folder",
			"Nothing on SharePoint changes. Files that are open can be read to their end.", []flag{notSent, asJSON}, (*app).off},
		{"Libraries", "write", "[on FOLDER | off [FOLDER]]", "choose the folders that programs can save in",
			"Everything is for reading only until you open a folder. Then every program can add files and folders in it and change files, and everybody who can open the folder on SharePoint sees them there a few seconds later. With --delete, programs can also rename, move and delete what is in it. What they delete goes to the recycle bin of SharePoint. write on without --delete takes that away again.\n\nFOLDER is a path as find prints it, one on this computer, or an address copied from the browser. The name of a library opens all of it. off without a folder closes all of them.\n\n  spoondrive write on Finance/Documents/Plans\n  spoondrive write on --delete Finance/Documents/Plans\n  spoondrive write off Finance/Documents/Plans\n\nWhen somebody else changed a file at the same time, both versions stay: yours gets a name with (conflict) in it. A file is on this disk before the program that saves it goes on, and stays there until SharePoint has it.",
			[]flag{{"delete", "", "with on: let programs also rename, move and delete there"}, {asIs, "", ""}, notSent, asJSON}, (*app).write},
		{"Libraries", "offline", "[on FOLDER | off [FOLDER]]", "choose the folders that open without a connection",
			"What you open is downloaded at that moment, and copies of it stay for a while. A folder that you turn on here is downloaded as a whole, in the background, and stays on this computer. What others change in it comes too. Without on or off, you see how far each folder is.\n\nFOLDER is a path as find prints it, one on this computer, or an address copied from the browser. The name of a library stands for all of it. off without a folder turns all of them off, and deletes what was kept on this disk.\n\n  spoondrive offline on Finance/Documents/Plans\n  spoondrive offline\n  spoondrive offline off Finance/Documents/Plans",
			forPrograms, (*app).offline},
		{"Libraries", "send", "", "send saved files to SharePoint now",
			"They go by themselves a few seconds after a program closes them. This also tries those again that did not get through, waits until SharePoint has them, and names those that it does not take.",
			[]flag{{"wait", "SECONDS", "wait so long, and not 10 minutes"}, asJSON}, (*app).send},
		{"Libraries", "open", "[NAME | LINK]", "open the folder, or what a link leads to, in the file manager",
			"NAME is a library, or a path as find prints it. LINK is an address from the browser, or a link that somebody gave you. For a file, the folder opens that it is in. The library has to be on.\n\n  spoondrive open Finance/Documents\n  spoondrive open 'https://contoso.sharepoint.com/:w:/s/finance/EhT0c?e=abc'", forPrograms, (*app).open},
		{"Libraries", "extension", "[on | off]", "add a button to Chrome and Edge that opens what you see on SharePoint",
			"With a press on it, the folder of the page in front opens in the file manager, or the one that a document is in. The menu of a link to SharePoint has it too, in any page. If a library is not on, or you are signed out, the button offers that.\n\nThis command says how the browser gets it. off takes it away from all browsers on this computer.", forPrograms, (*app).extension},
		{"Files", "web", "[PATH]", "open a file or a folder in the browser",
			"Several people can write in a Word, Excel or PowerPoint file there at the same time. Other files open in the viewer of SharePoint, and so do folders in their library. PATH is one as find prints it, or one on this computer. Without it, the folder opens that you are in.\n\n  spoondrive web Finance/Documents/Plan.docx\n  spoondrive web --print Finance/Documents/Plan.docx",
			[]flag{{"print", "", "only print the address"}, asJSON}, (*app).web},
		{"Files", "find", "[WORDS]", "find files by name, type, age and size",
			"All WORDS have to be in the name or in the folders and the library above it, and one of them in the name. *.docx stands for a whole name. Without any, the newest files come first.\n\nThe names in a library are read once and kept on this disk, so that no folder is opened for it. Times are days such as 2026-12-19 and yesterday, or 7d, 2w, 3m and 1y ago.\n\n  spoondrive find budget 2026\n  spoondrive find --type xlsx,pptx --newer 7d\n  spoondrive find --in finance/documents --count-by folder",
			[]flag{{"in", "PLACE", "only in this library or folder"}, {"type", "TYPES", "only these endings, such as docx,pdf; or folder, or file"},
				{"newer", "TIME", "changed since then"}, {"older", "TIME", "not changed since then"},
				{"larger", "SIZE", "at least so large, such as 10M"}, {"smaller", "SIZE", "at most so large"},
				{"sort", "ORDER", "best, newest, oldest, largest, smallest or name"}, {"n", "COUNT", "show so many, up to 5000, and not the first 50"}, {"offset", "COUNT", "pass over so many"},
				{"count-by", "WHAT", "count them by type, folder, month or year"}, {"here", "", "list what is in one folder now"},
				{"wait", "SECONDS", "wait so long for the names in a library that are not here yet"}, asJSON}, (*app).find},
		{"Files", "search", "WORDS", "find files by what is in them",
			"SharePoint searches what it has read of all files, also in PDFs. Nothing is downloaded. What was saved a few minutes ago may not be in there yet.\n\n  spoondrive search budget 2026\n  spoondrive search '\"exact words\"' --in finance/documents",
			[]flag{{"in", "PLACE", "only in this library or folder"}, {"type", "TYPES", "only these endings, such as docx,pdf"}, {"n", "COUNT", "show so many, up to 500, and not the first 50"}, {"offset", "COUNT", "pass over so many"}, asJSON}, (*app).contents},
		{"Files", "read", "FILE", "print the text of a document",
			"Of Word, Excel, PowerPoint and PDF files, and of all that is text already. Only the parts of the file with text in them are downloaded. FILE is a path as find prints it, or one on this computer.\n\n  spoondrive read 'Finance/Documents/2026 budget.xlsx'\n  spoondrive read Finance/Documents/Plan.docx --about 'dates and costs'",
			[]flag{{"about", "WORDS", "only the passages that say the most about these words"}, {"n", "BYTES", "print so much"}, {"offset", "BYTES", "begin there"}, asJSON}, (*app).read},
		{"Drive", "status", "", "show what is on and what is being read",
			"PARTS shows a file from its start to its end, filled where it was read.", []flag{asJSON,
				{"up", "", "end with 1 unless the drive is up"}, {"ready", "", "end with 1 unless it is up, everybody is signed in, and nothing is missing that run was started with"}}, (*app).status},
		{"Drive", "up", "", "start the drive", "It also comes up by itself when you sign in to this computer, until it is taken down.", forPrograms, (*app).up},
		{"Drive", "down", "", "stop the drive", "Libraries that are on come back at the next start, and what is not on SharePoint yet is sent then.",
			[]flag{{"now", "", "stop even while programs use the folder"}, asJSON}, (*app).down},
		{"Drive", "run", "[NAME...]", "run the drive in this terminal until Ctrl-C",
			"For a container, or a system without systemd. The other commands work beside it.\n\nWith names, these libraries are on and no others. Without any, what was on before stays on. With --server and a file, it signs in by itself, and again whenever the file changes. With --write, programs can save in this folder and in no other. With --delete too, they can also rename, move and delete there, until somebody takes that away with write on or write off. With names and without --write, everything is for reading only again.",
			[]flag{{"server", "ADDRESS", "the server that the file is for"}, {"sign-in", "FILE", "a file with a sign-in, such as login --print writes"},
				{"cache", "SIZE", "how much the copies may take, as with cache size"}, {"none", "", "begin with no library on"}, {"others", "", "let everybody on this computer read the folder"},
				{"offline", "FOLDER", "have all of this folder on the disk, as with offline on"},
				{"write", "FOLDER", "let programs save in this folder, as with write on"},
				{"delete", "", "let them rename, move and delete in it too"}, {"never-delete", "", "refuse that to everybody as long as this drive runs"}, {"owner", "UID[:GID]", "who can save, and whom the files belong to, when that is not who runs this"}}, (*app).foreground},
		{"Drive", "folder", "[PATH]", "show or change where the libraries appear", "", forPrograms, (*app).folder},
		{"Drive", "tray", "[on | off]", "show or hide the icon in the taskbar of Windows",
			"The icon says how the drive is doing: a folder when all is well, one with an arrow while files are on their way, a red mark when you are needed, and a pale one when the drive or the network is down. A press on it opens a small window with the files that wait, and with a button for what you can do.\n\n  spoondrive tray off", forPrograms, (*app).tray},
		{"Drive", "cache", "[clear | size SIZE]", "show, limit or delete the copies on this disk",
			"What was read once opens again without SharePoint. When the limit is reached, copies that were read only once are deleted first.\n\n  spoondrive cache size 10G\n  spoondrive cache clear", forPrograms, (*app).cache},
		{"Programs", "mcp", "", "let agents and editors use spoondrive (MCP)",
			"The client starts it and talks to it over standard input and output. Most take this:\n\n  {\"mcpServers\": {\"spoondrive\": {\"command\": \"spoondrive\", \"args\": [\"mcp\"]}}}",
			[]flag{{"read-only", "", "offer only the tools that change nothing"}}, (*app).mcp},
		{"Help", "log", "", "show recent events", "", []flag{{"f", "", "keep showing new lines until Ctrl-C"},
			{"n", "COUNT", "show so many lines, and not the last 20"}, {"all", "", "show everything"}, asJSON}, (*app).log},
		{"Help", "doctor", "", "check this computer for problems", "", forPrograms, (*app).doctor},
		{"Help", "help", "[COMMAND]", "show this list, or more about one command", "", forPrograms, (*app).help},
		{"Help", "version", "", "print the version", "", forPrograms, (*app).version},
		{"Help", "completion", "SHELL", "print the completion script for a shell", "SHELL is bash, zsh, fish or powershell.", nil, (*app).completion},
		// Without a group they are not in the help: the first is run by systemd, or by the second on Windows, the third
		// by a sign-in, the fourth by the drive on Linux, the fifth by the second, the next three by Explorer, the one among them by the button of a browser, and the others at a press of Tab and when a release is made.
		{"", "serve", "", "", "", nil, (*app).serve},
		{"", "keep", "", "", "", nil, (*app).keep},
		{"", signin.Holding, "TO FROM", "", "", nil, (*app).hold},
		{"", "herald", "", "", "", nil, (*app).herald},
		{"", iconName, "", "", "", nil, (*app).icon},
		{"", service.FromMenu, "PATH", "", "", nil, (*app).fromMenu},
		{"", pressed, "DO ADDRESS NAME", "", "", nil, (*app).press},
		{"", service.KeepFromMenu, "PATH", "", "", nil, (*app).keepFromMenu},
		{"", service.LetGoFromMenu, "PATH", "", "", nil, (*app).letGoFromMenu},
		{"", "__complete", "", "", "", nil, (*app).complete},
		{"", "__man", "", "", "", nil, (*app).man},
	}
	here()
}

func named(name string) *command {
	if name == "letter" {
		// What it is on Windows.
		name = "folder"
	}
	if i := slices.IndexFunc(commands, func(c command) bool { return c.name == name }); i >= 0 {
		return &commands[i]
	}
	return nil
}

// Main runs a command and returns what the program ends with.
func Main(ctx context.Context, args []string, stdin, stdout, stderr *os.File) int {
	u := newUI(stdout, stderr)
	p, err := place.Find()
	if err != nil {
		fmt.Fprintln(stderr, "spoondrive:", err)
		return failed
	}
	a := &app{ui: u, ctx: ctx, places: p, client: service.Dial(p), stdin: stdin, showed: new(atomic.Bool), flags: map[string]string{}}
	if len(args) == 0 {
		// After a double-click the window would close before anybody has read it. With a command it may be a task of
		// Windows, and nobody is there to press a key.
		defer a.linger()
	}
	if len(args) > 0 && strings.HasPrefix(args[0], "chrome-extension://") {
		// A browser says who asks, and no command.
		return a.button(args[0])
	}
	if more := os.Getenv(rest); more != "" {
		// The programs that this one starts are not meant.
		_ = os.Unsetenv(rest)
		var words []string
		if json.Unmarshal([]byte(more), &words) != nil {
			return misused
		}
		args = append(args, words...)
	}
	err = a.dispatch(args)
	u.finish()
	asJSON := a.has("json") || slices.Contains(args, "--json")
	if a.has("json") && a.answer != nil {
		// Also beside an error: it is what was done or found until then.
		err = errors.Join(err, u.json(a.answer))
	}
	if err == nil {
		if len(a.notes) > 0 {
			_ = (&ui{out: u.err}).json(map[string][]string{"notes": a.notes})
		}
		return done
	}
	why := explain(err)
	why.notes = a.notes
	switch {
	case !asJSON:
		a.report(why)
	case !why.told:
		_ = (&ui{out: u.err}).json(why.Told())
	}
	return why.code
}

// linger keeps a window open that closes with this program, until somebody has read what it says.
func (a *app) linger() {
	if system.Alone() && a.asks() && a.ctx.Err() == nil {
		a.say("")
		_, _ = a.ask("Press Enter to close this window.")
	}
}

// explain turns any error into one that says what helps.
func explain(err error) *problem {
	p := &problem{code: failed, text: err.Error()}
	errors.As(err, &p)
	if errors.Is(err, context.Canceled) {
		p = &problem{code: failed, text: "stopped"}
	}
	// These two can come out of every command, and have one way out.
	if p.try == "" && errors.Is(err, config.ErrDamaged) {
		p.try = "spoondrive login"
	}
	if p.try == "" && errors.Is(err, service.ErrSilent) {
		p.try = "spoondrive up"
	}
	if p.try == "" && errors.Is(err, drive.ErrOffline) {
		p.text = away("", err)
		if pause := new(sharepoint.Pause); !errors.As(err, &pause) {
			p.try = "spoondrive doctor"
		}
	}
	return p
}

// kinds are the names of the codes, for programs.
var kinds = map[int]string{failed: "failed", misused: "usage", needLogin: "sign-in", service.RunningCode: "running"}

// told is a problem as a program reads it.
type told struct {
	Error string `json:"error"`
	Kind  string `json:"kind"`
	// More are lines under it, such as the names that were meant.
	More []string `json:"more,omitempty"`
	// Addresses are those of the libraries in More, where it has the ones of a site. The list need not know their names.
	Addresses []string `json:"addresses,omitempty"`
	// Try is a command that helps, and Tool the tool that does the same.
	Try  string `json:"try,omitempty"`
	Tool string `json:"tool,omitempty"`
	// Notes are said beside it, such as that a list is an old one.
	Notes  []string `json:"notes,omitempty"`
	Answer any      `json:"answer,omitempty"`
}

// Told is the problem for a program.
func (p *problem) Told() any {
	t := told{Error: p.text, Kind: kinds[p.code], More: p.more, Try: p.try, Notes: p.notes, Answer: p.answer}
	for _, k := range p.found {
		t.Addresses = append(t.Addresses, k.Host+(&url.URL{Path: k.Root}).EscapedPath())
	}
	return t
}

// report writes an error: what is wrong, and what to type.
func (a *app) report(p *problem) {
	fmt.Fprintf(a.err, "%s %s\n", a.mark(red, "spoondrive:"), a.fit(clean(p.text), 0, len("spoondrive: ")))
	for _, line := range p.more {
		line = a.fit(clean(line), 2, 0)
		if a.errColour {
			line = a.withCommands(plain, line)
		}
		fmt.Fprintf(a.err, "  %s\n", line)
	}
	if p.try != "" {
		a.try("Try:", p.try)
	}
}

func (a *app) dispatch(args []string) error {
	if len(args) == 0 {
		return a.home()
	}
	name, rest := args[0], args[1:]
	switch name {
	case "-h", "--help":
		name = "help"
	case "-v", "-V", "--version":
		name = "version"
	}
	c := named(name)
	if c == nil {
		p := &problem{code: misused, text: fmt.Sprintf("there is no command %q", name), try: "spoondrive help"}
		if near := nearest(name); near != "" {
			p.try = "spoondrive " + strings.Join(append([]string{near}, rest...), " ")
		}
		return p
	}
	if c.name == "__complete" {
		// What is being typed can look like an option.
		return c.run(a, rest)
	}
	words, err := a.parse(c, rest)
	if err != nil {
		return err
	}
	if a.has("json") {
		// What there is to say to a person goes nowhere. The answer comes at the end, in one piece.
		a.ui = &ui{out: io.Discard, err: a.err, now: a.now}
	}
	if a.has("help") {
		return a.help([]string{c.name})
	}
	// A command without arguments does not guess what one could mean.
	if c.args == "" && len(words) > 0 {
		return &problem{code: misused, text: fmt.Sprintf("%s takes no arguments", c.name), try: "spoondrive help " + c.name}
	}
	return c.run(a, words)
}

// parse takes the options out of the words. They can stand anywhere.
func (a *app) parse(c *command, args []string) (words []string, err error) {
	for i := 0; i < len(args); i++ {
		word := args[i]
		if word == "--" {
			return append(words, args[i+1:]...), nil
		}
		if !strings.HasPrefix(word, "-") || word == "-" {
			words = append(words, word)
			continue
		}
		name, value, given := strings.Cut(strings.TrimLeft(word, "-"), "=")
		if name == "h" || name == "help" {
			a.flags["help"] = ""
			continue
		}
		at := slices.IndexFunc(c.flags, func(f flag) bool { return f.name == name })
		if at < 0 {
			return nil, &problem{code: misused, text: fmt.Sprintf("%s has no option %s", c.name, word), try: "spoondrive help " + c.name}
		}
		if c.flags[at].value != "" && !given {
			if i++; i == len(args) {
				return nil, &problem{code: misused, text: fmt.Sprintf("%s needs %s after it", word, c.flags[at].value), try: "spoondrive help " + c.name}
			}
			value = args[i]
		}
		a.flags[name] = value
	}
	return words, nil
}

// others are words that people know from elsewhere.
var others = map[string]string{
	"mount": "on", "add": "on", "umount": "off", "unmount": "off", "remove": "off", "rm": "off", "list": "ls", "libraries": "ls",
	"rw": "write", "pin": "offline", "unpin": "offline", "open-for-changes": "write", "sync": "send", "push": "send", "upload": "send", "start": "up", "stop": "down", "signin": "login", "sign-in": "login", "signout": "logout", "logs": "log", "info": "status", "check": "doctor",
}

// nearest returns the command that somebody meant, or "".
func nearest(name string) string {
	if c := others[strings.ToLower(name)]; c != "" {
		return c
	}
	// Of a short word nothing would be left when two letters of it are wrong.
	best, least := "", 3
	if len(name) <= 3 {
		least = 2
	}
	for _, c := range commands {
		if c.group == "" {
			continue
		}
		if d := distance(strings.ToLower(name), c.name); d < least && d < len(c.name) {
			best, least = c.name, d
		}
	}
	return best
}

// distance is how many letters have to change to get from one word to another.
func distance(a, b string) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := range a {
		last := row[0]
		row[0] = i + 1
		for j := range b {
			cost := last
			if a[i] != b[j] {
				cost++
			}
			last = row[j+1]
			row[j+1] = min(cost, row[j]+1, row[j+1]+1)
		}
	}
	return row[len(b)]
}

func (a *app) help(words []string) error {
	if len(words) == 0 {
		var all []explained
		for _, c := range commands {
			if c.group != "" {
				all = append(all, c.explained())
			}
		}
		a.answer = all
	}
	if len(words) > 0 {
		c := named(words[0])
		if c == nil || c.group == "" {
			p := &problem{code: misused, text: fmt.Sprintf("there is no command %q", words[0]), try: "spoondrive help"}
			if near := nearest(words[0]); near != "" {
				p.try += " " + near
			}
			return p
		}
		a.answer = c.explained()
		a.say("%s", strings.TrimSpace(a.paint(copper, "spoondrive "+c.name)+" "+a.paint(dim, c.args)))
		a.say("%s", a.wrap(upper(c.what)+".", 0))
		if c.more != "" {
			a.say("")
			for paragraph := range strings.SplitSeq(c.more, "\n") {
				// A command to copy stays on its line.
				if strings.HasPrefix(paragraph, " ") {
					a.say("%s", a.example(paragraph))
				} else {
					a.say("%s", a.typed(plain, a.wrap(paragraph, 0)))
				}
			}
		}
		if len(c.flags) > 0 {
			a.say("")
			wide := 14
			for _, f := range c.shown() {
				wide = max(wide, len(dashed(f)))
			}
			for _, f := range c.shown() {
				flag := a.paint(copper, strings.TrimSuffix(dashed(f), " "+f.value))
				if f.value != "" {
					flag += " " + a.paint(dim, f.value)
				}
				a.beside(flag, wide, f.what)
			}
		}
		return nil
	}
	a.banner()
	a.say("\n%s %s", a.paint(dim, "Usage:"), "spoondrive COMMAND")
	wide := 0
	for _, c := range commands {
		if c.group != "" {
			wide = max(wide, len(c.name+" "+c.args))
		}
	}
	group := ""
	for _, c := range commands {
		if c.group == "" {
			continue
		}
		if c.group != group {
			group = c.group
			a.say("\n%s", a.paint(bold, group))
		}
		a.beside(a.paint(copper, c.name)+" "+a.paint(dim, c.args), wide, c.what)
	}
	a.say("\n%s", a.typed(dim, a.fit("spoondrive help COMMAND shows more about a command.", 0, 0)))
	return nil
}

// beside writes what something means beside it, or below it where the terminal is too narrow for two columns. wide
// is the width of the first one.
func (u *ui) beside(name string, wide int, what string) {
	if u.width > 0 && u.width < wide+4+20 {
		u.say("  %s\n      %s", strings.TrimRight(name, " "), u.wrap(what, 6))
		return
	}
	u.say("  %s%s  %s", name, strings.Repeat(" ", wide-width(name)), u.wrap(what, wide+4))
}

// example writes an indented line of the help: a command to copy, or one word of the command and what it means.
func (a *app) example(line string) string {
	word, what, two := strings.Cut(strings.TrimSpace(line), "  ")
	if !two || strings.Contains(word, " ") {
		// All of a command to copy can be typed, and the text of a file is none.
		if strings.HasPrefix(word, "spoondrive ") {
			return "  " + a.paint(copper, word)
		}
		return a.typed(plain, line)
	}
	return "  " + a.paint(copper, fmt.Sprintf("%-4s", word)) + "  " + a.typed(plain, a.wrap(what, 8))
}

// explained is a command as a program reads about it.
type explained struct {
	Name    string   `json:"name"`
	Args    string   `json:"args,omitempty"`
	What    string   `json:"what"`
	More    string   `json:"more,omitempty"`
	Options []option `json:"options,omitempty"`
}

type option struct {
	Name string `json:"name"`
	What string `json:"what"`
}

// shown are the options that people read about.
func (c *command) shown() []flag {
	return slices.DeleteFunc(slices.Clone(c.flags), func(f flag) bool { return f.what == "" })
}

func (c *command) explained() explained {
	e := explained{Name: c.name, Args: c.args, What: c.what, More: c.more}
	for _, f := range c.shown() {
		e.Options = append(e.Options, option{dashed(f), f.what})
	}
	return e
}

func dashed(f flag) string {
	s := "--" + f.name
	if len(f.name) == 1 {
		s = "-" + f.name
	}
	if f.value != "" {
		s += " " + f.value
	}
	return s
}

func upper(s string) string {
	if s == "" {
		return s
	}
	// A name can be at the beginning, and its first letter can be longer than one byte.
	first, n := utf8.DecodeRuneInString(s)
	return string(unicode.ToUpper(first)) + s[n:]
}

func (a *app) version([]string) error {
	a.answer = struct {
		Version string `json:"version"`
		Commit  string `json:"commit,omitempty"`
		Date    string `json:"date,omitempty"`
	}{version.Version, version.Commit, version.Date}
	line := a.paint(bold, "spoondrive "+version.Version)
	if version.Commit != "" {
		line += a.paint(dim, fmt.Sprintf(" (%s, %s)", version.Commit, version.Date))
	}
	a.say("%s", line)
	if driverNotice != "" {
		a.say("%s", a.paint(dim, driverNotice))
	}
	return nil
}

func (a *app) serve([]string) error {
	a.reintroduces()
	last := func() {
		if a.showed.Load() && os.Getenv("INVOCATION_ID") != "" {
			// systemd kills all that the drive has started. A window that is still open saves its profile first.
			signin.Dismiss(a.places.Left())
		}
	}
	return taken(service.Run(a.ctx, a.places, service.Options{Routes: a.routes, Warn: a.warn, Again: &service.Again{SignIn: a.anew, Able: a.able, Notify: a.notify}, Last: last}))
}

// taken has whoever started this for the drive see that another one runs.
func taken(err error) error {
	if errors.Is(err, service.ErrRunning) {
		return &problem{code: service.RunningCode, text: err.Error()}
	}
	return err
}

// Package cli has the commands. Each does one thing, says in one line what came of it, and when
// something went wrong also what to type next.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/kanggu12/spoondrive/internal/config"
	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/place"
	"github.com/kanggu12/spoondrive/internal/service"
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
	what  string
}

// app is what a command works with.
type app struct {
	*ui
	ctx    context.Context
	places place.Places
	client *service.Client
	stdin  *os.File
	flags  map[string]string
}

// has says whether an option was given.
func (a *app) has(name string) bool { _, ok := a.flags[name]; return ok }

var commands []command

// The list is made here because help looks into it, and Go does not allow such a circle.
func init() {
	asJSON := flag{"json", "", "print JSON, for programs"}
	commands = []command{
		{"Account", "login", "[ADDRESS]", "sign in, in a browser window",
			"Without an address, the sign-in leads to the SharePoint of your company. For another one, give it: contoso.sharepoint.com, or contoso for short.\n\nOn a computer without a screen, sign in to SharePoint on another one, and copy the Cookie header of a request out of the browser (F12, Network). Then run this here and paste it:\n\n  spoondrive login contoso.sharepoint.com --stdin",
			[]flag{{"browser", "PATH", "use this browser: Chrome, Edge, Chromium, Brave or Vivaldi"},
				{"stdin", "", "read a Cookie header from the terminal or a pipe"}}, (*app).login},
		{"Account", "logout", "[ADDRESS]", "sign out on this computer",
			"Deletes the sign-ins, the browser profile that was made for them, and the copies on this disk. With an address, only that server is signed out.", nil, (*app).logout},
		{"Libraries", "ls", "[WORDS]", "list the libraries you can open",
			"With WORDS, only libraries whose names contain all of them.",
			[]flag{{"refresh", "", "ask SharePoint again; otherwise the list is up to 10 minutes old"}, asJSON}, (*app).ls},
		{"Libraries", "on", "NAME...", "show libraries in your folder",
			"Part of the name is enough if only one library matches. An address copied from the browser works too: of a library, of a folder in one, or a link for sharing.", nil, (*app).on},
		{"Libraries", "off", "NAME...", "remove libraries from your folder",
			"Nothing on SharePoint changes. Files that are open can be read to their end.", nil, (*app).off},
		{"Libraries", "open", "[NAME]", "open the folder in the file manager", "", nil, (*app).open},
		{"Drive", "status", "", "show what is on and what is being read",
			"PARTS shows a file from its start to its end, filled where it was read.", []flag{asJSON,
				{"up", "", "print nothing, and end with 1 unless the drive is up"}, {"ready", "", "the same, unless every library can be read"}}, (*app).status},
		{"Drive", "up", "", "start the drive", "It also comes up by itself when you sign in to this computer, until it is taken down.", nil, (*app).up},
		{"Drive", "down", "", "stop the drive", "Libraries that are on come back at the next start.",
			[]flag{{"now", "", "stop even while programs use the folder"}}, (*app).down},
		{"Drive", "run", "[NAME...]", "keep the drive up here, until Ctrl-C",
			"For a container, or a system without systemd. The other commands work beside it.\n\nWith names, these libraries are on and no others. With a file, it signs in by itself, and again when there is something new in the file.",
			[]flag{{"server", "ADDRESS", "the server that the file is for"}, {"cookie", "FILE", "a file with the Cookie header of a sign-in"},
				{"cache", "SIZE", "how much the copies may take, as with cache size"}, {"others", "", "let everybody on this computer read the folder"}}, (*app).foreground},
		{"Drive", "folder", "[PATH]", "show or change where the libraries appear", "", nil, (*app).folder},
		{"Drive", "cache", "[clear | size SIZE]", "show, limit or delete the copies on this disk",
			"What was read once opens again without SharePoint. When the limit is reached, the least recently used copies are deleted first.\n\n  spoondrive cache size 10G\n  spoondrive cache clear", nil, (*app).cache},
		{"Help", "log", "", "show recent events", "", []flag{{"f", "", "keep showing new lines until Ctrl-C"}, {"all", "", "show everything, not just the last 20 lines"}}, (*app).log},
		{"Help", "doctor", "", "check this computer for problems", "", []flag{asJSON}, (*app).doctor},
		{"Help", "help", "[COMMAND]", "show this list, or details of one command", "", nil, (*app).help},
		{"Help", "version", "", "print the version", "", nil, (*app).version},
		{"Help", "completion", "bash | zsh | fish", "print the completion script for a shell", "", nil, (*app).completion},
		// Without a group they are not in the help: the first is run by systemd, the others at a
		// press of Tab and when a release is made.
		{"", "serve", "", "", "", nil, (*app).serve},
		{"", "__complete", "", "", "", nil, (*app).complete},
		{"", "__man", "", "", "", nil, (*app).man},
	}
}

func find(name string) *command {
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
	a := &app{ui: u, ctx: ctx, places: p, client: service.Dial(p), stdin: stdin, flags: map[string]string{}}
	err = a.dispatch(args)
	u.finish()
	if err == nil {
		return done
	}
	return a.report(err)
}

// report writes an error: what is wrong, and what to type.
func (a *app) report(err error) int {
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
		p.text, p.try = "no answer from SharePoint", "spoondrive doctor"
	}
	fmt.Fprintf(a.err, "%s %s\n", a.mark(red, "spoondrive:"), clean(p.text))
	for _, line := range p.more {
		fmt.Fprintf(a.err, "  %s\n", clean(line))
	}
	if p.try != "" {
		fmt.Fprintf(a.err, "%s %s\n", a.mark(dim, "Try:"), clean(p.try))
	}
	return p.code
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
	c := find(name)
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
				return nil, &problem{code: misused, text: fmt.Sprintf("%s needs a %s after it", word, c.flags[at].value), try: "spoondrive help " + c.name}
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
	"start": "up", "stop": "down", "signin": "login", "sign-in": "login", "signout": "logout", "logs": "log", "info": "status", "check": "doctor",
}

// nearest returns the command that somebody meant, or "".
func nearest(name string) string {
	if c := others[strings.ToLower(name)]; c != "" {
		return c
	}
	best, least := "", 3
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
	if len(words) > 0 {
		c := find(words[0])
		if c == nil || c.group == "" {
			p := &problem{code: misused, text: fmt.Sprintf("there is no command %q", words[0]), try: "spoondrive help"}
			if near := nearest(words[0]); near != "" {
				p.try += " " + near
			}
			return p
		}
		a.say("%s", strings.TrimSpace(a.paint(bold, "spoondrive "+c.name)+" "+c.args))
		a.say("%s", upper(c.what)+".")
		if c.more != "" {
			a.say("")
			for paragraph := range strings.SplitSeq(c.more, "\n") {
				// A command to copy stays on its line.
				if strings.HasPrefix(paragraph, " ") {
					a.say("%s", paragraph)
				} else {
					a.say("%s", a.wrap(paragraph, 0))
				}
			}
		}
		if len(c.flags) > 0 {
			a.say("")
			wide := 14
			for _, f := range c.flags {
				wide = max(wide, len(dashed(f)))
			}
			for _, f := range c.flags {
				a.say("  %-*s%s", wide+2, dashed(f), a.wrap(f.what, wide+4))
			}
		}
		return nil
	}
	a.say("%s  SharePoint as a folder, using your browser's sign-in", a.paint(bold, "spoondrive "+version.Version))
	a.say("\nUsage: spoondrive COMMAND")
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
		a.say("  %s %s%s  %s", c.name, a.paint(dim, c.args), strings.Repeat(" ", wide-len(c.name+" "+c.args)), c.what)
	}
	a.say("\nspoondrive help COMMAND shows the details of one.")
	return nil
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
	return strings.ToUpper(s[:1]) + s[1:]
}

func (a *app) version([]string) error {
	line := "spoondrive " + version.Version
	if version.Commit != "" {
		line += fmt.Sprintf(" (%s, %s)", version.Commit, version.Date)
	}
	a.say("%s", line)
	return nil
}

func (a *app) serve([]string) error {
	err := service.Run(a.ctx, a.places, service.Options{})
	if errors.Is(err, service.ErrRunning) {
		return &problem{code: service.RunningCode, text: err.Error()}
	}
	return err
}

// paste reads a sign-in from the standard input: all that was piped in, or what somebody pastes.
func (a *app) paste(host string) (string, error) {
	fd := int(a.stdin.Fd())
	was, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		// No terminal. A cookie is a few kilobytes, and more is a mistake.
		data, err := io.ReadAll(io.LimitReader(a.stdin, 1<<20))
		return string(data), err
	}
	// It is as good as a password, so it does not show. And a terminal that puts lines together
	// drops what is longer than 4,095 characters, which such a header can be.
	quiet := *was
	quiet.Lflag &^= unix.ECHO | unix.ICANON
	quiet.Cc[unix.VMIN], quiet.Cc[unix.VTIME] = 1, 0
	if err := unix.IoctlSetTermios(fd, unix.TCSETS, &quiet); err != nil {
		return "", err
	}
	defer unix.IoctlSetTermios(fd, unix.TCSETS, was)
	fmt.Fprintf(a.err, "Paste the Cookie header of %s and press Enter. It is not shown.\n", bare(host))
	pieces := make(chan string)
	go func() {
		defer close(pieces)
		for buf := make([]byte, 4096); ; {
			n, err := a.stdin.Read(buf)
			if err != nil {
				return
			}
			pieces <- string(buf[:n])
		}
	}()
	text := ""
	for {
		// A paste can have several lines. It is over when nothing follows after the end of one.
		var over <-chan time.Time
		if strings.HasSuffix(text, "\n") && strings.TrimSpace(text) != "" {
			over = time.After(300 * time.Millisecond)
		}
		select {
		case piece, more := <-pieces:
			before, _, ended := strings.Cut(piece, "\x04")
			text += before
			if !more || ended || len(text) > 1<<20 {
				return text, nil
			}
		case <-over:
			return text, nil
		case <-a.ctx.Done():
			return "", a.ctx.Err()
		}
	}
}

package cli

import (
	"cmp"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kanggu12/spoondrive/internal/extension"
	"github.com/kanggu12/spoondrive/internal/place"
	"github.com/kanggu12/spoondrive/internal/sharepoint"
	"github.com/kanggu12/spoondrive/internal/signin"
	"github.com/kanggu12/spoondrive/internal/system"
	"github.com/kanggu12/spoondrive/internal/version"
)

// pressed is the command that does what the button of a browser wants. It goes on when the browser ends the program that it has called.
const pressed = "__button"

// rest is the variable with more words for a command that the button starts. Everybody on a computer can read the words that a program is started with,
// and a link can be a key. What is in its environment only the same person can read.
const rest = "SPOONDRIVE_WORDS"

// quietly starts this program with more words that nobody else reads.
func quietly(c *exec.Cmd, more ...string) error {
	data, err := json.Marshal(more)
	c.Env = append(os.Environ(), rest+"="+string(data))
	return err
}

// met is the file with the names of the browsers that have the button, a line for each.
func met(p place.Places) string { return filepath.Join(p.State, "extension.browsers") }

// introduced is the file that tells browsers on Windows where the program is.
func introduced(p place.Places) string { return filepath.Join(p.State, "extension.json") }

// loaded is the folder that a browser loads the extension from.
func loaded(p place.Places) string { return filepath.Join(p.State, "extension") }

// added is whether the button is ready for browsers, for a program.
type added struct {
	On     bool   `json:"on"`
	Folder string `json:"folder,omitempty"`
	// Browsers are those that have it.
	Browsers []string `json:"browsers"`
}

// extension puts the button for browsers on this computer and says how a browser gets it, or takes it away.
func (a *app) extension(words []string) error {
	if len(words) > 1 || len(words) == 1 && words[0] != "on" && words[0] != "off" {
		return &problem{code: misused, text: "extension takes on or off", try: "spoondrive help extension"}
	}
	if len(words) == 1 && words[0] == "off" {
		there := extension.Introduced(introduced(a.places))
		if err := a.withdrawn(); err != nil {
			return err
		}
		a.answer = added{Browsers: []string{}}
		if !there {
			a.say("No browser has the button.")
			return nil
		}
		a.say("The button is taken away. It leaves a browser when that starts the next time.")
		return nil
	}
	if signin.OnWSL() {
		return &problem{code: failed, text: "the browser is on Windows, and the button needs spoondrive there. This one is in Linux", try: "spoondrive open LINK"}
	}
	if !screen() {
		return &problem{code: failed, text: "this computer has no screen for a browser", try: "spoondrive open LINK"}
	}
	if err := a.introduces(); err != nil {
		return err
	}
	dir, has := loaded(a.places), a.browsers()
	a.answer = added{true, dir, has}
	if a.has("json") {
		return nil
	}
	a.stepsTo(dir)
	if len(has) > 0 {
		a.did(strings.Join(has, " and ") + " has the button already")
		return nil
	}
	if !a.asks() {
		return nil
	}
	return a.awaits()
}

// stepsTo says how a browser gets the button.
func (a *app) stepsTo(dir string) {
	page := "chrome://extensions"
	if b, err := signin.Find(""); err == nil && strings.Contains(b.Name, "Edge") {
		page = "edge://extensions"
	}
	a.say("\n  %s\n", a.fit("A button in Chrome, Edge or Chromium opens what you see on SharePoint in the file manager. The browser gets it once:", 2, 0))
	for i, s := range [][2]string{{"Open", page}, {"Turn on", "Developer mode, which stays on"}, {"Press", "Load unpacked"}, {"Choose", a.places.Seen(dir)}} {
		a.say("  %s  %-9s %s", a.paint(dim, string(rune('1'+i))), s[0], a.paint(bold, s[1]))
	}
	a.say("")
	if c, err := clipboard(); err == nil && a.asks() && toClipboard(c, dir) == nil {
		text := "The path of that folder is on the clipboard."
		if !signin.OnWindows() {
			// The window for a folder begins with what was used last there, and takes no path then.
			text += " In the window that asks for it, press Home and then Ctrl+L."
		}
		a.say("  %s\n", a.paint(dim, a.fit(text, 2, 0)))
	}
}

// awaits waits until a browser has the button, which says so itself.
func (a *app) awaits() error {
	a.wait("Browser", "waiting for it. Ctrl-C ends only this command")
	defer a.erase()
	for end := time.Now().Add(15 * time.Minute); time.Now().Before(end); {
		if has := a.browsers(); len(has) > 0 {
			a.erase()
			a.answer = added{true, loaded(a.places), has}
			a.did(strings.Join(has, " and ") + " has the button. The piece of a puzzle beside the address has it, and the pin there keeps it in view")
			return nil
		}
		select {
		case <-a.ctx.Done():
			// All is ready by then, and the browser can come later.
			return nil
		case <-time.After(300 * time.Millisecond):
		}
	}
	return nil
}

// introduces puts the files there and tells the browsers about the program. Done once more, it changes only what is new.
func (a *app) introduces() error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if err := extension.Put(loaded(a.places), version.Version); err != nil {
		return err
	}
	return extension.Introduce(introduced(a.places), self)
}

// reintroduces does that at the start of the drive, for somebody who has the button: a new version has new files, and can be in another place.
func (a *app) reintroduces() {
	if extension.Introduced(introduced(a.places)) {
		// Without it the button goes on as it was, or says itself what is missing.
		_ = a.introduces()
	}
}

// withdrawn takes all of it away again.
func (a *app) withdrawn() error {
	errs := []error{extension.Forget(introduced(a.places)), extension.Delete(loaded(a.places))}
	if err := os.Remove(met(a.places)); err != nil && !errors.Is(err, os.ErrNotExist) {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// browsers are those that have said that they have the button.
func (a *app) browsers() []string {
	data, _ := os.ReadFile(met(a.places))
	return append([]string{}, strings.FieldsFunc(string(data), func(r rune) bool { return r == '\n' })...)
}

// button answers a browser in which somebody has pressed the button. origin is who the browser says it is.
func (a *app) button(origin string) int {
	if origin != extension.Origin {
		return misused
	}
	if err := extension.Serve(a.stdin, os.Stdout, a.grant); err != nil {
		return failed
	}
	return done
}

// grant does what the button wants, in a program of its own: a browser ends this one when it closes, or when the extension is loaded anew.
func (a *app) grant(w extension.Wish) extension.Answer {
	if w.Do == "hello" {
		name := clean(w.Browser)
		if has := a.browsers(); name != "" && len(has) < 10 && !slices.Contains(has, name) {
			_ = place.Jot(met(a.places), []byte(strings.Join(append(has, name), "\n")+"\n"))
		}
		return extension.Answer{OK: true, Title: version.Version}
	}
	var is extension.Answer
	self, err := os.Executable()
	if err == nil {
		c := exec.Command(self, pressed)
		system.Outlive(c)
		var out []byte
		if err = quietly(c, "--", w.Do, w.Address, w.For); err == nil {
			out, err = c.Output()
		}
		if err == nil {
			err = json.Unmarshal(out, &is)
		}
	}
	if err != nil {
		return extension.Answer{Title: "It did not work", Text: err.Error(), Command: "spoondrive doctor"}
	}
	return is
}

// press is that program, and writes the answer as JSON. What goes wrong is a part of it.
func (a *app) press(words []string) error {
	if len(words) != 3 {
		return &problem{code: misused, text: "this is for the button of a browser"}
	}
	do, address, chosen := words[0], words[1], words[2]
	open := []string{"open"}
	if address != "" {
		open = append(open, "--", address)
	}
	steps := [][]string{open}
	switch do {
	case "open":
	case "on":
		steps = [][]string{{"on", "--whole", "--", cmp.Or(chosen, address)}, open}
	case "login":
		login := []string{"login"}
		if host, err := sharepoint.ParseHost(address); err == nil && address != "" {
			login = append(login, "--", host)
		}
		steps = [][]string{login, open}
		if chosen != "" {
			// Somebody was about to turn this on, and that goes on now.
			steps = [][]string{login, {"on", "--whole", "--", chosen}, open}
		}
	default:
		return &problem{code: misused, text: "the button wants something that this version does not know"}
	}
	var out []byte
	var on []placed
	for _, s := range steps {
		var why *told
		if out, why = a.does(s); why != nil && s[0] == "open" && len(on) > 0 && strings.HasPrefix(why.Try, "spoondrive on ") {
			// The page is one of the site and in none of its libraries, such as a list. What was turned on for it is what there is to see.
			out, why = a.does([]string{"open", "--", on[0].Name})
		}
		if why != nil {
			return a.json(refusal(*why, s[0], cmp.Or(chosen, address)))
		}
		if s[0] == "on" {
			_ = json.Unmarshal(out, &on)
		}
	}
	var to shown
	_ = json.Unmarshal(out, &to)
	return a.json(extension.Answer{OK: true, Title: "Opened", Text: a.places.Short(cmp.Or(to.File, to.Folder))})
}

// does runs a command as a program of its own, and returns its answer or what went wrong.
func (a *app) does(words []string) ([]byte, *told) {
	self, err := os.Executable()
	if err != nil {
		return nil, &told{Error: err.Error()}
	}
	c := exec.CommandContext(a.ctx, self, words[0], "--json")
	system.Apart(c)
	if err := quietly(c, words[1:]...); err != nil {
		return nil, &told{Error: err.Error()}
	}
	out, err := c.Output()
	if err == nil {
		return out, nil
	}
	why, left := new(told), new(exec.ExitError)
	if !errors.As(err, &left) || json.Unmarshal(left.Stderr, why) != nil || why.Error == "" {
		return nil, &told{Error: err.Error(), Try: "spoondrive doctor"}
	}
	return nil, why
}

// refusal turns what went wrong with a command into words and buttons for somebody who looks at a browser. wanted is the library that on was for.
func refusal(why told, command, wanted string) extension.Answer {
	title, text := sentence(why.Error)
	is := extension.Answer{Title: upper(title), Text: text}
	switch {
	case strings.HasPrefix(why.Try, "spoondrive login"):
		is.Choices = []extension.Choice{{Label: "Sign in", Do: "login"}}
		if command == "on" {
			is.Choices[0].For = wanted
		}
	case command == "on" && len(why.More) > 1 && strings.HasPrefix(why.Try, "spoondrive on "):
		// A site with several libraries, and somebody knows which one it is.
		for i, name := range why.More {
			one := extension.Choice{Label: name, Do: "on", For: name}
			if len(why.Addresses) == len(why.More) {
				// A name can mean another library, or none, when the list does not have this one.
				one.For = why.Addresses[i]
			}
			is.Choices = append(is.Choices, one)
		}
		return is
	case command == "open" && strings.HasPrefix(why.Try, "spoondrive on") && wanted != "":
		is.Choices = []extension.Choice{{Label: "Turn it on", Do: "on"}}
	case strings.HasPrefix(why.Try, "spoondrive ls"), strings.HasPrefix(why.Try, "spoondrive find"), strings.HasPrefix(why.Try, "spoondrive help"):
		// What a terminal shows leads nowhere from here.
	default:
		is.Command = why.Try
	}
	if len(why.More) > 0 && len(is.Choices) == 0 {
		is.Text = strings.TrimSpace(is.Text + " " + strings.Join(why.More, ", "))
	}
	return is
}

// sentence takes the first sentence off a text. Names are in it too, such as "01. Plan", and the dot in one is not its end.
func sentence(text string) (first, rest string) {
	quoted := false
	for i := 0; i+2 < len(text); i++ {
		switch {
		case text[i] == '"':
			quoted = !quoted
		case i > 0 && !quoted && text[i] == '.' && text[i+1] == ' ' && (text[i-1] < '0' || text[i-1] > '9') && text[i+2] >= 'A' && text[i+2] <= 'Z':
			return text[:i], text[i+2:]
		}
	}
	return text, ""
}

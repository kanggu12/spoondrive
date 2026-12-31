package cli

import (
	"context"
	"errors"
	"net/url"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/kanggu12/spoondrive/internal/config"
	"github.com/kanggu12/spoondrive/internal/notice"
	"github.com/kanggu12/spoondrive/internal/service"
	"github.com/kanggu12/spoondrive/internal/signin"
)

// page is where a browser shows something, for a program.
type page struct {
	service.Address
	// Opened is whether a browser was started.
	Opened bool `json:"opened"`
}

// web shows a file or a folder in the browser, where several people can work in one document at the same time.
func (a *app) web(words []string) error {
	// Without a path it is the folder that the shell is in.
	word := "."
	if len(words) > 0 {
		if word = strings.Join(words, " "); strings.TrimSpace(word) == "" {
			return &problem{code: misused, text: "the path is empty", try: "spoondrive help web"}
		}
	}
	if err := a.running(); err != nil {
		return err
	}
	at := a.place(word)
	if filepath.IsAbs(at) && (word == "." || word == "./") {
		if c, err := config.Load(a.places); err == nil && !within(c.Folder, at) {
			return wrong("spoondrive help web", "this folder is in no library that is on")
		}
	}
	var to page
	err := a.patiently("Page", "looking for it", func() error { return a.client.Ask(a.ctx, "address", url.Values{"path": {at}}, &to.Address) })
	a.arrived()
	if r := (*service.Refusal)(nil); errors.As(err, &r) {
		if now := a.calledNow(at); now != "" {
			return wrong("spoondrive web "+quoted(now), "%s is called %s now", at, now)
		}
	}
	if err != nil {
		return a.answered("web", err)
	}
	if !a.has("print") {
		to.Opened = a.browse(to.Address.Address) == nil
	}
	a.answer = to
	if !to.Opened {
		// Also on a computer without a screen this is of use: somebody copies it.
		a.say("%s", to.Address.Address)
		return nil
	}
	a.say("Opened %s in the browser", to.Path)
	return nil
}

// within says whether a path is a folder or something in it.
func within(folder, at string) bool {
	rest, err := filepath.Rel(folder, at)
	return err == nil && rest != ".." && !strings.HasPrefix(rest, ".."+string(filepath.Separator))
}

// fromMenu is web for the menu of Explorer. There is no terminal, so a notification says what went wrong.
func (a *app) fromMenu(words []string) error {
	err := a.web(words)
	if err == nil {
		to, is := a.answer.(page)
		if !is || to.Opened {
			return nil
		}
		err = errors.New("no browser started. The address is " + to.Address.Address)
	}
	ctx, stop := context.WithTimeout(a.ctx, time.Minute)
	defer stop()
	pressed, failed := notice.Show(ctx, notice.Notice{Title: "It did not open in the browser", Text: upper(oneLine(err)) + ".", Button: "Open folder", Tag: "browser", Command: "spoondrive open"})
	if failed != nil || !pressed {
		return err
	}
	return a.open(nil)
}

// browse opens an address in the browser that a person uses, which is mostly signed in there already.
func (a *app) browse(address string) error {
	if signin.OnWindows() {
		// It takes the address as it is. The usual way through cmd.exe would read the signs & and % in it.
		return a.launch(exec.Command(signin.InWindows(`C:\Windows\System32\rundll32.exe`), "url.dll,FileProtocolHandler", address))
	}
	if !screen() {
		return errors.New("this computer has no screen")
	}
	return a.launch(exec.Command("xdg-open", address))
}

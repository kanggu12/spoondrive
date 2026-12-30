package cli

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kanggu12/spoondrive/internal/config"
	"github.com/kanggu12/spoondrive/internal/notice"
	"github.com/kanggu12/spoondrive/internal/sharepoint"
	"github.com/kanggu12/spoondrive/internal/signin"
)

// page is where a browser shows something, for a program.
type page struct {
	Path    string `json:"path"`
	Address string `json:"address"`
	// Opened is whether a browser was started.
	Opened bool `json:"opened"`
}

// web shows a file or a folder in the browser, where several people can work in one document at the same time.
func (a *app) web(words []string) error {
	c, err := config.Load(a.places)
	if err != nil {
		return err
	}
	// Without a path it is the folder that the shell is in.
	word := "."
	if len(words) > 0 {
		if err := filled("web", words); err != nil {
			return err
		}
		word = strings.Join(words, " ")
	}
	to, err := a.pageOf(c, word)
	if err != nil {
		if len(words) == 0 {
			return wrong("spoondrive help web", "this folder is in no library that is on")
		}
		return err
	}
	if !a.has("print") {
		to.Opened = a.browse(to.Address) == nil
	}
	a.answer = to
	if !to.Opened {
		// Also on a computer without a screen this is of use: somebody copies it.
		a.say("%s", to.Address)
		return nil
	}
	a.say("Opened %s in the browser", to.Path)
	return nil
}

// pageOf finds what somebody means and where a browser shows it. That takes no answer of the server.
func (a *app) pageOf(c config.Config, word string) (page, error) {
	at := strings.TrimSuffix(a.inside(c, word), "/")
	l, rest, in := inLibrary(c.On, at)
	if in && rest == "" {
		return page{Path: at, Address: sharepoint.Page(l.Host, l.Root, "", true)}, nil
	}
	if in {
		// The folder says whether it is one, and whether it is there.
		if err := a.running(); err != nil {
			return page{}, err
		}
		is, err := os.Stat(filepath.Join(c.Folder, filepath.FromSlash(at)))
		if errors.Is(err, fs.ErrNotExist) {
			return page{}, wrong("spoondrive find "+quoted(path.Base(at)), "there is no %s", at)
		}
		if err != nil {
			return page{}, err
		}
		return page{Path: at, Address: sharepoint.Page(l.Host, l.Root, rest, is.IsDir())}, nil
	}
	// The folder of a site has its libraries in it.
	if i := slices.IndexFunc(c.On, func(l config.Library) bool { return path.Dir(l.Name) == at }); i >= 0 {
		return page{Path: at, Address: sharepoint.Page(c.On[i].Host, c.On[i].Web, "", true)}, nil
	}
	// A part of the name of a library does, as for the other commands.
	if found := amongOn(c.On, word); len(found) > 0 {
		l, err := one(word, found, "web")
		if err != nil {
			return page{}, err
		}
		return page{Path: l.Name, Address: sharepoint.Page(l.Host, l.Root, "", true)}, nil
	}
	return page{}, wrong("spoondrive find "+quoted(path.Base(filepath.ToSlash(word))), "there is no %s in a library that is on", word)
}

// fromMenu is web for the menu of Explorer. There is no terminal, so a notification says what went wrong.
func (a *app) fromMenu(words []string) error {
	err := a.web(words)
	if err == nil {
		return nil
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

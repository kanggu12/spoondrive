package cli

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/kanggu12/spoondrive/internal/config"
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
	word := "."
	if len(words) > 0 {
		if err := filled("web", words); err != nil {
			return err
		}
		word = strings.Join(words, " ")
	}
	at := strings.TrimSuffix(a.inside(c, word), "/")
	l, rest, in := inLibrary(c.On, at)
	if !in {
		if len(words) == 0 {
			return wrong("spoondrive web "+quoted("Finance/Documents/Plan.docx"), "this folder is in no library that is on")
		}
		if found := amongOn(c.On, word); len(found) > 0 {
			if l, err = one(word, found, "web"); err != nil {
				return err
			}
			rest, at = "", l.Name
		} else {
			return wrong("spoondrive find "+quoted(path.Base(filepath.ToSlash(word))), "there is no %s in a library that is on", word)
		}
	}
	folder := true
	if rest != "" {
		if err := a.running(); err != nil {
			return err
		}
		is, err := os.Stat(filepath.Join(c.Folder, filepath.FromSlash(at)))
		if errors.Is(err, fs.ErrNotExist) {
			return wrong("spoondrive find "+quoted(path.Base(at)), "there is no %s", at)
		}
		if err != nil {
			return err
		}
		folder = is.IsDir()
	}
	to := page{Path: at, Address: a.pageOf(a.ctx, l, rest, folder)}
	if !a.has("print") {
		to.Opened = a.browse(to.Address) == nil
	}
	a.answer = to
	if !to.Opened {
		// Also on a computer without a screen this is of use: somebody copies it.
		a.say("%s", to.Address)
		return nil
	}
	a.say("Opened %s in the browser", at)
	return nil
}

// pageOf returns the address at which a browser shows something in a library.
func (a *app) pageOf(ctx context.Context, l config.Library, p string, folder bool) string {
	ctx, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	return a.server(l.Host).Page(ctx, l.Web, l.Root, p, folder)
}

// browse opens an address in the browser that a person uses, which is mostly signed in there already.
func (a *app) browse(address string) error {
	if !strings.HasPrefix(address, "https://") && !strings.HasPrefix(address, "http://127.0.0.1") {
		// Other programs than a browser listen to other words.
		return errors.New("that is no address of a page")
	}
	if signin.OnWindows() {
		return a.launch(exec.Command(signin.InWindows(`C:\Windows\System32\rundll32.exe`), "url.dll,FileProtocolHandler", address))
	}
	if !screen() {
		return errors.New("this computer has no screen")
	}
	return a.launch(exec.Command("xdg-open", address))
}

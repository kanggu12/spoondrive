package cli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kanggu12/spoondrive/internal/config"
	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/mount"
	"github.com/kanggu12/spoondrive/internal/service"
	"github.com/kanggu12/spoondrive/internal/sharepoint"
	"github.com/kanggu12/spoondrive/internal/signin"
	"github.com/kanggu12/spoondrive/internal/system"
	"github.com/kanggu12/spoondrive/internal/version"
)

// finding is one thing that was checked.
type finding struct {
	Name string `json:"name"`
	OK   bool   `json:"ok"`
	Note string `json:"note"`
	// Fix is what helps, when it is not in order.
	Fix string `json:"fix,omitempty"`
}

// doctor checks all that the drive stands on, from the system up to the server.
func (a *app) doctor([]string) error {
	c, damaged := config.Load(a.places)
	var all []finding
	add := func(name string, ok bool, note, fix string) {
		f := finding{Name: name, OK: ok, Note: note}
		if !ok {
			f.Fix = fix
		}
		all = append(all, f)
		// Each shows up as soon as it is known, because the server can take a while.
		mark := a.paint(green, "ok   ")
		if !ok {
			mark = a.paint(red, "FAIL ")
		}
		a.say("  %s %-10s %s", mark, name, a.typed(plain, a.fit(note, 19, 0)))
		if f.Fix != "" {
			a.say("  %s %-10s %s %s", "     ", "", a.paint(dim, "Try:"), a.paint(copper, f.Fix))
		}
	}
	a.say("%s", a.paint(bold, "spoondrive "+version.Version))

	if damaged != nil {
		add("Settings", false, damaged.Error(), "spoondrive login")
	}
	// What the system has to have.
	add(driver())
	if err := mount.Usable(c.Folder); err != nil {
		add("Folder", false, oneLine(err), "spoondrive folder "+quoted(another(c.Folder)))
	} else {
		add("Folder", true, a.places.Short(c.Folder), "")
	}
	st, up := a.client.Status()
	if up == nil && st.Foreground {
		add("Start", true, "the drive is up for as long as spoondrive run is", "")
	} else if by := service.Kept(); by != "" {
		add("Start", true, by, "")
	} else {
		add("Start", true, "no systemd here. Run spoondrive up after each restart", "")
	}
	again := "spoondrive login"
	in := slices.ContainsFunc(c.Accounts, func(one config.Account) bool { return !a.server(one.Host).SignedOut() })
	if up == nil {
		// The drive knows more: a sign-in can have ended that is still here.
		in = slices.ContainsFunc(st.Accounts, func(one service.Account) bool { return one.State != service.SignedOut })
	}
	switch b, err := signin.Find(""); {
	case err == nil:
		add("Browser", true, b.Name, "")
	case in:
		add("Browser", true, "none, and none is needed while you are signed in", "")
	case errors.Is(err, signin.ErrNoBrowser):
		again = installBrowser()
		add("Browser", false, oneLine(err), again)
	case errors.Is(err, signin.ErrNoScreen):
		add("Browser", true, "none, and none is needed: this computer has no screen", "")
	default:
		add("Browser", false, oneLine(err), again)
	}
	free, err := space(a.places.Copies)
	has := a.copied(c)
	// Copies that are there already need no more room.
	if need := c.Copies - has; err == nil && free < need {
		add("Copies", false, fmt.Sprintf("%s are free, and the copies may still take %s", bytes(free), bytes(need)),
			"spoondrive cache size "+half(free+has))
	} else {
		add("Copies", true, fmt.Sprintf("%s, and %s are free on the disk", of(has, c.Copies), bytes(free)), "")
	}

	// What the drive itself says, and the servers.
	switch {
	case errors.Is(up, service.ErrDown):
		if len(c.On) > 0 {
			add("Drive", false, "down", "spoondrive up")
		} else {
			add("Drive", true, "down, and nothing is on", "")
		}
	case up != nil:
		add("Drive", false, up.Error(), "spoondrive down --now")
	case st.Older():
		add("Drive", false, "another version still runs ("+st.Version+")", "spoondrive up")
	default:
		add("Drive", true, "up since "+a.day(st.Since), "")
	}
	for _, l := range st.Libraries {
		// All folders of a library are in one place, and one line says it.
		if i := slices.IndexFunc(l.Offline, func(k drive.Stock) bool { return strings.HasPrefix(k.Why, service.Unusable) }); i >= 0 {
			add("Offline", false, l.Name+": "+oneLine(errors.New(l.Offline[i].Why)), "")
		}
	}
	if len(c.Accounts) == 0 {
		add("Account", false, "nobody is signed in", again)
	}
	for _, one := range c.Accounts {
		begin := time.Now()
		who, err := a.server(one.Host).Me(a.ctx, "")
		took := time.Since(begin).Milliseconds()
		switch {
		case err == nil || errors.Is(err, drive.ErrDenied):
			add("Account", true, fmt.Sprintf("%s, answered in %d ms", person("", who.Email, one.Host), took), "")
		case errors.Is(err, drive.ErrSignedOut):
			add("Account", false, "signed out of "+bare(one.Host), again)
		default:
			try := curl + " -I " + one.Host
			if pause := new(sharepoint.Pause); errors.As(err, &pause) {
				// It would answer, and there is nothing to do.
				try = ""
			}
			add("Account", false, away(one.Host, err), try)
		}
	}

	for _, l := range a.closed(c) {
		add("Library", false, "you cannot open "+l.Name+". "+service.Closed(l), "spoondrive off "+quoted(l.Name))
	}

	bad := 0
	for _, f := range all {
		if !f.OK {
			bad++
		}
	}
	a.answer = all
	if bad > 0 {
		return &problem{code: failed, text: plural(bad, "problem", "problems") + " found", told: true}
	}
	a.say("%s", a.paint(green, "No problems found."))
	return nil
}

// closed returns the libraries that nobody can open here any more. The drive knows only of those that somebody has wanted to open, and
// may not have heard yet that one of them is open again.
func (a *app) closed(c config.Config) []config.Library {
	ctx, stop := context.WithTimeout(a.ctx, 10*time.Second)
	defer stop()
	no, servers := make([]bool, len(c.On)), map[string]*sharepoint.Server{}
	var each sync.WaitGroup
	for i, l := range c.On {
		s := servers[l.Host]
		if s == nil {
			s = a.server(l.Host)
			servers[l.Host] = s
		}
		if s.SignedOut() {
			continue
		}
		each.Go(func() {
			// No answer says nothing about the library, and the line about the account has that.
			_, err := s.Files(l.Root, l.Web).Stat(ctx, "")
			no[i] = errors.Is(err, drive.ErrDenied) || errors.Is(err, drive.ErrNotFound)
		})
	}
	each.Wait()
	var all []config.Library
	for i, l := range c.On {
		if no[i] {
			all = append(all, l)
		}
	}
	return all
}

// half is half of a size, as cache size takes it.
func half(n int64) string {
	if n >= 2<<30 {
		return fmt.Sprintf("%dG", n>>31)
	}
	return fmt.Sprintf("%dM", max(1, n>>21))
}

// copied is how many bytes the copies have.
func (a *app) copied(c config.Config) int64 {
	copies, err := drive.OpenCopies(a.places.Copies, 1<<62)
	if err != nil {
		return 0
	}
	has, _ := copies.Size()
	return has
}

// space is how many bytes are free where a folder is, or will be.
func space(folder string) (int64, error) {
	for {
		free, err := system.Space(folder)
		if err == nil {
			return free, nil
		}
		above := filepath.Dir(folder)
		if above == folder {
			return 0, err
		}
		folder = above
	}
}

package cli

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/kanggu12/spoondrive/internal/config"
	"github.com/kanggu12/spoondrive/internal/extension"
	"github.com/kanggu12/spoondrive/internal/mount"
	"github.com/kanggu12/spoondrive/internal/service"
)

// reset takes everything back to how it was after the installation. It can be stopped and run again,
// and does then what is left to do.
func (a *app) reset([]string) error {
	c, err := config.Load(a.places)
	if err != nil && !errors.Is(err, config.ErrDamaged) {
		return err
	}
	// What keeps the drive in the foreground ends with it, and in a container this command does too,
	// before it has done anything. There the drive goes on, with nothing in it.
	a.wait("Drive", "asking what it does")
	st, how := a.client.Status()
	a.erase()
	stays := st.Foreground || firstProcess()
	err = a.settled(func(string) bool { return true })
	if err != nil && !errors.Is(err, config.ErrDamaged) {
		return err
	}
	if !a.has("yes") {
		if !a.asks() {
			return &problem{code: misused, text: "reset deletes the sign-in, the settings and the copies, and asks before it does", try: "spoondrive reset --yes"}
		}
		var does []string
		for _, one := range c.Accounts {
			does = append(does, "signs out of "+bare(one.Host))
		}
		what := "the settings, the copies and the log"
		if stays {
			what = "the settings and the copies"
		}
		does = append(does, "takes the libraries out of "+a.places.Short(c.Folder), "deletes "+what+" on this computer")
		if !stays && extension.Introduced(introduced(a.places)) {
			does = append(does, "takes the button away from the browsers")
		}
		a.say("\n  %s\n", a.paint(bold, "Starting over does this:"))
		for _, one := range does {
			a.say("    %s %s", a.paint(dim, a.either("•", "-")), a.fit(one, 6, 0))
		}
		a.say("\n  %s\n", a.fit("Nothing on SharePoint changes.", 2, 0))
		if !a.agree("  "+a.paint(bold, "Reset?"), false) {
			return &problem{code: failed, text: "nothing was changed"}
		}
	}
	// Everything is said at the end, in one piece.
	said := a.ui
	a.ui = &ui{out: io.Discard, err: a.err, now: a.now}
	defer func() { a.ui = said }()
	if stays {
		if programs := mount.Users(c.Folder); len(programs) > 0 && !a.has("now") {
			return a.inUse(programs, "reset")
		}
	} else if err := a.goDown(how); err != nil {
		var p *problem
		if errors.As(err, &p) {
			p.try = strings.Replace(p.try, "spoondrive down", "spoondrive reset", 1)
		}
		return err
	}
	// What cannot be deleted now keeps nothing else from going.
	var errs []error
	remove := func(paths ...string) {
		// One name at a time, and never what is below it.
		for _, path := range paths {
			if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
			}
		}
	}
	// The settings go first, because a drive that is up cannot do anything with damaged ones.
	remove(a.places.Config, a.places.Config+".damaged")
	errs = append(errs, a.logout(nil))
	if !stays {
		errs = append(errs, a.withdrawn())
	}
	if !stays {
		moved, err := service.Rescue(a.places, c, config.Config{})
		a.moved, errs = append(a.moved, moved...), append(errs, err)
	}
	// A drive that was started with a sign-in or with libraries takes them again, as the first time.
	remove(a.given())
	if !stays {
		remove(a.places.Log(), a.places.Log()+".1", a.places.Sessions(), a.places.Sessions()+".lock", a.places.Libraries(), a.places.Renewal(), a.places.Requests(), a.places.Deleted(), a.places.Conflicts(), a.places.Lock(), a.places.Socket, a.places.Window(), a.places.Left(),
			filepath.Join(a.places.State, "libraries.lock"), filepath.Join(a.places.State, "config.lock"))
		// The copies are in folders of their own, by the first two letters of their names.
		folders, _ := filepath.Glob(filepath.Join(a.places.Copies, "[0-9a-f][0-9a-f]"))
		folders = append(folders, a.places.Browser(), filepath.Dir(a.places.Socket), a.places.State, a.places.Copies, a.places.AllKept(), filepath.Dir(a.places.Copies), filepath.Dir(a.places.Config))
		// Another folder than the usual one was there before, or somebody made it.
		if fresh, err := config.Load(a.places); err == nil && fresh.Folder == c.Folder {
			folders = append(folders, c.Folder)
		}
		for _, path := range folders {
			// This takes only empty ones. What somebody put there stays, a link to another disk too.
			if i, err := os.Lstat(path); err == nil && i.IsDir() {
				_ = os.Remove(path)
			}
		}
	}
	a.ui = said
	if err := errors.Join(errs...); err != nil {
		return &problem{code: failed, text: "something could not be deleted, and the rest is gone", more: strings.Split(err.Error(), "\n"), try: "spoondrive reset"}
	}
	went, _ := a.answer.(gone)
	if a.live && !a.has("yes") {
		a.say("")
	}
	for _, one := range c.Accounts {
		went.Hosts = append(went.Hosts, one.Host)
		a.did("Signed out of " + bare(one.Host))
	}
	a.answer = went
	if went.Bytes > 0 {
		a.did("Deleted " + bytes(went.Bytes) + " of copies from this disk")
	}
	a.kept()
	if os.Getenv("SPOONDRIVE_UNINSTALL") != "" {
		// The program itself goes next, and there is nothing more to do with it.
		return nil
	}
	a.did("spoondrive is as it was after the installation")
	if a.live {
		a.next("spoondrive")
	}
	return nil
}

// firstProcess says whether this is a container that runs the drive as its first process.
func firstProcess() bool {
	first, err := os.Readlink("/proc/1/exe")
	self, serr := os.Readlink("/proc/self/exe")
	return err == nil && serr == nil && first == self
}

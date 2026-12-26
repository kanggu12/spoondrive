package cli

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/kanggu12/spoondrive/internal/config"
	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/mount"
	"github.com/kanggu12/spoondrive/internal/service"
	"github.com/kanggu12/spoondrive/internal/signin"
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
		if a.has("json") {
			return
		}
		// Each shows up as soon as it is known, because the server can take a while.
		mark := a.paint(green, "ok   ")
		if !ok {
			mark = a.paint(red, "FAIL ")
		}
		a.say("  %s %-10s %s", mark, name, note)
		if f.Fix != "" {
			a.say("  %s %-10s %s %s", "     ", "", a.paint(dim, "Try:"), f.Fix)
		}
	}
	if !a.has("json") {
		a.say("%s", a.paint(bold, "spoondrive "+version.Version))
	}

	if damaged != nil {
		add("Settings", false, damaged.Error(), "spoondrive login")
	}
	// What the system has to have.
	if _, err := os.Stat("/dev/fuse"); err != nil {
		add("FUSE", false, "this system has no /dev/fuse", "sudo modprobe fuse")
	} else if helper := fusermount(); helper == "" && os.Geteuid() != 0 {
		add("FUSE", false, "fusermount3 is missing", install("fuse3"))
	} else if helper == "" {
		add("FUSE", true, "/dev/fuse, and root needs no more", "")
	} else {
		add("FUSE", true, "/dev/fuse and "+helper, "")
	}
	if err := mount.Usable(c.Folder); err != nil {
		add("Folder", false, err.Error(), "spoondrive folder PATH")
	} else {
		add("Folder", true, a.places.Short(c.Folder), "")
	}
	if service.Systemd() {
		add("Start", true, "systemd keeps the drive up", "")
	} else {
		add("Start", true, "without systemd: spoondrive up after each start of this computer", "")
	}
	// Without a browser the sign-in comes from another computer, and the help says how.
	again := "spoondrive login"
	if b, err := signin.Find(""); err != nil {
		again = "spoondrive help login"
		// Who is signed in already did it that way, and misses nothing.
		add("Browser", len(c.Accounts) > 0, err.Error(), again)
	} else {
		add("Browser", true, b.Name, "")
	}
	free, err := space(a.places.Copies)
	has := a.copied(c)
	// Copies that are there already need no more room.
	if need := c.Copies - has; err == nil && free < need {
		add("Copies", false, fmt.Sprintf("%s are free, and the copies may still take %s", bytes(free), bytes(need)),
			fmt.Sprintf("spoondrive cache size %dG", max(1, (free+has)>>31)))
	} else {
		add("Copies", true, fmt.Sprintf("%s, and %s are free on the disk", of(has, c.Copies), bytes(free)), "")
	}

	// What the drive itself says, and the servers.
	st, err := a.client.Status()
	switch {
	case errors.Is(err, service.ErrDown):
		if len(c.On) > 0 {
			add("Drive", false, "down", "spoondrive up")
		} else {
			add("Drive", true, "down, and nothing is on", "")
		}
	case err != nil:
		add("Drive", false, err.Error(), "spoondrive down --now")
	case st.Older():
		add("Drive", false, "another version still runs ("+st.Version+")", "spoondrive up")
	default:
		add("Drive", true, "up since "+a.day(st.Since), "")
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
			add("Account", false, fmt.Sprintf("%s: %s", bare(one.Host), oneLine(err)), "")
		}
	}

	bad := 0
	for _, f := range all {
		if !f.OK {
			bad++
		}
	}
	if a.has("json") {
		if err := a.json(all); err != nil {
			return err
		}
	} else if bad == 0 {
		a.say("Everything is in place.")
	}
	if bad > 0 {
		return &problem{code: failed, text: plural(bad, "thing is", "things are") + " not in order"}
	}
	return nil
}

// fusermount returns the helper that mounts for people who are not root.
func fusermount() string {
	for _, name := range []string{"fusermount3", "fusermount"} {
		if _, err := exec.LookPath(name); err == nil {
			return name
		}
	}
	return ""
}

// install is the command that installs a package here.
func install(pkg string) string {
	for _, m := range [][2]string{{"apt-get", "apt-get install"}, {"dnf", "dnf install"}, {"zypper", "zypper install"}, {"pacman", "pacman -S"}, {"apk", "apk add"}} {
		if _, err := exec.LookPath(m[0]); err == nil {
			return "sudo " + m[1] + " " + pkg
		}
	}
	return "install the package " + pkg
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
		var s syscall.Statfs_t
		err := syscall.Statfs(folder, &s)
		if err == nil {
			return int64(s.Bavail) * int64(s.Bsize), nil
		}
		at := strings.LastIndexByte(folder, '/')
		if at <= 0 {
			return 0, err
		}
		folder = folder[:at]
	}
}

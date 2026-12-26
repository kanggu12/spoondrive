package cli

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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
		a.say("  %s %-10s %s", mark, name, a.fit(note, 19, 0))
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
		add("Folder", false, oneLine(err), "spoondrive folder "+quoted(filepath.Join(c.Folder, "Online")))
	} else {
		add("Folder", true, a.places.Short(c.Folder), "")
	}
	st, up := a.client.Status()
	if up == nil && st.Foreground {
		add("Start", true, "the drive is up for as long as spoondrive run is", "")
	} else if service.Systemd() {
		add("Start", true, "systemd keeps the drive up", "")
	} else {
		add("Start", true, "no systemd here. Run spoondrive up after each restart", "")
	}
	again := "spoondrive login"
	in := slices.ContainsFunc(c.Accounts, func(one config.Account) bool { return !a.server(one.Host).SignedOut() })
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
			add("Account", false, away(one.Host, err), "curl -I "+one.Host)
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
		a.say("No problems found.")
	}
	if bad > 0 {
		return &problem{code: failed, text: plural(bad, "problem", "problems") + " found"}
	}
	return nil
}

// half is half of a size, as cache size takes it.
func half(n int64) string {
	if n >= 2<<30 {
		return fmt.Sprintf("%dG", n>>31)
	}
	return fmt.Sprintf("%dM", max(1, n>>21))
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

// installBrowser is the command that installs a browser for the sign-in.
func installBrowser() string {
	// Ubuntu has it as a snap alone.
	if data, _ := os.ReadFile("/etc/os-release"); strings.Contains(string(data), "\nID=ubuntu") || strings.HasPrefix(string(data), "ID=ubuntu") {
		return "sudo snap install chromium"
	}
	return install("chromium")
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

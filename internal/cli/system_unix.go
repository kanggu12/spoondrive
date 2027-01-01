//go:build !windows

package cli

import (
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/kanggu12/spoondrive/internal/mount"
	"github.com/kanggu12/spoondrive/internal/signin"
)

// driverNotice is for Windows, where the drive needs a driver that is not a part of the system.
const driverNotice = ""

// usualShell is the one that most people have.
const usualShell = "bash"

// curl is the program that shows whether a server can be reached.
const curl = "curl"

// allowOthers lets people who are not root show their folder to others.
const allowOthers = "echo user_allow_other | sudo tee -a /etc/fuse.conf"

// picks opens a window of Explorer with a file picked in it, on a Linux that is a part of Windows. What goes from here to a program of Windows gets quotes
// that Explorer does not read, and PowerShell passes on a line as it is. The path is in it as a number, so that nothing in a name means anything there.
func picks(at string) *exec.Cmd {
	return signin.PowerShell(`$at = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('` + base64.StdEncoding.EncodeToString([]byte(at)) + `'))
Start-Process -FilePath "$env:windir\explorer.exe" -ArgumentList ('/select,"' + $at + '"')`)
}

// unfolds opens a window of Explorer with what is in a folder. Explorer ends a path at a comma, unless there are quotes that it reads.
func unfolds(at string) *exec.Cmd {
	if !strings.Contains(at, ",") {
		return exec.Command(signin.InWindows(`C:\Windows\explorer.exe`), at)
	}
	return signin.PowerShell(`$at = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('` + base64.StdEncoding.EncodeToString([]byte(at)) + `'))
Start-Process -FilePath "$env:windir\explorer.exe" -ArgumentList ('"' + $at + '"')`)
}

// outlive lets a program go on after this one and its terminal have ended.
func outlive(c *exec.Cmd) { c.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }

// called is how a program is started by its whole path.
func called(path string) string { return quoted(path) }

// seen says whether other programs see a drive that starts from here. A folder is there for all.
func seen() error { return nil }

// here changes the commands where they are other ones on this system.
func here() {}

// driver is the line of the doctor about what the system has to have.
func driver() (string, bool, string, string) {
	const about = "FUSE"
	switch err := mount.Driver(); {
	case errors.Is(err, mount.ErrNoFuse):
		return about, false, oneLine(err), "sudo modprobe fuse"
	case err != nil:
		return about, false, oneLine(err), install("fuse3")
	}
	if helper := mount.Helper(); helper != "" {
		return about, true, "/dev/fuse and " + helper, ""
	}
	return about, true, "/dev/fuse, and root needs no more", ""
}

// ready says what the drive still needs before it can start.
func ready() error {
	// Without /dev/fuse too: a small system has neither before the package is there.
	if mount.Helper() == "" && os.Geteuid() != 0 {
		return wrong(install("fuse3"), "the drive needs the package fuse3")
	}
	return nil
}

// another returns a folder that can be used in the place of one that cannot.
func another(folder string) string {
	if i, err := os.Stat(folder); err == nil && !i.IsDir() {
		// A file has that name.
		return folder + " Online"
	}
	// One inside of it would be a surprise to nobody.
	to := filepath.Join(folder, "Online")
	for n := 2; errors.Is(mount.Usable(to), mount.ErrFiles); n++ {
		to = filepath.Join(folder, fmt.Sprintf("Online %d", n))
	}
	return to
}

// screen says whether this computer can show windows.
func screen() bool { return os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != "" }

// prepare sees to what the drive needs before anybody signs in for nothing.
func (a *app) prepare() error {
	if !a.asks() || a.abroad() || ready() == nil {
		return nil
	}
	how := install("fuse3")
	missing := wrong(how, "the drive needs the package fuse3")
	if _, err := exec.LookPath("sudo"); err != nil || !strings.HasPrefix(how, "sudo ") {
		return missing
	}
	a.say("\n  %s\n\n    %s\n", a.fit("The drive needs one more package:", 2, 0), a.paint(copper, how))
	if !a.agree("  "+a.paint(bold, "Install it now?"), true) {
		return missing
	}
	c := exec.CommandContext(a.ctx, "sh", "-c", how)
	c.Stdin, c.Stdout, c.Stderr = a.stdin, a.out, a.err
	if err := c.Run(); err != nil || ready() != nil {
		return missing
	}
	return nil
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

// keep is for Windows. Here systemd does that.
func (a *app) keep([]string) error {
	return &problem{code: misused, text: "keep is for Windows", try: "spoondrive up"}
}

// iconName is the command that is the icon in the taskbar of Windows.
const iconName = "__icon"

func (a *app) icon(words []string) error { return a.tray(words) }

// aboutIcon has nothing to say here.
func (a *app) aboutIcon() string { return "" }

// shelveIcon has nothing to take away here.
func (a *app) shelveIcon() {}

// tray is for Windows.
func (a *app) tray([]string) error {
	return &problem{code: misused, text: "the icon in the taskbar is for Windows", try: "spoondrive status"}
}

// vacant makes sure that nothing is in the way where the libraries should be.
func (a *app) vacant(folder string) error {
	if err := mount.Usable(folder); errors.Is(err, mount.ErrFiles) {
		return wrong("spoondrive folder "+quoted(another(folder)), "%s has files in it, and the libraries need an empty folder", a.places.Short(folder))
	}
	return nil
}

// typedFolder is the folder that somebody typed.
func (a *app) typedFolder(word string) (string, error) {
	// The shell leaves a ~ in quotes as it is.
	if below, home := strings.CutPrefix(word, "~/"); home {
		word = filepath.Join(a.places.Home, below)
	}
	if a.alone && !filepath.IsAbs(word) {
		// Nobody knows which folder a program means that is asked from somewhere else.
		return "", &problem{code: misused, text: "the path has to begin with / or ~/"}
	}
	return filepath.Abs(word)
}

// leave takes away a folder that was made here and is empty now. With anything in it, this does nothing.
func leave(folder string) { _ = os.Remove(folder) }

// herald is a part of the drive that passes on to programs what somebody else has changed.
func (a *app) herald([]string) error { return mount.Herald(os.Stdin, os.Stdout) }

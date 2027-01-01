package cli

import (
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"

	"github.com/kanggu12/spoondrive/internal/config"
	"github.com/kanggu12/spoondrive/internal/mount"
	"github.com/kanggu12/spoondrive/internal/service"
	"github.com/kanggu12/spoondrive/internal/system"
)

// driverPage is where the driver comes from, for somebody who has the program without the installer.
const driverPage = "winget install WinFsp.WinFsp"

// driverNotice names whoever made the driver, as its license asks for.
const driverNotice = "WinFsp - Windows File System Proxy, Copyright (C) Bill Zissimopoulos\nhttps://github.com/winfsp/winfsp"

// usualShell is the one that most people have.
const usualShell = "powershell"

// curl is the program that shows whether a server can be reached. Without the end it is another command of PowerShell.
const curl = "curl.exe"

// allowOthers has no answer here, and the option is not there either.
const allowOthers = ""

// picks opens a window of Explorer with a file picked in it. Explorer does not read its line as other programs do: the quotes have to be around the path
// alone, because a comma in a name ends the path without them. No name on Windows has a quote in it.
func picks(at string) *exec.Cmd {
	c := exec.Command(`C:\Windows\explorer.exe`)
	c.SysProcAttr = &syscall.SysProcAttr{CmdLine: `explorer.exe /select,"` + at + `"`}
	return c
}

// outlive lets a program go on after this one and its terminal have ended, without a window.
func outlive(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP}
}

// called is how a program is started by its whole path.
func called(path string) string { return "& " + quoted(path) }

// seen says whether other programs see a drive that starts from here.
func seen() error {
	if system.Elevated() {
		return &problem{code: failed, text: "this terminal runs as an administrator, and Explorer would not see a drive that starts here",
			more: []string{"Open an ordinary terminal, and run spoondrive there."}}
	}
	return nil
}

// here changes the commands where they are other ones on this system.
func here() {
	c := named("folder")
	c.args, c.what = "[LETTER]", "show or change the letter of the drive"
	c.more = "The drive is S: unless something else had that letter the first time.\n\n  spoondrive folder T:"
	named("run").flags = slices.DeleteFunc(named("run").flags, func(f flag) bool { return f.name == "others" })
	named("run").more = strings.Replace(named("run").more, "For a container, or a system without systemd.", "For another program that starts the drive and keeps it up.", 1)
}

// herald is what the drive on Linux has.
func (a *app) herald([]string) error { return a.help(nil) }

// driver is the line of the doctor about what the system has to have.
func driver() (string, bool, string, string) {
	const about = "WinFsp"
	if err := mount.Driver(); err != nil {
		return about, false, "WinFsp is missing", driverPage
	}
	return about, true, "the driver that gives the drive its letter", ""
}

// ready says what the drive still needs before it can start.
func ready() error {
	if mount.Driver() != nil {
		return wrong(driverPage, "the drive needs WinFsp")
	}
	return nil
}

// another returns a letter that can be used in the place of one that cannot.
func another(string) string {
	free := mount.Free()
	if len(free) == 0 {
		return "S:"
	}
	// From the end: the first ones go to the sticks and disks that somebody plugs in.
	return free[len(free)-1]
}

// screen says whether this computer can show windows.
func screen() bool { return true }

// prepare sees to what the drive needs before anybody signs in for nothing.
func (a *app) prepare() error {
	if _, err := a.client.Status(); err != nil {
		if err := seen(); err != nil {
			return err
		}
	}
	return ready()
}

// installBrowser is the command that installs a browser for the sign-in.
func installBrowser() string { return "winget install Microsoft.Edge" }

// install is for Linux, where a program for the clipboard can be missing.
func install(pkg string) string { return "install the package " + pkg }

// keep starts the drive, and starts it again when it fails.
func (a *app) keep([]string) error { return taken(service.Keep(a.ctx, a.places)) }

// vacant makes sure that the letter can be used. The first time nobody chose it, and another one does as well. After
// that people have paths with it, and only they can say what should become of those.
func (a *app) vacant(folder string) error {
	err := mount.Usable(folder)
	if !errors.Is(err, mount.ErrLetter) {
		return err
	}
	to := another(folder)
	if _, before := os.Stat(a.places.Log()); before == nil {
		return wrong("spoondrive folder "+to, "another drive has the letter %s", folder[:2])
	}
	_, err = config.Change(a.places, func(c *config.Config) error { c.Folder = to + `\`; return nil })
	return err
}

// typedFolder is the letter that somebody typed.
func (a *app) typedFolder(word string) (string, error) {
	letter, err := mount.Letter(word)
	if err != nil {
		return "", &problem{code: misused, text: "the drive needs a letter, such as " + another("")}
	}
	return letter + `\`, nil
}

// leave does nothing: a letter goes by itself.
func leave(string) {}

package cli

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"

	"github.com/kanggu12/spoondrive/internal/config"
	"github.com/kanggu12/spoondrive/internal/mount"
	"github.com/kanggu12/spoondrive/internal/service"
	"github.com/kanggu12/spoondrive/internal/system"
	"github.com/kanggu12/spoondrive/internal/tray"
	"github.com/kanggu12/spoondrive/internal/version"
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

// unfolds opens a window of Explorer with what is in a folder. Go puts no quotes around a path without a space, and Explorer ends one at a comma then.
func unfolds(at string) *exec.Cmd {
	c := exec.Command(`C:\Windows\explorer.exe`, at)
	if strings.Contains(at, ",") {
		c.SysProcAttr = &syscall.SysProcAttr{CmdLine: `explorer.exe "` + at + `"`}
	}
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
func (a *app) keep([]string) error { return taken(service.Keep(a.ctx, a.places, a.keepIcon)) }

// iconName is the command that is the icon in the taskbar.
const iconName = "__icon"

// wantsIcon says whether the person wants the icon. Nobody has said no when the settings cannot be read.
func (a *app) wantsIcon() bool {
	c, err := config.Load(a.places)
	return err != nil || !c.NoTray
}

// keepIcon has the icon be there as long as the drive is kept up.
func (a *app) keepIcon(ctx context.Context) {
	// One that ends at once every time does so for a reason that stays.
	const look, most = 15 * time.Second, 5
	for tries := 0; tries < most; {
		if a.wantsIcon() && !tray.Here() {
			tries++
			// It can fail once, while an update puts another program there.
			_ = startIcon()
		} else {
			tries = 0
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(look):
		}
	}
}

// startIcon starts the icon as a program of its own: a fault in it then reaches nothing else.
func startIcon() error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	c := exec.Command(self, iconName)
	system.Outlive(c)
	if err := c.Start(); err != nil {
		return err
	}
	return c.Process.Release()
}

// icon is the icon itself.
func (a *app) icon([]string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	err = tray.Run(a.ctx, tray.Options{
		Version: version.Version,
		Status: func() (service.Status, error) {
			st, err := a.client.Status()
			if !a.wantsIcon() || err == nil && st.Older() {
				return st, tray.ErrOver
			}
			return st, err
		},
		Wanted: func() bool { return service.Installed(a.places) && a.wantsIcon() },
		// It goes on when the icon ends: to turn the drive off ends both.
		Do: func(words ...string) error {
			c := exec.Command(self, append([]string{words[0], "--json"}, words[1:]...)...)
			system.Apart(c)
			out, err := c.Output()
			if err == nil {
				return nil
			}
			return whyNot(out, err)
		},
		Open: a.reveal,
	})
	if errors.Is(err, tray.ErrThere) {
		return nil
	}
	return err
}

// aboutIcon says at the end of the first start where the icon is, because Windows 11 hides a new one.
func (a *app) aboutIcon() string {
	if !a.wantsIcon() {
		return ""
	}
	// The first build of Windows 11.
	if windows.RtlGetVersion().BuildNumber >= 22000 {
		return "An icon in the taskbar shows how the drive is doing. It is behind the ^"
	}
	return "An icon in the taskbar shows how the drive is doing"
}

// shelveIcon takes the icon away, with a drive that somebody has taken down. One that could not be taken down keeps it.
func (a *app) shelveIcon() {
	if !service.Installed(a.places) {
		_ = tray.Close(5 * time.Second)
	}
}

// trayed says whether the person wants the icon, for a program.
type trayed struct {
	On bool `json:"on"`
}

// tray shows the icon in the taskbar, or takes it away.
func (a *app) tray(words []string) error {
	if len(words) > 1 || len(words) == 1 && words[0] != "on" && words[0] != "off" {
		return &problem{code: misused, text: "tray takes on or off", try: "spoondrive help tray"}
	}
	if len(words) == 1 {
		off := words[0] == "off"
		if _, err := config.Change(a.places, func(c *config.Config) error { c.NoTray = off; return nil }); err != nil {
			return err
		}
		if off {
			if err := tray.Close(5 * time.Second); err != nil {
				return err
			}
		} else if service.Installed(a.places) && !tray.Here() {
			// It belongs to a drive that Windows starts, and comes with the next start of one that is down.
			if err := startIcon(); err != nil {
				return err
			}
		}
	}
	wants := a.wantsIcon()
	a.answer = trayed{wants}
	if wants {
		a.say("The icon in the taskbar is %s. It is there while the drive is up.", a.paint(green, "on"))
	} else {
		a.say("The icon in the taskbar is off.")
	}
	return nil
}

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

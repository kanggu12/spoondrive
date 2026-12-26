package signin

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// Browser is a browser on this machine that can be used.
type Browser struct {
	Name string
	Path string
	// Windows is set when it runs on the Windows that this Linux is a part of.
	Windows bool
}

// ErrNoBrowser means that there is none that can be used.
var ErrNoBrowser = errors.New("there is no Chrome, Edge, Chromium or Brave on this computer")

// ErrNoScreen means that no window can be shown.
var ErrNoScreen = errors.New("this computer has no screen for a browser window")

// commands are the browsers by the names that their packages give them. Firefox has no pipe of
// this kind, so it is not among them.
var commands = []struct{ name, command string }{
	{"Google Chrome", "google-chrome-stable"},
	{"Google Chrome", "google-chrome"},
	{"Microsoft Edge", "microsoft-edge-stable"},
	{"Microsoft Edge", "microsoft-edge"},
	{"Chromium", "chromium"},
	{"Chromium", "chromium-browser"},
	{"Brave", "brave-browser"},
	{"Brave", "brave"},
}

// OnWSL says whether this Linux is a part of Windows, with programs of Windows at hand.
func OnWSL() bool {
	_, err := os.Stat("/proc/sys/fs/binfmt_misc/WSLInterop")
	if err != nil {
		// Newer versions register it under this name when systemd runs.
		_, err = os.Stat("/proc/sys/fs/binfmt_misc/WSLInterop-late")
	}
	return err == nil
}

// Find returns the browser to use. given is the path of one that somebody wants, or "".
func Find(given string) (Browser, error) {
	if given != "" {
		p, err := exec.LookPath(given)
		if err != nil {
			return Browser{}, err
		}
		b := Browser{Name: strings.TrimSuffix(filepath.Base(p), ".exe"), Path: p, Windows: strings.HasSuffix(p, ".exe")}
		for _, c := range commands {
			if c.command == b.Name {
				b.Name = c.name
			}
		}
		return b, nil
	}
	if OnWSL() {
		// The browsers of Windows know the account that Windows itself is signed in with, and
		// their windows look like all others there. The default one comes first.
		if b, ok := windowsDefault(); ok {
			return b, nil
		}
		for _, b := range []Browser{
			{"Microsoft Edge", "/mnt/c/Program Files (x86)/Microsoft/Edge/Application/msedge.exe", true},
			{"Microsoft Edge", "/mnt/c/Program Files/Microsoft/Edge/Application/msedge.exe", true},
			{"Google Chrome", "/mnt/c/Program Files/Google/Chrome/Application/chrome.exe", true},
			{"Google Chrome", "/mnt/c/Program Files (x86)/Google/Chrome/Application/chrome.exe", true},
		} {
			if _, err := os.Stat(b.Path); err == nil {
				return b, nil
			}
		}
	}
	if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return Browser{}, ErrNoScreen
	}
	var all []Browser
	for _, c := range commands {
		if p, err := exec.LookPath(c.command); err == nil {
			all = append(all, Browser{Name: c.name, Path: p})
		}
	}
	if len(all) == 0 {
		return Browser{}, ErrNoBrowser
	}
	// The one that a person uses every day comes first, if it is one of these.
	if out, err := exec.Command("xdg-settings", "get", "default-web-browser").Output(); err == nil {
		mine := strings.TrimSuffix(strings.TrimSpace(string(out)), ".desktop")
		// A snap puts its own name in front: chromium_chromium.
		mine = mine[strings.LastIndexByte(mine, '_')+1:]
		if i := slices.IndexFunc(all, func(b Browser) bool { return filepath.Base(b.Path) == mine }); i > 0 {
			return all[i], nil
		}
	}
	return all[0], nil
}

// onWindows are the browsers by the names of their programs on Windows.
var onWindows = map[string]string{
	"msedge.exe":  "Microsoft Edge",
	"chrome.exe":  "Google Chrome",
	"brave.exe":   "Brave",
	"vivaldi.exe": "Vivaldi",
}

// windowsDefault returns the browser that Windows opens web pages with, when it can be used here.
func windowsDefault() (Browser, bool) {
	const reg = "/mnt/c/Windows/System32/reg.exe"
	ask := func(args ...string) string {
		c := exec.Command(reg, append([]string{"query"}, args...)...)
		c.Dir = "/mnt/c"
		out, _ := c.Output()
		return string(out)
	}
	kind := value(ask(`HKCU\Software\Microsoft\Windows\Shell\Associations\UrlAssociations\https\UserChoice`, "/v", "ProgId"))
	if kind == "" {
		return Browser{}, false
	}
	path := program(value(ask(`HKCR\`+kind+`\shell\open\command`, "/ve")))
	name := onWindows[strings.ToLower(path[strings.LastIndexByte(path, '\\')+1:])]
	if name == "" {
		return Browser{}, false
	}
	at, err := exec.Command("wslpath", "-u", path).Output()
	if err != nil {
		return Browser{}, false
	}
	b := Browser{Name: name, Path: strings.TrimSpace(string(at)), Windows: true}
	_, err = os.Stat(b.Path)
	return b, err == nil
}

// value takes the value out of what reg.exe says: a line with a name, a type and the value.
func value(said string) string {
	for line := range strings.Lines(said) {
		if _, v, found := strings.Cut(line, "REG_SZ"); found {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// program takes the path of the program out of a command: "C:\...\chrome.exe" --single-argument %1
func program(command string) string {
	if rest, quoted := strings.CutPrefix(command, `"`); quoted {
		path, _, _ := strings.Cut(rest, `"`)
		return path
	}
	path, _, _ := strings.Cut(command, " ")
	return path
}

// Profiles returns the folder for the profile of a browser. want is where it goes by itself.
func Profiles(b Browser, want string) (string, error) {
	if b.Windows {
		return windowsProfiles()
	}
	// The Chromium of Ubuntu is a snap, which may not look into hidden folders. It has this one.
	if to, err := filepath.EvalSymlinks(b.Path); err == nil && (strings.HasPrefix(to, "/snap/") || filepath.Base(to) == "snap") {
		return snapProfiles()
	}
	return want, nil
}

func snapProfiles() (string, error) {
	home, err := os.UserHomeDir()
	return filepath.Join(home, "snap", "chromium", "common", "spoondrive"), err
}

// ForgetAll deletes the profiles of every browser that was used here. want is as for Profiles.
func ForgetAll(want string) error {
	all := []string{want}
	if p, err := snapProfiles(); err == nil {
		all = append(all, p)
	}
	if OnWSL() {
		p, err := windowsProfiles()
		if err != nil {
			return err
		}
		all = append(all, p)
	}
	var errs []error
	for _, p := range all {
		errs = append(errs, Forget(p))
	}
	return errors.Join(errs...)
}

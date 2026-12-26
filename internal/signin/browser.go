package signin

import (
	"errors"
	"fmt"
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
var ErrNoBrowser = errors.New("the sign-in needs Chrome, Edge, Chromium, Brave or Vivaldi, and none of them is installed")

// ErrFirefox means that somebody named one that cannot be used.
var ErrFirefox = errors.New("the sign-in does not work with Firefox. It needs Chrome, Edge, Chromium, Brave or Vivaldi")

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
	{"Brave", "brave-browser-stable"},
	{"Brave", "brave-browser"},
	{"Brave", "brave"},
	{"Vivaldi", "vivaldi-stable"},
	{"Vivaldi", "vivaldi"},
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
		if strings.Contains(strings.ToLower(filepath.Base(given)), "firefox") {
			return Browser{}, ErrFirefox
		}
		p, err := exec.LookPath(given)
		if err != nil {
			return Browser{}, fmt.Errorf("there is no program %s", given)
		}
		b := Browser{Name: strings.TrimSuffix(filepath.Base(p), ".exe"), Path: p, Windows: strings.HasSuffix(p, ".exe")}
		for _, c := range commands {
			if c.command == b.Name {
				b.Name = c.name
			}
		}
		return b, nil
	}
	// Whoever came over the network does not see the screen of Windows.
	if OnWSL() && os.Getenv("SSH_CONNECTION") == "" {
		// The browsers of Windows know the account that Windows itself is signed in with, and
		// their windows look like all others there. The default one comes first.
		var all []Browser
		if b, ok := windowsDefault(); ok {
			all = append(all, b)
		}
		all = append(all, []Browser{
			{"Microsoft Edge", "/mnt/c/Program Files (x86)/Microsoft/Edge/Application/msedge.exe", true},
			{"Microsoft Edge", "/mnt/c/Program Files/Microsoft/Edge/Application/msedge.exe", true},
			{"Google Chrome", "/mnt/c/Program Files/Google/Chrome/Application/chrome.exe", true},
			{"Google Chrome", "/mnt/c/Program Files (x86)/Google/Chrome/Application/chrome.exe", true},
		}...)
		off := false
		for _, b := range all {
			if _, err := os.Stat(b.Path); err != nil {
				continue
			}
			if !barredOnWindows(b) {
				return b, nil
			}
			off = true
		}
		// A browser of this Linux shows its window on Windows too, where there is one.
		if b, err := here(); err == nil || !off {
			return b, err
		}
		return Browser{}, ErrBarred
	}
	return here()
}

// here returns the browser to use on this Linux itself.
func here() (Browser, error) {
	if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return Browser{}, ErrNoScreen
	}
	// The one that a person uses every day comes first, if it is one of these.
	if out, err := exec.Command("xdg-settings", "get", "default-web-browser").Output(); err == nil {
		if b, ok := behind(strings.TrimSpace(string(out)), applications()); ok {
			return b, nil
		}
	}
	for _, c := range commands {
		if p, err := exec.LookPath(c.command); err == nil {
			return Browser{Name: c.name, Path: p}, nil
		}
	}
	return Browser{}, ErrNoBrowser
}

// applications returns the folders that say which programs there are, the person's own first.
func applications() (all []string) {
	mine := os.Getenv("XDG_DATA_HOME")
	if mine == "" {
		mine = filepath.Join(os.Getenv("HOME"), ".local/share")
	}
	shared := os.Getenv("XDG_DATA_DIRS")
	if shared == "" {
		shared = "/usr/local/share:/usr/share"
	}
	for _, dir := range append([]string{mine}, filepath.SplitList(shared)...) {
		all = append(all, filepath.Join(dir, "applications"))
	}
	return append(all, "/var/lib/snapd/desktop/applications")
}

// behind returns the browser that an entry of the desktop starts. One browser has several entries,
// such as microsoft-edge.desktop and com.microsoft.Edge.desktop, so the name says too little.
func behind(entry string, folders []string) (Browser, bool) {
	for _, dir := range folders {
		data, err := os.ReadFile(filepath.Join(dir, filepath.Base(entry)))
		if err != nil {
			continue
		}
		for line := range strings.Lines(string(data)) {
			run, is := strings.CutPrefix(line, "Exec=")
			if !is {
				continue
			}
			for _, word := range strings.Fields(run) {
				word = strings.Trim(word, `"`)
				// A snap has "env NAME=value" in front of the program.
				if word == "env" || strings.Contains(word, "=") {
					continue
				}
				i := slices.IndexFunc(commands, func(c struct{ name, command string }) bool { return c.command == filepath.Base(word) })
				p, err := exec.LookPath(word)
				if i < 0 || err != nil {
					return Browser{}, false
				}
				return Browser{Name: commands[i].name, Path: p}, true
			}
		}
	}
	return Browser{}, false
}

// onWindows are the browsers by the names of their programs on Windows.
var onWindows = map[string]string{
	"msedge.exe":  "Microsoft Edge",
	"chrome.exe":  "Google Chrome",
	"brave.exe":   "Brave",
	"vivaldi.exe": "Vivaldi",
}

// rules are where Windows keeps what a company decided about these browsers.
var rules = map[string]string{
	"Microsoft Edge": `Microsoft\Edge`,
	"Google Chrome":  `Google\Chrome`,
	"Brave":          `BraveSoftware\Brave`,
	"Vivaldi":        `Vivaldi`,
}

// barredOnWindows says whether a company has turned off what the sign-in needs in a browser. From
// here nobody hears what a browser of Windows says about it.
func barredOnWindows(b Browser) bool {
	for _, root := range []string{"HKLM", "HKCU"} {
		if off(registry(root+`\SOFTWARE\Policies\`+rules[b.Name], "/v", "RemoteDebuggingAllowed")) {
			return true
		}
	}
	return false
}

// off reads a switch out of what reg.exe says.
func off(said string) bool {
	_, v, found := strings.Cut(said, "REG_DWORD")
	return found && strings.TrimSpace(v) == "0x0"
}

// registry asks Windows for a setting, and returns what its program for that says.
func registry(args ...string) string {
	c := exec.Command("/mnt/c/Windows/System32/reg.exe", append([]string{"query"}, args...)...)
	c.Dir = "/mnt/c"
	out, _ := c.Output()
	return string(out)
}

// windowsDefault returns the browser that Windows opens web pages with, when it can be used here.
func windowsDefault() (Browser, bool) {
	kind := value(registry(`HKCU\Software\Microsoft\Windows\Shell\Associations\UrlAssociations\https\UserChoice`, "/v", "ProgId"))
	if kind == "" {
		return Browser{}, false
	}
	path := program(value(registry(`HKCR\`+kind+`\shell\open\command`, "/ve")))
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
	var errs []error
	if OnWSL() {
		// Those on this side go also when the ones on Windows cannot be found.
		p, err := windowsProfiles()
		if err != nil {
			errs = append(errs, err)
		} else {
			all = append(all, p)
		}
	}
	for _, p := range all {
		errs = append(errs, Forget(p))
	}
	return errors.Join(errs...)
}

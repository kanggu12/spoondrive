package setup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"

	"github.com/kanggu12/spoondrive/internal/system"
	"github.com/kanggu12/spoondrive/internal/version"
)

const usage = `spoondrive setup %s

Installs spoondrive for the person who opens this file, and goes on with the sign-in.

  --quiet          install it, ask nothing and open nothing
  --folder FOLDER  put it there, and not into %%LOCALAPPDATA%%\Programs\spoondrive
`

var (
	// programs are what the archive has for each kind of processor.
	programs = []string{"spoondrive.exe", "spoondrivew.exe"}
	// papers are the other files, under names of their own: the folder can be one with other programs in it.
	papers = [][2]string{{"LICENSE", "spoondrive-LICENSE.txt"}, {"THIRD_PARTY_NOTICES.md", "spoondrive-THIRD_PARTY_NOTICES.md"},
		{"WinFsp-License.txt", "spoondrive-WinFsp-License.txt"}, {"uninstall.ps1", uninstaller}}
	errStopped = errors.New("stopped, and nothing was installed")
)

const uninstaller = "spoondrive-uninstall.ps1"

// setup is one run of a setup file.
type setup struct {
	*screen
	ctx context.Context
	// asks is whether somebody is there who can answer.
	asks bool
}

// Main installs what this file carries, and returns what the program ends with.
func Main(args []string) int {
	quiet, folder := false, ""
	for i := 0; i < len(args); i++ {
		switch word := args[i]; {
		case word == "--quiet":
			quiet = true
		case word == "--folder" && i+1 < len(args) && args[i+1] != "":
			i++
			folder = args[i]
		case word == "--help" || word == "-h" || word == "/?":
			fmt.Printf(usage, version.Version)
			return 0
		default:
			what := "it does not know " + word
			if word == "--folder" {
				// An empty variable in a script must not mean the usual folder.
				what = word + " needs a folder after it"
			}
			fmt.Fprintf(os.Stderr, "spoondrive setup: %s\n\n"+usage, what, version.Version)
			return 2
		}
	}
	// After a double-click the window closes with this program, and nobody could read what it says.
	alone := system.Alone()
	s := &setup{screen: newScreen(os.Stdout)}
	s.asks = s.live && !quiet && system.IsTerminal(os.Stdin)
	// Ctrl-C ends a question, and later the program that this one starts. It never ends the work in the middle. When somebody closes
	// the window or turns the computer off, a program has a few seconds left if it asks for them, and this is asking.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	s.ctx = ctx
	if s.live {
		s.say("\n  %s  %s\n", s.paint(bold, "spoondrive setup"), s.paint(dim, version.Version))
	}
	code := 0
	exe, err := s.install(folder)
	switch {
	case err != nil:
		s.not(err.Error())
		code = 1
	case !s.asks:
		// The terminal that this was typed in does not learn that Path has changed.
		s.say("\nNext, in a new terminal: spoondrive")
	case ctx.Err() == nil:
		code = s.goOn(exe)
	}
	if alone && s.asks && ctx.Err() == nil {
		s.enter("\nPress Enter to close this window.")
	}
	return code
}

// goOn starts the program in this window. It signs in, or shows what is on.
func (s *setup) goOn(exe string) int {
	c := exec.Command(exe)
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	err := c.Run()
	if left := (*exec.ExitError)(nil); err != nil && !errors.As(err, &left) {
		s.not(err.Error())
		return 1
	}
	return c.ProcessState.ExitCode()
}

// install does all the work, and returns where the program is.
func (s *setup) install(folder string) (exe string, err error) {
	// The drives of an administrator and those of the desktop do not see each other, and Explorer would not show this one.
	if system.Elevated() {
		return "", errors.New("this window runs as an administrator, and nothing was installed. Open the file with a double-click, and not as an administrator")
	}
	if asSystem() {
		return "", errors.New("it installs for one person, and this is the account of Windows itself. Run it as the person who will use the drive")
	}
	if windows.RtlGetVersion().BuildNumber < 17134 {
		return "", errors.New("it needs Windows 10 version 1803 or newer")
	}
	kind, err := processor()
	if err != nil {
		return "", err
	}
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	cargo, err := Open(self)
	if err != nil {
		return "", err
	}
	defer cargo.Close()
	// Two of them would take the files from each other.
	free, err := first()
	if err != nil {
		return "", err
	}
	defer free()
	at, was := installed()
	switch {
	case folder != "":
		if folder, err = filepath.Abs(folder); err != nil {
			return "", err
		}
		if strings.Contains(folder, ";") {
			return "", errors.New("a folder with a semicolon in its name cannot be in the variable Path")
		}
		if at != "" && !strings.EqualFold(folder, at) {
			// The first one would stay, and come first in Path.
			return "", fmt.Errorf("spoondrive is installed in %s, and nothing was changed. Remove it in the settings of Windows first, or leave --folder out", at)
		}
	case at != "":
		// An update goes where the program is.
		folder = at
	default:
		local, err := os.UserCacheDir()
		if err != nil {
			return "", err
		}
		folder = filepath.Join(local, "Programs", "spoondrive")
	}
	exe = filepath.Join(folder, programs[0])
	if at != "" && newer(was, version.Version) && s.asks {
		s.say("  spoondrive %s is installed, which is newer.", was)
		if !s.agree("  Go back to " + version.Version + "?") {
			return exe, nil
		}
	}
	if err := s.driver(cargo, kind); err != nil {
		return "", err
	}
	changed, wasUp, err := s.replace(cargo, kind, folder)
	if err != nil {
		return "", err
	}
	if err := errors.Join(file(cargo, folder), register(folder)); err != nil {
		return "", err
	}
	back := ""
	if wasUp {
		back = ", and the drive is back"
		if !up(exe) {
			back = ", but the drive is not up"
		}
	}
	switch {
	case !changed:
		s.did("spoondrive " + version.Version + " is installed already")
	case at != "" && newer(was, version.Version):
		s.did("Went back from " + was + " to " + version.Version + back)
	case at != "" && was != "" && was != version.Version:
		s.did("Updated from " + was + " to " + version.Version + back)
	default:
		s.did("Installed in " + folder + back)
	}
	return exe, nil
}

// driver installs WinFsp unless it is there. Windows asks for it in a window of its own.
func (s *setup) driver(cargo *Cargo, kind string) error {
	if driven(kind) {
		return nil
	}
	name, err := cargo.Find("*.msi")
	if err != nil {
		return err
	}
	data, err := cargo.Read(name)
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "spoondrive-setup-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	msi := filepath.Join(dir, name)
	if err := os.WriteFile(msi, data, 0o600); err != nil {
		return err
	}
	// What an administrator is about to run stays what it is: nobody can write to it as long as it is open here.
	held, err := hold(msi, data)
	if err != nil {
		return err
	}
	defer held.Close()
	s.say("%s", s.in("WinFsp gives the drive its letter. Windows asks you whether it may be installed."))
	for {
		err := elevate("msiexec.exe", `/i "`+msi+`" /qn /norestart`)
		if err == nil {
			s.did("WinFsp is installed")
			return nil
		}
		if !s.asks {
			return fmt.Errorf("%w, and nothing was installed", err)
		}
		s.not(err.Error())
		if !s.enter("  Press Enter to try again.") {
			return errStopped
		}
	}
}

// replace puts the programs into the folder. A drive that is up ends with the old ones and comes back with the new ones.
// Nothing happens when the same ones are there.
func (s *setup) replace(cargo *Cargo, kind, folder string) (changed, wasUp bool, err error) {
	parts := map[string][]byte{}
	for _, name := range programs {
		// All is read before anything ends, so that a damaged file does no harm.
		if parts[name], err = cargo.Read(kind + "/" + name); err != nil {
			return false, false, err
		}
		has, _ := os.ReadFile(filepath.Join(folder, name))
		changed = changed || !bytes.Equal(has, parts[name])
	}
	if !changed {
		return false, false, nil
	}
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return false, false, err
	}
	sweep(folder)
	// The new ones are there before anything ends, so that only their names are left to change.
	ready, err := lay(folder, parts)
	if err != nil {
		sweep(folder)
		return false, false, err
	}
	exe := filepath.Join(folder, programs[0])
	if wasUp = up(exe); wasUp {
		if err := s.takeDown(exe); err != nil {
			sweep(folder)
			return false, false, err
		}
	}
	s.wait("Installing")
	err = swap(folder, ready)
	if wasUp {
		// Also when something failed, and then with the old ones. It ends with an error while somebody is signed out, and that is
		// none here: the drive is up all the same, and the program says next who has to sign in.
		_, _ = ask(exe, "up")
		if err != nil && !up(exe) {
			err = fmt.Errorf("%w. The drive is not up", err)
		}
	}
	if err != nil {
		return false, wasUp, err
	}
	sweep(folder)
	return true, wasUp, nil
}

// lay writes the new programs beside the old ones, and returns where they are.
func lay(folder string, parts map[string][]byte) (ready map[string]string, err error) {
	ready = map[string]string{}
	for _, name := range programs {
		at := filepath.Join(folder, fmt.Sprintf("%s.%d.new", name, time.Now().UnixNano()))
		if err := os.WriteFile(at, parts[name], 0o755); err != nil {
			return nil, err
		}
		// A power cut must not leave a name with nothing behind it.
		if err := system.Settle(at); err != nil {
			return nil, err
		}
		ready[name] = at
	}
	return ready, nil
}

// file puts the licenses and the script that removes the program beside it.
func file(cargo *Cargo, folder string) error {
	for _, p := range papers {
		data, err := cargo.Read(p[0])
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(folder, p[1]), data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// swap puts files in the place of others. Windows renames the file of a program that runs, but does not replace it. When one
// does not get its name, the old ones go on.
func swap(folder string, ready map[string]string) (err error) {
	var undo []func()
	defer func() {
		if err != nil {
			for _, f := range undo {
				f()
			}
		}
	}()
	for _, name := range programs {
		to := filepath.Join(folder, name)
		old := fmt.Sprintf("%s.%d.old", to, time.Now().UnixNano())
		switch err := os.Rename(to, old); {
		case err == nil:
			undo = append(undo, func() { _ = system.Remove(to); _ = system.Replace(old, to) })
		case errors.Is(err, os.ErrNotExist):
			undo = append(undo, func() { _ = system.Remove(to) })
		default:
			return err
		}
		// What looks for viruses can have the new file open for a moment.
		if err := system.Replace(ready[name], to); err != nil {
			return err
		}
	}
	return nil
}

// sweep deletes what earlier runs left, when it can: programs that still ran, and new ones that did not get their names.
func sweep(folder string) {
	all, _ := os.ReadDir(folder)
	for _, f := range all {
		for _, name := range programs {
			if end := filepath.Ext(f.Name()); strings.HasPrefix(f.Name(), name+".") && (end == ".old" || end == ".new") {
				_ = os.Remove(filepath.Join(folder, f.Name()))
			}
		}
	}
}

// ask runs the program that is installed, without a window, and returns what it says.
func ask(exe string, words ...string) (string, error) {
	c := exec.Command(exe, words...)
	system.Apart(c)
	out, err := c.CombinedOutput()
	return string(out), err
}

// up says whether the drive of this person is up.
func up(exe string) bool {
	if _, err := os.Stat(exe); err != nil {
		return false
	}
	out, _ := ask(exe, "status", "--json")
	var st struct {
		Running bool `json:"running"`
	}
	return json.Unmarshal([]byte(out), &st) == nil && st.Running
}

// takeDown stops the drive. While a program has a file open there it stays up, and somebody can close that program and go on.
func (s *setup) takeDown(exe string) error {
	for {
		out, err := ask(exe, "down", "--json")
		if err == nil {
			return nil
		}
		var why struct {
			Error string   `json:"error"`
			More  []string `json:"more"`
		}
		if json.Unmarshal([]byte(out), &why) != nil || why.Error == "" {
			why.Error = strings.TrimSpace(out + "\n" + err.Error())
		}
		if !s.asks {
			return fmt.Errorf("the drive is in use, and nothing was changed\n%s", strings.Join(append([]string{why.Error}, why.More...), "\n  "))
		}
		s.not(why.Error)
		for _, one := range why.More {
			s.say("    %s", one)
		}
		what := "  Press Enter to try again."
		if len(why.More) > 0 {
			what = "  Close what is open there, and press Enter to go on."
		}
		if !s.enter(what) {
			return errStopped
		}
	}
}

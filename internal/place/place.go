// Package place says where spoondrive keeps what, as the desktop standard has it (XDG).
package place

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// Places are the folders and files of one person.
type Places struct {
	Home string
	// Config is the settings file.
	Config string
	// State holds what has to survive but is nobody's setting: the sign-in, the log.
	State string
	// Copies holds the parts of files that were read. It can be deleted at any time.
	Copies string
	// Socket is where the service listens.
	Socket string
	// Units is where systemd looks for the services of one person.
	Units string
	// Inside and Outside are the folder in a container, and what it is called on the host. Both are ""
	// when that is not known.
	Inside, Outside string
}

// Find returns the places of the person who runs this.
func Find() (Places, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Places{}, err
	}
	// or takes a folder from the environment. The standard says that a relative one is no answer.
	or := func(name, fallback string) string {
		if v := os.Getenv(name); filepath.IsAbs(v) {
			return v
		}
		return filepath.Join(home, fallback)
	}
	state := filepath.Join(or("XDG_STATE_HOME", ".local/state"), "spoondrive")
	p := Places{
		Home:   home,
		Config: filepath.Join(or("XDG_CONFIG_HOME", ".config"), "spoondrive", "config.json"),
		State:  state,
		Copies: filepath.Join(or("XDG_CACHE_HOME", ".cache"), "spoondrive", "copies"),
		Socket: filepath.Join(state, "socket"),
		Units:  filepath.Join(or("XDG_CONFIG_HOME", ".config"), "systemd", "user"),
	}
	if in, out := os.Getenv("SPOONDRIVE_FOLDER"), os.Getenv("SPOONDRIVE_ON_HOST"); filepath.IsAbs(in) && filepath.IsAbs(out) {
		p.Inside, p.Outside = filepath.Clean(in), filepath.Clean(out)
	}
	if run := Runtime(); run != "" {
		p.Socket = filepath.Join(run, "spoondrive", "socket")
	}
	return p, nil
}

// Runtime returns the folder for sockets of this person, or "" when the system made none. su and
// sudo drop the variable that names it, and the folder is there all the same.
func Runtime() string {
	for _, run := range []string{os.Getenv("XDG_RUNTIME_DIR"), fmt.Sprintf("/run/user/%d", os.Getuid())} {
		// The standard wants it to be this person's and closed to all others. In a shared one, such
		// as /tmp, somebody else could put a socket where the service has its own.
		if i, err := os.Stat(run); err == nil && filepath.IsAbs(run) && i.IsDir() && i.Mode().Perm()&0o077 == 0 && i.Sys().(*syscall.Stat_t).Uid == uint32(os.Getuid()) {
			return run
		}
	}
	return ""
}

// Sessions is the file with the sign-ins.
func (p Places) Sessions() string { return filepath.Join(p.State, "sessions.json") }

// Libraries is the file with the libraries that were found last.
func (p Places) Libraries() string { return filepath.Join(p.State, "libraries.json") }

// Log is the file that says what happened.
func (p Places) Log() string { return filepath.Join(p.State, "log") }

// Lock is held by the one service that runs.
func (p Places) Lock() string { return filepath.Join(p.State, "lock") }

// Browser is the browser profile of the sign-in window.
func (p Places) Browser() string { return filepath.Join(p.State, "browser") }

// Renewal is what the service remembers about its own sign-ins, so that a restart does not begin them anew.
func (p Places) Renewal() string { return filepath.Join(p.State, "renewal.json") }

// Window is locked by whoever has the browser of the sign-in open, because its profile serves one at a time.
func (p Places) Window() string { return filepath.Join(p.State, "window.lock") }

// Seen is a path as the host has it, when this runs in a container.
func (p Places) Seen(path string) string {
	if rest, below := strings.CutPrefix(path+"/", p.Inside+"/"); below && p.Inside != "" {
		return filepath.Join(p.Outside, rest)
	}
	return path
}

// Short writes a path the way people do, with ~ for the home folder. In a container it is the path on
// the host, where people look for it.
func (p Places) Short(path string) string {
	path = p.Seen(path)
	if path == p.Home {
		return "~"
	}
	if rest, below := strings.CutPrefix(path, p.Home+"/"); below {
		return "~/" + rest
	}
	return path
}

// unfinished starts the name of a file that is being written.
const unfinished = ".new-"

// Sweep deletes what is left in a folder of files that were never finished, because the program
// was killed meanwhile.
func Sweep(dir string) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	errs := []error{err}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), unfinished) && e.Type().IsRegular() {
			errs = append(errs, os.Remove(filepath.Join(dir, e.Name())))
		}
	}
	return errors.Join(errs...)
}

// Locked runs f while nobody else holds the lock of this name, in this process or another one.
func Locked(path string, f func() error) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	lock, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	// Closing the file gives the lock back.
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	return f()
}

// Write replaces a file in one step, so that a reader finds the old one or the new one. Only its
// owner can read it.
func Write(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	// CreateTemp makes the file for its owner alone, from its first byte on.
	f, err := os.CreateTemp(dir, unfinished+"*")
	if err != nil {
		return err
	}
	// After the rename nothing is left under this name, and the error says only that.
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err != nil {
		f.Close()
		return err
	}
	// Without this a power cut can leave the new name with nothing in it.
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

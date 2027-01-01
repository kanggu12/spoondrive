// Package place says where spoondrive keeps what: as the desktop standard has it on Linux (XDG), and in the folder of
// the person for programs on Windows.
package place

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/kanggu12/spoondrive/internal/system"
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
	p := usual(home)
	if in, out := os.Getenv("SPOONDRIVE_FOLDER"), os.Getenv("SPOONDRIVE_ON_HOST"); filepath.IsAbs(in) && filepath.IsAbs(out) {
		p.Inside, p.Outside = filepath.Clean(in), filepath.Clean(out)
	}
	return p, nil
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
func (p Places) Browser() string { return filepath.Join(p.State, browser) }

// Renewal is what the service remembers about its own sign-ins, so that a restart does not begin them anew.
func (p Places) Renewal() string { return filepath.Join(p.State, "renewal.json") }

// Requests is how many requests may still go out at once.
func (p Places) Requests() string { return filepath.Join(p.State, "requests.json") }

// Deleted has when something was deleted on SharePoint lately.
func (p Places) Deleted() string { return filepath.Join(p.State, "deleted.json") }

// Conflicts has the files of which there are two versions.
func (p Places) Conflicts() string { return filepath.Join(p.State, "conflicts.json") }

// Outbox is the folder with what was changed in a library and is not on the server yet.
func (p Places) Outbox(library string) string {
	sum := sha256.Sum256([]byte(library))
	return filepath.Join(p.Outboxes(), hex.EncodeToString(sum[:8]))
}

// Outboxes is the folder that these are in.
func (p Places) Outboxes() string { return filepath.Join(p.State, "outbox") }

// Kept is the folder with what is on this computer as a whole of a library. It is beside the other copies, and not under their limit.
func (p Places) Kept(library string) string {
	sum := sha256.Sum256([]byte(library))
	return filepath.Join(p.AllKept(), hex.EncodeToString(sum[:8]))
}

// AllKept is the folder that these are in.
func (p Places) AllKept() string { return filepath.Join(filepath.Dir(p.Copies), "kept") }

// Unsent is where files go that cannot be sent any more, because somebody closed their folder or signed out. People look for
// them, and so it is no hidden place.
func (p Places) Unsent() string {
	if filepath.Dir(p.Home) == p.Home {
		// A container, where the only place that stays is this one.
		return filepath.Join(p.State, "unsent")
	}
	return filepath.Join(p.Home, "spoondrive-unsent")
}

// Window is locked by whoever has the browser of the sign-in open, because its profile serves one at a time.
func (p Places) Window() string { return filepath.Join(p.State, "window.lock") }

// Left is where a sign-in window listens that stays open after the sign-in.
func (p Places) Left() string { return filepath.Join(p.State, "window.socket") }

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
	if err := system.Lock(lock); err != nil {
		return err
	}
	return f()
}

// Write replaces a file in one step, so that a reader finds the old one or the new one. Only its
// owner can read it.
func Write(path string, data []byte) error {
	p, err := Prepare(path, data)
	if err != nil {
		return err
	}
	return p.Commit()
}

// Pending is what a file is to have in it, on the disk already and not in its place yet.
type Pending struct{ from, to string }

// Prepare does the slow part of Write. What it returns ends with Commit or with Drop.
func Prepare(path string, data []byte) (*Pending, error) { return prepare(path, data, true) }

// Jot is Write for what a power cut may take away or leave empty. It does not wait for the disk.
func Jot(path string, data []byte) error {
	p, err := prepare(path, data, false)
	if err != nil {
		return err
	}
	return p.Commit()
}

func prepare(path string, data []byte, sure bool) (*Pending, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	// CreateTemp makes the file for its owner alone, from its first byte on.
	f, err := os.CreateTemp(dir, unfinished+"*")
	if err != nil {
		return nil, err
	}
	p := &Pending{f.Name(), path}
	_, err = f.Write(data)
	if err == nil && sure {
		// Without this a power cut can leave the new name with nothing in it.
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		p.Drop()
		return nil, err
	}
	return p, nil
}

// Commit puts it in its place.
func (p *Pending) Commit() error {
	err := system.Replace(p.from, p.to)
	if err != nil {
		p.Drop()
	}
	return err
}

// Drop deletes it. The file in its place stays as it was.
func (p *Pending) Drop() { _ = os.Remove(p.from) }

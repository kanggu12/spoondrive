// Package mount shows libraries as folders of the system. What a program writes goes to the drive of the library, which says
// where that may be.
package mount

import (
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kanggu12/spoondrive/internal/drive"
)

// ErrBusy means that a program still uses the folder.
var ErrBusy = errors.New("the folder is in use")

// ErrTaken means that a drive that works is on the folder, and that it is not ours.
var ErrTaken = errors.New("another drive of spoondrive is on this folder")

// ErrFiles means that a folder has something in it that the drive would hide.
var ErrFiles = errors.New("the folder has files in it")

func atEnd(err error) bool { return errors.Is(err, io.EOF) }

// Library is a library in the folder.
type Library struct {
	// Name is Site/Library.
	Name  string
	Drive *drive.Drive
}

// Who says who gets at the folder, beside the person who runs the drive.
type Who struct {
	// Others lets everybody on this computer read it.
	Others bool
	// Owner is the person who may save in it and whom the files belong to, or nil for the one who runs the drive. A container
	// runs it as root, for somebody who is not.
	Owner *Owner
}

// Owner is a person and a group by their numbers.
type Owner struct{ UID, GID uint32 }

// Trouble is told about everything that failed.
type Trouble func(library, file string, err error)

// tree is what the folder has in it: sites, and in each its libraries.
type tree struct {
	// windows is whether programs of Windows read here too, on WSL.
	//lint:ignore U1000 the drive on Windows itself has no use for it
	windows bool
	// who gets at the folder. Its owner is known.
	//lint:ignore U1000 on Windows a drive letter is of one person
	who     Who
	trouble Trouble
	started time.Time
	// ending is set while the folder is taken off, and then nobody goes on waiting.
	ending atomic.Bool

	// own is what only the drive of this system has.
	//lint:ignore U1000 on Windows that is nothing
	own

	// mu guards sites.
	mu    sync.Mutex
	sites map[string]map[string]Library
}

// set replaces the libraries. Files that are open stay readable until they are closed, because
// each of them holds its library.
func (t *tree) set(all []Library) {
	sites := map[string]map[string]Library{}
	for _, l := range all {
		site, name, _ := strings.Cut(l.Name, "/")
		if sites[site] == nil {
			sites[site] = map[string]Library{}
		}
		sites[site][name] = l
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.sites = sites
}

// names returns what is in the folder, or in one site of it, in order.
func (t *tree) names(site string) (all []string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if site == "" {
		for name := range t.sites {
			all = append(all, name)
		}
	}
	for name := range t.sites[site] {
		all = append(all, name)
	}
	slices.Sort(all)
	return all
}

// contents returns the names of all libraries by those of their sites.
func (t *tree) contents() map[string][]string {
	all := map[string][]string{}
	for _, site := range t.names("") {
		all[site] = t.names(site)
	}
	return all
}

// room says how much fits into the folder, and whether anything does.
func (t *tree) room() (free int64, may bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, all := range t.sites {
		for _, l := range all {
			if free, may = l.Drive.Room(); may {
				// All of them are on the same disk here first.
				return free, true
			}
		}
	}
	return 0, false
}

// library returns a library of a site.
func (t *tree) library(site, name string) (Library, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	l, found := t.sites[site][name]
	return l, found
}

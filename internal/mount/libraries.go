// Package mount shows libraries as folders of the system. It can only read.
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

// Trouble is told about every read that failed.
type Trouble func(library, file string, err error)

// tree is what the folder has in it: sites, and in each its libraries.
type tree struct {
	// windows is whether programs of Windows read here too, on WSL.
	//lint:ignore U1000 the drive on Windows itself has no use for it
	windows bool
	trouble Trouble
	started time.Time
	// ending is set while the folder is taken off, and then nobody goes on waiting.
	ending atomic.Bool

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

// library returns a library of a site.
func (t *tree) library(site, name string) (Library, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	l, found := t.sites[site][name]
	return l, found
}

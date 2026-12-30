// Package mount shows libraries as folders of the system. What a program writes goes to the drive of the library, which says
// where that may be.
package mount

import (
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/system"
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
	who Who
	// trouble hears of an error in spoondrive itself too, with no library then.
	trouble Trouble
	started time.Time
	// ending is set while the folder is taken off, and then nobody goes on waiting.
	ending atomic.Bool

	// own is what only the drive of this system has.
	//lint:ignore U1000 on Windows that is nothing
	own

	// mu guards these.
	mu    sync.Mutex
	sites map[string]map[string]Library
	// shut is when somebody last heard of a folder that a program was not let into to change something there.
	shut map[string]time.Time
}

// often is how long nobody hears of the same folder again after that. Some programs try every few seconds.
const often = time.Hour

// browsers are programs with which people look through folders, and some that go through all files by themselves. The kernel keeps 15 letters of a
// name.
var browsers = []string{
	"explorer", "searchprotocolhost", "searchindexer", "msmpeng", "totalcmd", "totalcmd64", "doublecmd", "dopus", "xyplorer", "freecommander", "multicommander",
	"nautilus", "dolphin", "thunar", "nemo", "caja", "pcmanfm", "pcmanfm-qt", "konqueror", "krusader", "spacefm", "io.elementary.f", "cosmic-files",
	"mc", "ranger", "nnn", "lf", "yazi", "vifm", "tracker-miner-f", "tracker-extract", "localsearch-3", "localsearch-ext", "baloo_file", "baloo_file_extr",
}

func browses(name string) bool { return slices.Contains(browsers, strings.ToLower(name)) }

// refused tells that a program wanted to change something in a folder that is not open for changes. All that the program says is
// that it has no permission, and people look for the fault on SharePoint then.
func (t *tree) refused(l Library, p, program string) {
	folder, name := path.Split(p)
	folder = strings.TrimSuffix(folder, "/")
	if l.Drive.May(p) || drive.ForPrograms(name) {
		// A person who may not change anything here at all has the folder of somebody else.
		return
	}
	if !t.now(l.Name + "/" + folder) {
		return
	}
	if program == "" {
		program = "a program"
	}
	t.trouble(l.Name, folder, fmt.Errorf("%w, and %s wanted to change %s. To open it: spoondrive write on %s", drive.ErrClosed, program, name, system.Quoted(path.Join(l.Name, folder))))
}

// now says whether it is time to tell of a folder, and notes that somebody does.
func (t *tree) now(folder string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if last, known := t.shut[folder]; known && time.Since(last) < often {
		return false
	}
	if t.shut == nil || len(t.shut) >= 1000 {
		// A program that goes through all folders does not make this grow without end.
		t.shut = map[string]time.Time{}
	}
	t.shut[folder] = time.Now()
	return true
}

// failed notes why a program did not get what it wanted. Where nothing can be deleted, a program can try that with a thousand files,
// and one line says it.
func (t *tree) failed(library, p string, err error) {
	if errors.Is(err, drive.ErrBraked) {
		// The drive has said that, and then deleting is off for this folder.
		t.now(library + "/" + parent(p) + " deleting")
		return
	}
	if drive.Off(err) {
		if p = parent(p); !t.now(library + "/" + p + " deleting") {
			return
		}
		err = fmt.Errorf("%w. To turn that on: spoondrive write on --delete %s", err, system.Quoted(path.Join(library, p)))
	}
	t.trouble(library, p, err)
}

// parent is the folder that a path is in.
func parent(p string) string {
	folder, _ := path.Split(p)
	return strings.TrimSuffix(folder, "/")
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
	var all []*drive.Drive
	t.mu.Lock()
	for _, some := range t.sites {
		for _, l := range some {
			all = append(all, l.Drive)
		}
	}
	t.mu.Unlock()
	// This asks the disk, which can take long, and every program waits for that lock.
	for _, d := range all {
		if free, may = d.Room(); may {
			// All of them are on the same disk here first.
			return free, true
		}
	}
	return 0, false
}

// of returns the library that a drive is about.
func (t *tree) of(d *drive.Drive) (Library, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, some := range t.sites {
		for _, l := range some {
			if l.Drive == d {
				return l, true
			}
		}
	}
	return Library{}, false
}

// library returns a library of a site.
func (t *tree) library(site, name string) (Library, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	l, found := t.sites[site][name]
	return l, found
}

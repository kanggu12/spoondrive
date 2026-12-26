// Package drive turns a remote library into folders and files that can be read at any place. It
// knows neither SharePoint nor the system it is mounted on, so that each can be replaced.
package drive

import (
	"context"
	"errors"
	"path"
	"slices"
	"strings"
	"sync"
	"time"
)

// What can go wrong in a way that a program on the drive should be told apart.
var (
	ErrNotFound = errors.New("not found")
	ErrDenied   = errors.New("this account has no access")
	// ErrSignedOut and ErrOffline pass: what is on the drive is still there.
	ErrSignedOut = errors.New("signed out")
	ErrOffline   = errors.New("no answer from the server")
	ErrChanged   = errors.New("the file changed on the server while it was read")
	ErrNotFile   = errors.New("not a file")
)

// Entry is a file or a folder as its listing describes it.
type Entry struct {
	Name     string
	Folder   bool
	Size     int64
	Modified time.Time
	// ETag names the version. The server gives a file a new one with every change.
	ETag string
}

// Version is what the server said about a file when it sent a part of it.
type Version struct {
	ETag string
	// Size is of the whole file, or -1 when the server did not say.
	Size int64
}

// Remote is where the files are. Paths have no slash at either end, and "" is the root.
type Remote interface {
	List(ctx context.Context, folder string) ([]Entry, error)
	Read(ctx context.Context, file string, off, n int64) ([]byte, Version, error)
}

const (
	// fresh is how long a listing is used again. It is also how late a change made by someone
	// else can show up.
	fresh = 30 * time.Second
	// recent is how old a listing may be to be shown at once while a new one is on its way.
	recent = 10 * time.Minute
	// enough is how long a look at an older listing waits for the new one. After that the old one
	// has to do, so that a folder that was seen before opens also without a network.
	enough = 2 * time.Second
	// manyFolders is how many listings are kept before the old ones are thrown out.
	manyFolders = 2000
)

// Drive is a library with the listings and the parts of files that were read last.
type Drive struct {
	remote Remote
	blocks *blocks
	// Activity is what is being read.
	*Activity

	// mu guards folders and coming.
	mu      sync.Mutex
	folders map[string]*folder
	// coming are the requests for listings that are under way.
	coming map[string]*folder
}

// folder is one listing, or the request for it that is under way.
type folder struct {
	// done is closed when the fields below are set.
	done    chan struct{}
	entries []Entry
	byName  map[string]Entry
	err     error
	at      time.Time
}

// New makes a drive that keeps up to memory bytes of what was read. The copies keep the rest on
// the disk; nil keeps none. id tells this library from the others in the same copies.
func New(r Remote, memory int64, copies *Copies, id string) *Drive {
	a := newActivity()
	return &Drive{remote: r, blocks: newBlocks(r, memory, copies, id, a), Activity: a, folders: map[string]*folder{}, coming: map[string]*folder{}}
}

// Rest gives back the memory of parts that nobody reads any more. It is called now and then.
func (d *Drive) Rest() { d.blocks.rest() }

// Close ends the copies of this library. Files that are open can still be read.
func (d *Drive) Close() { d.blocks.closed.Store(true) }

// List returns what is in a folder.
func (d *Drive) List(ctx context.Context, p string) ([]Entry, error) {
	f, err := d.folder(ctx, p)
	if err != nil {
		return nil, err
	}
	return f.entries, nil
}

// Lookup returns one entry. It comes out of the listing of its folder, so that a program that
// asks about every file of a folder, as ls -l does, costs one request and not one for each.
func (d *Drive) Lookup(ctx context.Context, p string) (Entry, error) {
	if p == "" {
		return Entry{Folder: true}, nil
	}
	f, err := d.folder(ctx, parent(p))
	if err != nil {
		return Entry{}, err
	}
	e, found := f.byName[path.Base(p)]
	if !found {
		return Entry{}, ErrNotFound
	}
	return e, nil
}

// folder returns a listing, from memory while it is fresh. An older one is shown too, and asked
// for again behind the scenes. Callers that want the same one at the same time share a request.
func (d *Drive) folder(ctx context.Context, p string) (*folder, error) {
	d.mu.Lock()
	have := d.folders[p]
	var age time.Duration
	if have != nil {
		if age = time.Since(have.at); age < fresh {
			d.mu.Unlock()
			return have, nil
		}
	}
	next := d.coming[p]
	if next == nil {
		next = &folder{done: make(chan struct{})}
		d.coming[p] = next
		go d.fetch(p, next)
	}
	d.mu.Unlock()

	// With nothing to show, the only way is to wait.
	var tooLong <-chan time.Time
	if have != nil {
		if age < recent {
			return have, nil
		}
		t := time.NewTimer(enough)
		defer t.Stop()
		tooLong = t.C
	}
	select {
	case <-next.done:
		// Signed out or offline: what was there is still there. Any other failure is about the
		// folder itself and has to be told.
		if have != nil && (errors.Is(next.err, ErrSignedOut) || errors.Is(next.err, ErrOffline)) {
			return have, nil
		}
		return next, next.err
	case <-tooLong:
		return have, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// fetch fills a listing. It does not end with the caller that started it, because others may
// have joined.
func (d *Drive) fetch(p string, f *folder) {
	entries, err := d.remote.List(context.Background(), p)
	f.byName = make(map[string]Entry, len(entries))
	for _, e := range entries {
		// A name is one step down and nothing else, whatever the server sends.
		if e.Name == "" || e.Name == "." || e.Name == ".." || strings.ContainsAny(e.Name, "/\x00") {
			continue
		}
		// The same name twice would be one file for the system. The first one stays.
		if _, twice := f.byName[e.Name]; twice {
			continue
		}
		f.byName[e.Name] = e
		f.entries = append(f.entries, e)
	}
	f.err = err
	d.mu.Lock()
	f.at = time.Now()
	delete(d.coming, p)
	switch {
	case err == nil:
		d.makeRoom()
		d.folders[p] = f
	case errors.Is(err, ErrNotFound) || errors.Is(err, ErrDenied):
		// The folder is gone, and what was known about it with it.
		delete(d.folders, p)
	}
	d.mu.Unlock()
	close(f.done)
}

// makeRoom throws out the older half of the listings when there are many. mu is held.
func (d *Drive) makeRoom() {
	if len(d.folders) < manyFolders {
		return
	}
	ages := make([]time.Time, 0, len(d.folders))
	for _, f := range d.folders {
		ages = append(ages, f.at)
	}
	slices.SortFunc(ages, time.Time.Compare)
	middle := ages[len(ages)/2]
	for p, f := range d.folders {
		if !f.at.After(middle) {
			delete(d.folders, p)
		}
	}
}

// forget drops the listing that a path is in, so that the next look at it asks the server.
func (d *Drive) forget(p string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.folders, parent(p))
}

// parent returns the folder that a path is in, with "" for the root.
func parent(p string) string {
	if at := strings.LastIndexByte(p, '/'); at >= 0 {
		return p[:at]
	}
	return ""
}

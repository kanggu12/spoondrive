package drive

import (
	"cmp"
	"hash/fnv"
	"path"
	"slices"
	"strconv"
	"sync"
	"time"
)

const (
	// inRow is how many files, or folders, a program has to go through before the next ones are
	// fetched for it.
	inRow = 3
	// apart is how long it may take from one to the next.
	apart = 3 * time.Second
	// wide is how many are under way for it at the same time.
	wide = 4
	// waiting is how many may be here that it did not ask for yet.
	waiting = 16
)

// walk follows a program that goes through many small files or many folders, as cp -r, grep -r and
// find do. It asks for them one after the other, and each takes a third of a second before its
// first byte. So the next ones are fetched while it is busy with this one.
//
// Programs go through a folder in one of three orders. Which one it is shows after a few steps, and
// then the next ones are known and none is fetched that nobody wants.
type walk struct {
	mu sync.Mutex
	// at is the time of the last step.
	at time.Time
	// files and folders count the steps, and fits says which orders are possible after them.
	files, folders int
	fits           [orders]bool
	// last is the name that was used last in each folder, and top is whether the library itself was
	// listed, which is in no folder.
	last map[string]string
	top  bool
	// kinds are the endings of the files. A program that looks at pictures wants no tables.
	kinds map[string]bool
	// blocks and listings were fetched and not asked for yet, by path.
	blocks   map[string]*block
	listings map[string]*folder
}

// The orders: as the listing has it, by name, and by number, as cp does it.
const (
	asListed = iota
	byName
	byNumber
	orders
)

// row is a folder in one of the orders.
type row struct {
	entries []Entry
	at      map[string]int
}

// Number makes the inode number of something from what it is. A program that asks twice then sees
// the same file, also after the service was started again.
func Number(parts ...string) uint64 {
	h := fnv.New64a()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	// The upper half is for the numbers that the FUSE library gives out itself, and 0 and 1 are taken.
	return h.Sum64()&^(1<<63) | 2
}

// Number returns the inode number of an entry. A file that changed on the server gets another one,
// as if it had been replaced.
func (d *Drive) Number(p string, e Entry) uint64 {
	if e.Folder {
		return Number("folder", d.blocks.id, p)
	}
	return Number("file", d.blocks.id, p, e.ETag, strconv.FormatInt(e.Size, 10), strconv.FormatInt(e.Modified.UnixNano(), 10))
}

// begin forgets the program that was followed. mu is held.
func (w *walk) begin() {
	w.files, w.folders, w.top, w.fits = 0, 0, false, [orders]bool{true, true, true}
	w.last, w.kinds = map[string]string{}, map[string]bool{}
	w.blocks, w.listings = map[string]*block{}, map[string]*folder{}
}

// row returns a folder in one of the orders. The lock of the walk is held.
func (d *Drive) row(p string, f *folder, order int) *row {
	if f.rows[order] == nil {
		r := &row{entries: slices.Clone(f.entries), at: make(map[string]int, len(f.entries))}
		switch order {
		case byName:
			slices.SortFunc(r.entries, func(a, b Entry) int { return cmp.Compare(a.Name, b.Name) })
		case byNumber:
			numbers := make(map[string]uint64, len(r.entries))
			for _, e := range r.entries {
				numbers[e.Name] = d.Number(path.Join(p, e.Name), e)
			}
			slices.SortFunc(r.entries, func(a, b Entry) int { return cmp.Compare(numbers[a.Name], numbers[b.Name]) })
		}
		for i, e := range r.entries {
			r.at[e.Name] = i
		}
		f.rows[order] = r
	}
	return f.rows[order]
}

// known returns a listing that is here, or nil.
func (d *Drive) known(p string) *folder {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.folders[p]
}

// step notes that a program began to read a file or listed a folder, and fetches what comes next.
func (d *Drive) step(p string, isFolder bool) {
	w := &d.walk
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.last == nil || time.Since(w.at) > apart || len(w.last) > manyFolders {
		w.begin()
	}
	w.at = time.Now()
	delete(w.blocks, p)
	delete(w.listings, p)
	if p == "" {
		if w.top {
			return
		}
		w.top = true
	} else {
		in, name := parent(p), path.Base(p)
		f := d.known(in)
		if f == nil || w.last[in] == name {
			return
		}
		if before, found := w.last[in]; found {
			for o := range orders {
				r := d.row(in, f, o)
				w.fits[o] = w.fits[o] && r.at[name] > r.at[before]
			}
			if w.fits == [orders]bool{} {
				// Somebody looks around, or two programs do at the same time.
				w.begin()
			}
		}
		w.last[in] = name
	}
	if isFolder {
		w.folders++
	} else {
		w.files++
		w.kinds[path.Ext(p)] = true
	}
	order := slices.Index(w.fits[:], true)
	if w.folders >= inRow {
		d.fetchFolders(p, isFolder, order)
	}
	if w.files >= inRow {
		d.fetchFiles(p, isFolder, order)
	}
}

// after calls f for what a program meets next: what is in the folder that it just listed, then the
// rest of each folder above, and all that is known to be in those. It ends when f says so. The lock
// of the walk is held.
func (d *Drive) after(p string, isFolder bool, order int, f func(p string, e Entry) bool) {
	// A folder can have very many files that do not count here, and this runs for each of them.
	left := 500
	// A listing is looked up once and handed on: a new one can come at any time, with less in it.
	var into func(p string, have *folder, from int) bool
	into = func(p string, have *folder, from int) bool {
		if have == nil {
			return true
		}
		for _, e := range d.row(p, have, order).entries[from:] {
			q := path.Join(p, e.Name)
			if left--; left < 0 || !f(q, e) || e.Folder && !into(q, d.known(q), 0) {
				return false
			}
		}
		return true
	}
	if isFolder && !into(p, d.known(p), 0) {
		return
	}
	for ; p != ""; p = parent(p) {
		have := d.known(parent(p))
		if have == nil {
			return
		}
		if at, found := d.row(parent(p), have, order).at[path.Base(p)]; !found || !into(parent(p), have, at+1) {
			return
		}
	}
}

// fetchFolders fetches the next listings. The lock of the walk is held.
func (d *Drive) fetchFolders(p string, isFolder bool, order int) {
	w := &d.walk
	busy := 0
	for _, f := range w.listings {
		if !ended(f.done) {
			busy++
		}
	}
	d.after(p, isFolder, order, func(q string, e Entry) bool {
		if busy >= wide || len(w.listings) >= waiting {
			return false
		}
		if e.Folder && w.listings[q] == nil {
			if f := d.fetchAhead(q); f != nil {
				w.listings[q] = f
				busy++
			}
		}
		return true
	})
}

// fetchAhead starts the request for a listing that is not here and not on its way.
func (d *Drive) fetchAhead(p string) *folder {
	d.mu.Lock()
	defer d.mu.Unlock()
	if have := d.folders[p]; d.coming[p] != nil || have != nil && have.age() < fresh {
		return nil
	}
	return d.start(p)
}

// fetchFiles fetches the next small files. A large one is read in order, and that has its own way
// of being ahead. The lock of the walk is held.
func (d *Drive) fetchFiles(p string, isFolder bool, order int) {
	w := &d.walk
	busy := 0
	for _, b := range w.blocks {
		if !ended(b.done) {
			busy++
		}
	}
	d.after(p, isFolder, order, func(q string, e Entry) bool {
		if busy >= wide || len(w.blocks) >= waiting {
			return false
		}
		if !e.Folder && e.Size > 0 && e.Size <= blockSize && w.kinds[path.Ext(q)] && w.blocks[q] == nil {
			// Half of the room stays for programs that read a large file meanwhile or next.
			b := d.blocks.expect(d.blocks.key(q, e, 0), d.blocks.room/2)
			if b == nil {
				return false
			}
			w.blocks[q] = b
			busy++
		}
		return true
	})
}

// ended says whether a request is done.
func ended(done chan struct{}) bool {
	select {
	case <-done:
		return true
	default:
		return false
	}
}

package drive

import (
	"encoding/json"
	"maps"
	"path"
	"slices"
)

const (
	// manyUnread is how many files are remembered at most that somebody else has saved and nobody here has seen, beside the listings.
	manyUnread = 10_000
	// manyGone is how many files that are gone a folder remembers while nobody looks at it.
	manyGone = 1000
)

// unread is a file that somebody else has saved, and that no program here has seen since: what it was before that, or nothing for a new
// one, and the version of which a person has heard. This is what stays of the news of a folder when its listing leaves the memory.
type unread struct{ Was, Told Entry }

// leaves adds the news of a listing that nobody has seen to others, by the paths of the files.
func (f *folder) leaves(p string, all map[string]unread) {
	// In the same order each time, because there can be more than are kept.
	for _, name := range slices.Sorted(maps.Keys(f.news)) {
		// What is gone can be told from what comes later in its place only by the listing.
		n := f.news[name]
		if _, there := f.byName[name]; there && n.at.IsZero() && len(all) < manyUnread {
			all[path.Join(p, name)] = unread{n.was, n.told}
		}
	}
}

// left adds those of all listings. mu is held.
func (d *Drive) left(all map[string]unread) {
	for _, some := range []map[string]*folder{d.forgotten, d.folders} {
		// Most have none, and this is done often.
		var with []string
		for p, f := range some {
			if len(f.news) > 0 {
				with = append(with, p)
			}
		}
		slices.Sort(with)
		for _, p := range with {
			some[p].leaves(p, all)
		}
	}
}

// recalls gives a listing the news back that one before it had when it left the memory. mu is held.
func (d *Drive) recalls(p string, f *folder) {
	for at, u := range d.unread {
		if parent(at) != p {
			continue
		}
		// From here on the listing has it.
		delete(d.unread, at)
		name := path.Base(at)
		// Of several versions that nobody here has seen, the one before the first counts.
		if e, there := f.byName[name]; there && !e.Folder {
			f.note(name, news{was: u.Was, told: u.Told})
		}
	}
}

// drops lets go of them for something that is not there any more, with all that was in it. mu is held.
func (d *Drive) drops(p string) {
	maps.DeleteFunc(d.unread, func(at string, _ unread) bool { return below(p, at) })
}

// Keep puts on the disk what the next start has to know of this one. It is called at the end. Until then Rest does that.
func (d *Drive) Keep() {
	d.out.Load().unsure()
	d.keep(true)
}

// keep does that. A listing that has changed here, as after a save, goes to the disk once nothing more has happened to it since the last
// time, or now. Without it, nobody could tell after a restart what somebody else has saved meanwhile.
func (d *Drive) keep(now bool) {
	if d.blocks.copies == nil || d.blocks.closed.Load() {
		return
	}
	if now {
		d.keepReaders(0)
	} else {
		d.keepReaders(between)
	}
	if !d.keepUnread() {
		// The listings on the disk are older, and with them all that is new since then looks new.
		return
	}
	d.keeping.Lock()
	defer d.keeping.Unlock()
	before, quiet := d.unkept, map[string]*folder{}
	d.unkept = map[string]*folder{}
	d.mu.Lock()
	for p, f := range d.folders {
		if !f.kept.IsZero() {
			continue
		}
		if now || before[p] == f {
			quiet[p] = f
		} else {
			d.unkept[p] = f
		}
	}
	d.mu.Unlock()
	for p, f := range quiet {
		if !d.copy(p, f) {
			// The disk may be full or slow, and each of the others could take as long. They have their turn later.
			return
		}
	}
}

// keepUnread puts what nobody has seen yet on the disk, if that is something else than what is there. After the next start a program
// could delete or replace these files otherwise, as if somebody had seen them. It says whether the disk has it.
func (d *Drive) keepUnread() bool {
	if d.blocks.copies == nil || d.blocks.closed.Load() {
		return false
	}
	d.keeping.Lock()
	defer d.keeping.Unlock()
	d.mu.Lock()
	all := maps.Clone(d.unread)
	d.left(all)
	d.mu.Unlock()
	name := unreadName(d.blocks.id)
	if maps.Equal(all, d.noted) && (len(all) == 0 || d.blocks.copies.Has(name)) {
		return true
	}
	data, err := json.Marshal(all)
	if err != nil || !d.blocks.copies.Replace(name, "", data, func() bool { return !d.blocks.closed.Load() }) {
		return false
	}
	d.noted = all
	return true
}

// unreadBefore returns what the last start has left there.
func unreadBefore(copies *Copies, id string) map[string]unread {
	all := map[string]unread{}
	if data, _, found := copies.Get(unreadName(id)); found && json.Unmarshal(data, &all) != nil || all == nil {
		return map[string]unread{}
	}
	return all
}

// unreadName is the name of that among the copies.
func unreadName(id string) string { return id + "\x00unread" }

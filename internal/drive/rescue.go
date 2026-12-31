package drive

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kanggu12/spoondrive/internal/system"
)

// Unsent returns what is in the folder of an outbox while no drive is there that has it open. What is not in one of the folders that are
// open for changes cannot go to the server.
func Unsent(dir string, open []string) (all []Change, err error) {
	records, _, _, err := recorded(dir)
	if err != nil {
		return nil, err
	}
	for _, r := range records {
		if !r.next && (!r.scratch() || theirs(r.Path, r.Origin)) {
			c := Change{Path: r.Path, Folder: r.Folder, Size: r.Size, State: Waiting, Since: r.Touched.UTC().Truncate(time.Second)}
			if !Inside(open, r.Path) {
				c.State, c.Why = Refused, ErrClosed.Error()
			}
			all = append(all, c)
		}
	}
	return sorted(all), nil
}

// scratch says whether a record is about something that never goes to the server.
func (r record) scratch() bool { return !r.Folder && scratch(path.Base(r.Path)) }

// theirs says whether there is something of a person in a file that has a name for a program: with origin, it was saved under
// that path before.
func theirs(p, origin string) bool { return origin != "" || doubtful(path.Base(p)) }

// Rescue takes what is not on the server out of the folder of an outbox, apart from what may still go there, and puts it into the
// folder to. It is for the time while no drive has the outbox open. It returns where the files are now.
//
// If a record is damaged, all contents that no other record is about go there too. One of them is the file, and nobody knows its name
// any more.
func Rescue(dir string, open []string, to string) (saved []string, err error) {
	records, contents, bad, err := recorded(dir)
	if err != nil {
		return nil, err
	}
	var errs []error
	stays, known := map[string]bool{}, map[string]bool{}
	// Two versions of a file can share a record, which goes with the second of them. If the first stays here, so does the other, since
	// nothing else says what it is.
	failed := map[string]bool{}
	for _, key := range slices.SortedFunc(maps.Keys(records), func(a, b string) int {
		if records[a].next != records[b].next {
			if records[a].next {
				return -1
			}
			return 1
		}
		return strings.Compare(a, b)
	}) {
		r := records[key]
		known[r.Data] = true
		if Inside(open, r.Path) || failed[r.Path] {
			stays[r.Data] = true
			continue
		}
		if !r.Folder && (!r.scratch() || theirs(r.Path, r.Origin)) {
			p := r.Path
			if i, err := os.Stat(filepath.Join(dir, r.Data)); !r.Ready || err == nil && i.Size() != r.Size {
				p = beside(p, "recovered", r.Touched)
			}
			at, err := keep(filepath.Join(dir, r.Data), to, p, r.Modified)
			if errors.Is(err, errGone) {
				// The program ended while it deleted this.
				err = nil
			}
			if err != nil {
				stays[r.Data], failed[r.Path] = true, r.next
				errs = append(errs, err)
				continue
			}
			if at != "" {
				saved = append(saved, at)
			}
		}
		// The record goes first. Contents without one are nobody's.
		if err := system.Remove(filepath.Join(dir, key)); err != nil && !errors.Is(err, os.ErrNotExist) {
			stays[r.Data] = true
			errs = append(errs, err)
		}
	}
	for _, name := range contents {
		if number, is := strings.CutSuffix(name, ".data"); is && len(bad) > 0 && !known[name] {
			from, modified := filepath.Join(dir, name), time.Now()
			if i, err := os.Stat(from); err == nil {
				modified = i.ModTime()
			}
			at, err := keep(from, to, "recovered "+number, modified)
			if err != nil {
				stays[name] = true
				errs = append(errs, err)
			} else if at != "" {
				saved = append(saved, at)
			}
		}
		if !stays[name] {
			_ = system.Remove(filepath.Join(dir, name))
		}
	}
	if len(errs) > 0 {
		// The next start has to try once more what did not work.
		return saved, errors.Join(errs...)
	}
	if len(open) == 0 {
		// Nobody needs the numbers of folders that are not open any more, and without them nothing is left here.
		_ = system.Remove(filepath.Join(dir, grounds))
	}
	for _, key := range bad {
		errs = append(errs, system.Replace(filepath.Join(dir, key), filepath.Join(dir, key+damaged)))
	}
	return saved, errors.Join(errs...)
}

// Rescue does the same for a library that is in use, after Allow has closed some of its folders.
func (d *Drive) Rescue(to string) (saved []string, err error) {
	o := d.out.Load()
	if o == nil {
		return nil, nil
	}
	o.closed()
	o.mu.Lock()
	var out []*draft
	// written are files that have the name of a backup, and that somebody has written to after they got it.
	written := map[*draft]bool{}
	for p, a := range o.aways {
		if a.verdict != nil && !Inside(o.open, p) && !a.d.rested() {
			// A program has written to it since another one deleted it, and nobody knew yet whether it stays. It does now. These are first,
			// since whoever waits for that hears of all that happens to the others.
			out = append(out, a.d)
		}
	}
	for _, all := range o.in {
		for _, d := range all {
			if !Inside(o.open, d.path) {
				out = append(out, d)
				_, a := o.backupOf(d)
				written[d] = a != nil && !d.asThere()
			}
		}
	}
	o.mu.Unlock()
	var errs []error
	for _, d := range out {
		at, err := d.rescue(to, written[d])
		if err != nil {
			errs = append(errs, err)
			continue
		}
		o.mu.Lock()
		if o.may(d.path) == nil {
			// Somebody opened the folder again meanwhile, and it goes out after all.
			o.mu.Unlock()
			for _, one := range at {
				_ = system.Remove(one)
			}
			continue
		}
		ours, users := o.at(d.path) == d, d.users
		if a := o.aways[d.path]; a != nil && a.d == d && !d.here {
			o.unhide(d.path, a, nil)
			o.bury(d)
		}
		// Whoever still has it open hears that nothing can be written there any more.
		d.closed = true
		if ours && !d.folder && d.to != nil && len(at) > 0 {
			// It never got to the server. Whoever has read it goes on from the version that it began with, and not from any newer one.
			o.began(d, d.path, d.to.now(), d.to.contents())
		} else if ours {
			// The server has all of it, and whoever has read it goes on from that.
			d.known()
		}
		if ours {
			if p, a := o.backupOf(d); a != nil {
				// The server has it under its own name still.
				o.unhide(p, a, nil)
			}
			o.drop(d)
		}
		o.mu.Unlock()
		saved = append(saved, at...)
		if ours {
			// If this program ended now, the next one would put a second copy there.
			d.clear(users == 0)
		}
	}
	return saved, errors.Join(errs...)
}

// rescue keeps a copy of a draft, if there is anything in it that is only here. written says that there is, although it goes nowhere.
// There can be two, if a program was writing over a version that nobody else has.
func (d *draft) rescue(to string, written bool) (at []string, err error) {
	d.out.mu.Lock()
	p, stays := d.path, d.to == nil && !written && !theirs(d.path, d.origin)
	d.out.mu.Unlock()
	// Nobody writes to it any more, since its folder is closed.
	d.io.RLock()
	defer d.io.RUnlock()
	d.mu.Lock()
	settled, ready, modified, touched := d.settled, d.ready, d.modified, d.touched
	d.mu.Unlock()
	if d.folder || stays || settled || d.id == "" {
		return nil, nil
	}
	keeps := func(id, p string, modified time.Time) error {
		one, err := keep(d.out.file(id), to, p, modified)
		if one != "" {
			at = append(at, one)
		}
		return err
	}
	if old := d.spare; old != nil && ready {
		// The program is not done with the new one, or it was a moment ago.
		if err := keeps(old.id, beside(p, "recovered", old.touched), old.modified); err != nil {
			return nil, err
		}
	}
	if !ready {
		if old := d.spare; old != nil {
			if err := keeps(old.id, p, old.modified); err != nil {
				return nil, err
			}
		}
		// Half a file under the right name would pass for all of it.
		p = beside(p, "recovered", touched)
	}
	if err := keeps(d.id, p, modified); err != nil {
		// All of it is tried once more.
		for _, one := range at {
			_ = system.Remove(one)
		}
		return nil, err
	}
	return at, nil
}

// errGone means that there is nothing to copy. It has to be told from a folder that cannot be made, for which Windows has the same
// error.
var errGone = errors.New("its contents are not there")

// keep copies a file to a path below a folder, under a name that is free there. An empty file is nothing to keep.
func keep(from, to, p string, modified time.Time) (at string, err error) {
	in, err := os.Open(from)
	if errors.Is(err, os.ErrNotExist) {
		return "", errGone
	}
	if err != nil {
		return "", err
	}
	defer in.Close()
	if i, err := in.Stat(); err != nil || i.Size() == 0 {
		return "", err
	}
	at = filepath.Join(to, filepath.FromSlash(path.Clean("/"+p)))
	if err := os.MkdirAll(filepath.Dir(at), 0o700); err != nil {
		return "", err
	}
	end := filepath.Ext(at)
	start := strings.TrimSuffix(at, end)
	var out *os.File
	for n := 2; ; n++ {
		if out, err = os.OpenFile(at, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600); !errors.Is(err, os.ErrExist) {
			break
		}
		at = fmt.Sprintf("%s (%d)%s", start, n, end)
	}
	if err != nil {
		return "", err
	}
	_, err = io.Copy(out, in)
	if err = errors.Join(err, out.Sync(), out.Close()); err != nil {
		// Half a file under the right name would pass for all of it.
		_ = system.Remove(at)
		return "", err
	}
	_ = os.Chtimes(at, modified, modified)
	return at, nil
}

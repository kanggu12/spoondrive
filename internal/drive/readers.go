package drive

import (
	"bytes"
	"encoding/json"
	"maps"
	"path"
	"slices"
	"time"
)

// An editor goes on while the drive starts again, as after an update, and saves what it has on the screen after that. So the disk has which program
// has read which version of which file. Without it, the drive could not tell what such a program leaves out of a file that somebody else has saved
// meanwhile, nor which file it means by an old name.

// readers is what the disk has of that.
type readers struct {
	// Read are the versions that programs go by, and Waits are the files that wait here to go out.
	Read  []hasRead    `json:",omitempty"`
	Waits []hasWaiting `json:",omitempty"`
	// Folders are the numbers of the folders that these files are in, under the names that programs know.
	Folders map[string]string `json:",omitempty"`
}

// hasRead is a version of a file and who goes by it.
type hasRead struct {
	Path string
	Is   Entry
	// Of is the sum of what is in it, when it came from here.
	Of string `json:",omitempty"`
	At time.Time
	// Left is when the last program closed it. There is none while one has it open.
	Left time.Time `json:",omitzero"`
	By   map[int]program
	// Beside is where something from here went because of it, with the tag and the sum of that and the programs that made it.
	Beside, CopyTag, CopyOf string         `json:",omitempty"`
	Made                    map[int]string `json:",omitempty"`
}

// hasWaiting is a file that waits here, and who knows what is in it.
type hasWaiting struct {
	Path string
	By   map[int]program
}

// program is one of those that do. Its number alone does not say that it is the same one: another can have that later.
type program struct {
	Began string
	// When is when it has read or saved that last.
	When time.Time `json:",omitzero"`
	// Wrote is whether it has written something of what waits.
	Wrote bool `json:",omitempty"`
}

const (
	// between is how long somebody waits at least before all of that is looked through once more.
	between = 10 * time.Second
	// shortly is the same after something has gone out from here. It is less when that takes no time, since many files can go out one after the other:
	// then no more than one part in 20 of the time goes into this.
	shortly = time.Second
)

// whoGoes finds out which programs the disk should know.
type whoGoes struct {
	o *outbox
	// read is how many versions each has read, and began when it began, or "" for one that does not count.
	read  map[int]int
	began map[int]string
}

// is returns when a program began. It is "" for one that has ended, and for one that nobody asks about later: a file manager saves nothing that it
// has read, and a search through many files has none of them on a screen. mu is held.
func (w *whoGoes) is(number int) string {
	began, known := w.began[number]
	if !known {
		if number > 0 && w.read[number] <= aSearch && !w.o.browses(number) {
			began = w.o.drive.began(number)
		}
		w.began[number] = began
	}
	return began
}

// readersNow puts together what the disk should have. mu is held.
func (o *outbox) readersNow() (all readers) {
	who := &whoGoes{o, map[int]int{}, map[int]string{}}
	// last has the version of each file that a program goes by now, wherever the file is.
	type by struct {
		guid   string
		number int
	}
	last := map[by]*view{}
	for _, some := range o.views {
		for _, v := range some {
			for number := range v.by {
				who.read[number]++
				if at := (by{guid(v.ETag), number}); v.read && !v.past && at.guid != "" && (last[at] == nil || v.at.After(last[at].at)) {
					last[at] = v
				}
			}
		}
	}
	for _, p := range slices.Sorted(maps.Keys(o.views)) {
		for _, v := range o.views[p] {
			if !v.read {
				continue
			}
			all.Read = append(all.Read, o.byOldNames(who, p, v)...)
			// Under an old name of the file is what a program had when that got another one. It can have saved it since then, and has that on the screen.
			some := map[*view]map[int]program{}
			for number := range v.by {
				began := who.is(number)
				if began == "" || o.shut[p][number] {
					continue
				}
				is := v
				if newer := last[by{guid(v.ETag), number}]; v.past && newer != nil {
					is = newer
				}
				if some[is] == nil {
					some[is] = map[int]program{}
				}
				some[is][number] = program{Began: began, When: is.when[number].Round(0)}
			}
			for _, is := range slices.SortedFunc(maps.Keys(some), func(a, b *view) int { return a.at.Compare(b.at) }) {
				all.Read = append(all.Read, o.hasRead(who, p, is, some[is]))
			}
		}
	}
	if len(all.Read) > mostViews {
		// The last ones are those that somebody may still have on a screen.
		slices.SortStableFunc(all.Read, func(a, b hasRead) int { return b.At.Compare(a.At) })
		all.Read = all.Read[:mostViews]
	}
	for _, in := range slices.Sorted(maps.Keys(o.in)) {
		for _, name := range slices.Sorted(maps.Keys(o.in[in])) {
			d, by := o.in[in][name], map[int]program{}
			for number, wrote := range d.programs {
				if began := who.is(number); began != "" {
					by[number] = program{Began: began, When: d.when[number].Round(0), Wrote: wrote}
				}
			}
			if len(by) > 0 && !d.folder {
				all.Waits = append(all.Waits, hasWaiting{path.Join(in, name), by})
			}
		}
	}
	all.Folders = o.foldersOf(all.Read)
	return all
}

// byOldNames returns what the disk gets of a version for programs that know its folder only by an older name. A file that was made here and has gone
// out since the folder has another name has nothing under the old one that they could go by later. mu is held.
func (o *outbox) byOldNames(who *whoGoes, p string, v *view) (all []hasRead) {
	if v.past || guid(v.ETag) == "" && v.ETag != outdated {
		return nil
	}
	for _, w := range o.ways {
		if !w.folder || w.to == "" || !below(w.to, p) {
			continue
		}
		was, by := w.from+p[len(w.to):], map[int]program{}
		for number := range v.by {
			if !w.programs[number] || o.leadsTo(number, was) != p || o.shut[p][number] {
				continue
			}
			if slices.ContainsFunc(o.views[was], func(one *view) bool { _, is := one.by[number]; return is && one.past }) {
				// That one says it already.
				continue
			}
			if began := who.is(number); began != "" {
				by[number] = program{Began: began, When: v.when[number].Round(0)}
			}
		}
		if len(by) > 0 {
			all = append(all, o.hasRead(who, was, v, by))
		}
	}
	return all
}

// hasRead is what the disk gets of one version. mu is held.
func (o *outbox) hasRead(who *whoGoes, p string, v *view, by map[int]program) hasRead {
	one := hasRead{Path: p, Is: v.Entry, Of: v.of, At: v.at.Round(0), By: by}
	if v.users == 0 {
		one.Left = v.left.Round(0)
	}
	if v.beside == "" || v.copy == nil || v.copy.mixed {
		return one
	}
	one.Beside, one.CopyTag, one.CopyOf, one.Made = v.beside, v.copy.now(), v.copy.contents(), map[int]string{}
	for _, number := range v.copy.made {
		if began := who.is(number); began != "" {
			one.Made[number] = began
		}
	}
	return one
}

// foldersOf returns the numbers of the folders above some files. mu is held.
func (o *outbox) foldersOf(files []hasRead) map[string]string {
	numbers, asked := map[string]string{}, map[string]bool{}
	for _, w := range o.ways {
		if w.folder && w.to != "" && w.id != "" {
			// Nobody can list it under this name any more.
			numbers[w.from] = w.id
		}
	}
	for _, one := range files {
		for up := parent(one.Path); up != "" && !asked[up] && len(asked) < mostFolders; up = parent(up) {
			if asked[up] = true; numbers[up] == "" {
				numbers[up] = o.drive.numberBefore(up)
			}
		}
	}
	maps.DeleteFunc(numbers, func(p, id string) bool { return id == "" || !asked[p] })
	return numbers
}

// mostFolders is how many of them are kept.
const mostFolders = 500

// keepReaders puts it on the disk, if that is something else than what is there and the last time was so long ago. A crash can take the last seconds of
// what was only read along: then a copy may go beside a file that nobody else has saved, and nothing is lost.
func (d *Drive) keepReaders(wait time.Duration) {
	o := d.out.Load()
	if o == nil || d.blocks.copies == nil || d.blocks.closed.Load() {
		return
	}
	d.keeping.Lock()
	defer d.keeping.Unlock()
	if wait == shortly {
		if wait = min(shortly, 20*d.readersTook); time.Since(d.readersAt) < wait {
			// It is among the first things that Rest does.
			d.readersDue = true
			return
		}
	} else if time.Since(d.readersAt) < wait && !d.readersDue {
		return
	}
	began := time.Now()
	defer func() { d.readersAt, d.readersTook, d.readersDue = time.Now(), time.Since(began), false }()
	o.mu.Lock()
	all := o.readersNow()
	o.mu.Unlock()
	var data []byte
	if len(all.Read)+len(all.Waits) > 0 {
		data, _ = json.Marshal(all)
	}
	name := readersName(d.blocks.id)
	if bytes.Equal(data, d.readersNoted) && (len(data) == 0 || d.blocks.copies.Has(name)) {
		return
	}
	if len(data) == 0 {
		d.blocks.copies.Drop(name)
	} else if !d.blocks.copies.Replace(name, "", data, func() bool { return !d.blocks.closed.Load() }) {
		return
	}
	d.readersNoted = data
}

// readersName is the name of that among the copies.
func readersName(id string) string { return id + "\x00readers" }

// ClearCopies deletes all copies while no drive runs, and returns how many bytes they had. What programs have read in these libraries is no copy of a file
// and stays: they can still have that on the screen, and would write over what somebody else saves meanwhile.
func ClearCopies(c *Copies, libraries []string) int64 {
	stays := map[string][]byte{}
	for _, id := range libraries {
		if data, _, found := c.Get(readersName(id)); found {
			stays[readersName(id)] = data
		}
	}
	had := c.Clear()
	for name, data := range stays {
		c.Replace(name, "", data, func() bool { return true })
	}
	has, _ := c.Size()
	return max(0, had-has)
}

// readersBefore takes up what the last start has left there of programs that are still the same.
func (o *outbox) readersBefore() {
	data, _, found := o.drive.blocks.copies.Get(readersName(o.drive.blocks.id))
	var all readers
	if !found || json.Unmarshal(data, &all) != nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.drive.readersNoted = data
	now := map[int]string{}
	same := func(number int, began string) bool {
		if _, asked := now[number]; !asked {
			now[number] = o.drive.began(number)
		}
		return began != "" && now[number] == began
	}
	for _, one := range all.Read {
		v := &view{Entry: one.Is, of: one.Of, at: one.At, left: one.Left, by: map[int]int{}, read: true}
		if v.left.IsZero() {
			v.left = time.Now()
		}
		for number, who := range one.By {
			if !same(number, who.Began) {
				continue
			}
			v.by[number] = 0
			if !who.When.IsZero() {
				if v.when == nil {
					v.when = map[int]time.Time{}
				}
				v.when[number] = who.When
			}
		}
		if len(v.by) == 0 {
			continue
		}
		if one.Beside != "" {
			o.besideBefore(v, one, same)
		}
		// One that went elsewhere from there is found again by its number when a program asks for it by the old name.
		if i := slices.IndexFunc(o.views[one.Path], func(other *view) bool { return other.is(v.Entry) }); i >= 0 {
			// It was there twice: once for those that know only the old name.
			other := o.views[one.Path][i]
			maps.Copy(other.by, v.by)
			if other.at.Before(v.at) {
				other.at = v.at
			}
			continue
		}
		o.views[one.Path] = append(o.views[one.Path], v)
	}
	if len(o.views) > 0 {
		o.drive.wasAt(all.Folders)
	}
	for _, one := range all.Waits {
		d := o.at(one.Path)
		if d == nil || d.folder {
			// It has gone out after that, or away.
			continue
		}
		for number, who := range one.By {
			if !same(number, who.Began) {
				continue
			}
			if d.programs == nil {
				d.programs, d.when = map[int]bool{}, map[int]time.Time{}
			}
			d.programs[number], d.when[number] = who.Wrote, who.When
		}
	}
}

// besideBefore has a version know the copy again that something from here got because of it. What the same programs save next is the next version of
// that. mu is held.
func (o *outbox) besideBefore(v *view, one hasRead, same func(int, string) bool) {
	var made []int
	for number, began := range one.Made {
		if same(number, began) {
			made = append(made, number)
		}
	}
	if len(made) == 0 {
		return
	}
	slices.Sort(made)
	switch d := o.at(one.Beside); {
	case d != nil && d.to != nil:
		// It still waits here.
		v.copy = d.to
	case one.CopyTag != "":
		v.copy = &target{tag: one.CopyTag, of: one.CopyOf, was: Entry{Name: path.Base(one.Beside), ETag: one.CopyTag}}
	default:
		return
	}
	v.beside = one.Beside
	v.copy.made, v.copy.copied = made, true
}

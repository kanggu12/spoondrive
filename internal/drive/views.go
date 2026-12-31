package drive

import (
	"cmp"
	"context"
	"io"
	"maps"
	"math"
	"slices"
	"time"
)

// view is a version of a file on the server that programs here go by: they have read it, or it came from here. What they save later
// takes the place of that one. If it went by what the server has at that moment, it would write over what somebody else saved while
// the file was being edited here, and nobody would hear of it.
//
// A version that comes from here follows the one that it began with, and all who went by that go by the new one, as on any disk.
// Only a version of somebody else is another view beside it.
type view struct {
	Entry
	// of is the sum of what is in it, when it came from here.
	of string
	// at is when somebody opened it last, and left when nobody had it open any more. users are the open files.
	at, left time.Time
	users    int
	// by are the programs that go by this version, by the numbers of their processes, and how many files each of them has open at
	// it. A file manager that looks at a newer one changes nothing for the editor that has this one on the screen.
	by map[int]int
	// when is when they did that last, for those that did while something waited here to go out. Nobody asks for the others.
	when map[int]time.Time
	// unknown is whether a program without a number has read it, which can still be there.
	unknown bool
	// read is whether somebody has read something of it, as far as anybody knows, or it came from here. One that was only opened may
	// have been read out of what the system keeps, or not at all.
	read bool
	// beside is the name of the copy that something saved here got because of it, and copy where that goes. What the same program
	// saves after that is the next version of the copy.
	beside string
	copy   *target
	// nowhere is whether the server has been asked where it is, since it is not where it was, and had nothing to say.
	nowhere bool
	// past is whether the file went elsewhere from here, and this is what programs that know only its old name have there. It counts for
	// nobody else, and only when another file is there.
	past bool
	// tried are the sums of what went out from there without an answer, for one that was new, and unheard the moments of that.
	tried   []string
	unheard []time.Time
	// same is the one that this turned out to be, under another tag. Files that are open at this one count there.
	same *view
}

const (
	// knownFor is how long a version is known after the last program closed it.
	knownFor = 12 * time.Hour
	// oursFor is how long it is known that a file came from here. A report that something writes anew each month is in that time.
	oursFor = 40 * 24 * time.Hour
	// mostPrograms and mostViews are how many are remembered before those are forgotten that have ended. Each run of a command is a
	// program of its own.
	mostPrograms = 100
	mostViews    = 10_000
	// atMost is how many versions are remembered in any case. That takes some 30 MB. A program that has read more than aSearch files
	// has none of them on a screen.
	atMost  = 50_000
	aSearch = 1000
)

// outdated is in the place of a tag when the version that is meant had none, and is not there any more.
const outdated = "outdated"

// byWhom is where a context has the program that asks for something.
type byWhom struct{}

// By says which program asks for something, by the number of its process. It is 0 when nobody knows.
func By(ctx context.Context, program int) context.Context {
	return context.WithValue(ctx, byWhom{}, program)
}

// Whose is By for a number that takes some time to find out. That is done only when somebody wants to know it.
func Whose(ctx context.Context, program func() int) context.Context {
	return context.WithValue(ctx, byWhom{}, program)
}

func asks(ctx context.Context) int {
	switch program := ctx.Value(byWhom{}).(type) {
	case int:
		return program
	case func() int:
		return program()
	}
	return 0
}

// By says which program has the file open, before it does anything with that.
func (f *File) By(program int) *File {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.who = program
	if f.asked != "" {
		f.drive.joins(program, f.asked)
	}
	return f
}

// Reading says that the program has opened the file for reading only, before anybody else knows of it. Without this it may write to it.
func (f *File) Reading() *File {
	f.mu.Lock()
	defer f.mu.Unlock()
	if d := f.draft; d != nil && !f.reads {
		// What was saved here knows of it since it was opened, as of one that can write to it.
		d.out.mu.Lock()
		d.hands--
		d.out.mu.Unlock()
	}
	f.reads = true
	return f
}

// by notes a program that has read a draft, or written something in it. The lock of the outbox is held.
func (d *draft) by(program int, wrote bool) {
	if wrote {
		d.wrote = time.Now()
	}
	if program == 0 {
		return
	}
	if d.programs == nil {
		d.programs, d.when = map[int]bool{}, map[int]time.Time{}
	}
	d.when[program] = time.Now()
	if has, known := d.programs[program]; known && (has || !wrote) {
		return
	}
	d.programs[program] = wrote
	if len(d.programs) > mostPrograms {
		maps.DeleteFunc(d.programs, func(one int, _ bool) bool { return one != program && !d.out.runs(one) })
		maps.DeleteFunc(d.when, func(one int, _ time.Time) bool { _, is := d.programs[one]; return !is })
	}
}

// empties notes that a program has cut a draft off at the start. Nothing is left in it of what others wrote. The lock of the outbox is held.
func (d *draft) empties(program int) {
	if program == 0 {
		// Any of them can be the one.
		return
	}
	for other := range d.programs {
		if other != program {
			// It has read the draft still.
			d.programs[other] = false
		}
	}
}

// follows notes that a draft takes the place of an older one. All who have read that go on from this one, as on any disk. The lock of
// the outbox is held.
func (d *draft) follows(old *draft) {
	for program := range old.programs {
		d.by(program, false)
	}
}

// writers are the programs that wrote a draft. The lock of the outbox is held.
func (d *draft) writers() (all []int) {
	for program, wrote := range d.programs {
		if wrote {
			all = append(all, program)
		}
	}
	return all
}

// known notes that all who have read a draft go by the version that the server made of it, once there is one. The lock of the outbox
// is held.
func (d *draft) known() {
	d.mu.Lock()
	settled := d.settled
	d.mu.Unlock()
	if !settled || d.folder || d.to == nil || d.to.now() == "" {
		return
	}
	v := d.out.began(d, d.path, d.to.now(), d.to.contents())
	v.at, v.left = time.Now(), time.Now()
}

// last is the version that this one is known as now. The lock of the outbox is held.
func (v *view) last() *view {
	for v != nil && v.same != nil {
		v = v.same
	}
	return v
}

// is says whether an entry of a listing is this version. Not every listing has tags.
func (v *view) is(e Entry) bool {
	if v.ETag != "" && e.ETag != "" {
		return v.ETag == e.ETag
	}
	return v.Size == e.Size && v.Modified.Equal(e.Modified)
}

// looked notes that a program has read something of the version that the file was opened at. That counts in every folder: somebody can
// open it for changes while the file is on a screen.
func (f *File) looked() {
	o := f.drive.out.Load()
	if o == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	o.mu.Lock()
	defer o.mu.Unlock()
	if f.goesBy(o); f.view != nil {
		f.read, f.view.last().read = true, true
	}
}

// goesBy notes that a program has the version open. The lock of the file and that of the outbox are held.
func (f *File) goesBy(o *outbox) {
	if f.view != nil || f.plain || f.quiet || f.draft != nil {
		return
	}
	o.tagged(f.here().path, f.here().entry)
	i := slices.IndexFunc(o.views[f.here().path], func(v *view) bool { return v.is(f.here().entry) })
	if i < 0 {
		// Who opens an empty file has read all of it, and no system asks for that.
		o.views[f.here().path] = append(o.views[f.here().path], &view{Entry: f.here().entry, read: f.here().entry.Size == 0})
		i = len(o.views[f.here().path]) - 1
	}
	f.view = o.views[f.here().path][i]
	if f.view.ETag != "" && f.view.ETag != outdated {
		// It is there again, if it ever was elsewhere.
		f.view.past = false
	}
	f.view.users++
	if f.who != 0 {
		o.goes(f.here().path, f.who, f.view, time.Now())
		f.view.by[f.who]++
		if was, v := f.before(), f.view; was != "" && f.asked == "" && v.ETag != "" && o.leadsTo(f.who, was) != f.here().path && o.at(was) == nil {
			// Somebody else has moved it in the moment in which the program opened it, and nobody knew of the program then. It goes on with the old path.
			i := slices.IndexFunc(o.views[was], func(one *view) bool { return one.is(v.Entry) })
			if i < 0 {
				i = len(o.views[was])
				o.views[was] = append(o.views[was], &view{Entry: v.Entry, of: v.of, at: time.Now(), left: time.Now(), read: true, past: true})
			}
			o.goes(was, f.who, o.views[was][i], time.Now())
		}
	} else {
		f.view.unknown = true
	}
	if f.opened.After(f.view.at) {
		f.view.at = f.opened
	}
	if d := o.at(f.here().path); d != nil && d.brought && !d.rested() && d.to != nil {
		// It was on its way to this one when that came here from another folder, and has not seen it.
		if f.view.ETag != "" && f.view.ETag == d.to.base() {
			f.view.ETag, f.view.of = outdated, ""
		}
		f.view.instead(map[int]bool{f.who: true}, d, o.views[f.here().path])
	}
	o.tidy(f.here().path)
}

// lookedAt notes that a program has read something of what is here in the place of the file.
func (f *File) lookedAt(d *draft) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.heard == d || f.quiet {
		return
	}
	f.heard = d
	o := d.out
	o.mu.Lock()
	defer o.mu.Unlock()
	d.by(f.who, false)
	d.known()
}

// goes notes that a program goes by this version of a file from now on, and when it has read or saved that. mu is held.
func (o *outbox) goes(p string, program int, by *view, at time.Time) {
	for _, v := range o.views[p] {
		if v != by && v.by[program] == 0 {
			delete(v.by, program)
			delete(v.when, program)
		}
	}
	if by.by == nil {
		by.by = map[int]int{}
	}
	by.by[program] += 0
	if len(o.in) > 0 && at.After(by.when[program]) {
		if by.when == nil {
			by.when = map[int]time.Time{}
		}
		by.when[program] = at
	}
	if by.users > 0 {
		// It has opened it once more.
		delete(o.shut[p], program)
	}
	if len(by.by) > mostPrograms {
		maps.DeleteFunc(by.by, func(one, open int) bool { return one != program && open == 0 && !o.runs(one) })
		maps.DeleteFunc(by.when, func(one int, _ time.Time) bool { _, is := by.by[one]; return !is })
	}
}

// Begins notes that a program has just opened the file and may read it, and only may do nothing else with it. It says whether what the
// system keeps of the file has to go first. The system would answer from that by itself, and nobody here would hear that the program
// has read this version.
//
// Most programs have not read any other, and go by this one from now on. One that has may only want to know whether the file is still
// there, and goes by the other one until it reads something.
func (f *File) Begins(only bool) (anew bool) {
	o := f.drive.out.Load()
	if o == nil {
		return false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.who == 0 || f.plain {
		return false
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	is := func(v *view) bool { return v.is(f.here().entry) }
	knows, first := false, o.own(f.here().path, []int{f.who}) == nil
	if d := f.draft; d != nil {
		if _, knows = d.programs[f.who]; !knows && first {
			d.by(f.who, false)
			d.known()
		}
		return !knows && !first
	}
	if first && (only || !slices.ContainsFunc(o.views[f.here().path], func(v *view) bool { return !is(v) })) {
		// One that can also write may be about to do that for a program that has read an older one.
		f.goesBy(o)
		return false
	}
	return !slices.ContainsFunc(o.views[f.here().path], func(v *view) bool { _, goes := v.by[f.who]; return goes && is(v) })
}

// Of says whether a program has the file open.
func (f *File) Of(program int) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.who == program
}

// overlooked notes that a file which somebody read is closed. mu is held.
func (o *outbox) overlooked(f *File) {
	if v := f.view.last(); v != nil {
		v.users--
		if f.who != 0 {
			v.by[f.who]--
		}
		v.left = time.Now()
		o.tidy(f.here().path)
	}
}

// tidy forgets the versions of a file that nothing goes by any more. mu is held.
func (o *outbox) tidy(p string) {
	last := lastSeen(present(o.views[p]))
	all := slices.DeleteFunc(o.views[p], func(v *view) bool {
		return v.users == 0 && (v != last && len(v.by) == 0 || time.Since(v.left) > knownFor)
	})
	if o.views[p] = all; len(all) == 0 {
		delete(o.views, p)
	}
}

// tidyAll does that for all files. When there are very many, as after a search through all of a library, those go too that only
// programs have read which have ended. If that is not enough, those go that were read by such a search, the oldest first. mu is held.
func (o *outbox) tidyAll() {
	for p := range o.views {
		o.tidy(p)
	}
	if len(o.views) <= mostViews {
		return
	}
	runs, read := map[int]bool{}, map[int]int{}
	for p, all := range o.views {
		stays := false
		for _, v := range all {
			stays = stays || v.users > 0 || v.unknown
			for program := range v.by {
				if _, asked := runs[program]; !asked {
					runs[program] = o.runs(program)
				}
				stays = stays || runs[program]
				read[program]++
			}
		}
		if !stays {
			delete(o.views, p)
		}
	}
	if len(o.views) <= atMost {
		return
	}
	type file struct {
		path string
		at   time.Time
	}
	var some []file
	for p, all := range o.views {
		if !slices.ContainsFunc(all, func(v *view) bool {
			if v.users > 0 {
				return true
			}
			for program := range v.by {
				if runs[program] && read[program] <= aSearch {
					return true
				}
			}
			return false
		}) {
			some = append(some, file{p, lastSeen(all).at})
		}
	}
	slices.SortFunc(some, func(a, b file) int { return a.at.Compare(b.at) })
	// A few more than needed, so that this is not done each time.
	for _, one := range some[:min(len(some), len(o.views)-atMost*9/10)] {
		delete(o.views, one.path)
	}
}

// present are the versions without those of files that went elsewhere from here.
func present(all []*view) []*view {
	if !slices.ContainsFunc(all, func(v *view) bool { return v.past }) {
		return all
	}
	return slices.DeleteFunc(slices.Clone(all), func(v *view) bool { return v.past })
}

// takeAlong takes what programs have read along with a file or a folder. A program that knows only the old name may save under that, and
// if another file is there by then, it has not read that one. mu is held.
func (o *outbox) takeAlong(from string, at func(string) string) {
	was := map[string][]*view{}
	for p, all := range o.views {
		if below(from, p) {
			was[p] = all
			delete(o.views, p)
		}
	}
	for p, all := range was {
		var stay []*view
		for _, v := range all {
			switch {
			case v.past:
				stay = append(stay, v)
				// Whoever comes there by the old name has read this one, and not what has the name now.
				if to := at(p); !slices.ContainsFunc(o.views[to], func(one *view) bool { return one.is(v.Entry) }) {
					also := *v
					also.by, also.when = maps.Clone(v.by), maps.Clone(v.when)
					o.views[to] = append(o.views[to], &also)
				}
				continue
			case v.read && len(v.by) > 0:
				old := &view{Entry: v.Entry, of: v.of, at: v.at, left: time.Now(), by: map[int]int{}, read: true, past: true}
				for program := range v.by {
					old.by[program] = 0
				}
				stay = append(stay, old)
			}
			// What there was under the new name stays past, unless it is this one, which is back.
			to := at(p)
			o.views[to] = append(slices.DeleteFunc(o.views[to], func(one *view) bool { return one.past && one.is(v.Entry) }), v)
			if v.ETag != "" && v.ETag != outdated {
				// Somebody can have found it there already, when it was not moved from here.
				o.turns(to, len(o.views[to])-1, v.Entry, v.of)
			}
		}
		if len(stay) > 0 {
			o.views[p] = append(o.views[p], stay...)
		}
	}
}

// strangers are the programs that have read a file under its new name, while something waited here under the old one. It comes there now, and none
// of them knows what is in it: what they save goes beside it. One that has saved what waits, and has gone on with the file under its new name after
// that, is one of them too. before returns the old path of a new one. mu is held.
func (o *outbox) strangers(drafts []*draft, before func(string) string) {
	for _, d := range drafts {
		if d.dead || d.folder || d.to == nil {
			continue
		}
		d.brought = true
		d.mu.Lock()
		touched := d.touched
		d.mu.Unlock()
		for _, v := range present(o.views[d.path]) {
			if !v.read {
				continue
			}
			some := map[int]bool{}
			for program := range v.by {
				// Each has done one of the two last, whatever the others did meanwhile.
				if _, knows := d.programs[program]; !knows || !v.when[program].Before(d.when[program]) {
					some[program] = true
				}
			}
			// Of one without a number only the time is known at which it was here.
			nobody := (v.unknown || len(v.by) == 0) && !v.at.Before(touched)
			if base := d.to.base(); base != "" && v.ETag == base && (len(some) > 0 || nobody) {
				// It is not there any more for them, and that is what this says.
				v.ETag, v.of = outdated, ""
			}
			v.instead(some, d, o.views[before(d.path)])
		}
	}
}

// instead notes that what some programs have on the screen is this version. It is not what they have saved before in a draft, and not one of these
// older versions either. What they have read under an old name of a file stays known there, since another file can get that name. The lock of the outbox
// is held.
func (v *view) instead(programs map[int]bool, d *draft, older []*view) {
	maps.DeleteFunc(d.programs, func(program int, _ bool) bool { return programs[program] })
	for _, old := range older {
		if old != v && !old.past {
			maps.DeleteFunc(old.by, func(program, open int) bool { return open == 0 && programs[program] })
		}
	}
}

// base is the version whose place something from here takes, or "".
func (t *target) base() string {
	after, _ := t.follows()
	return cmp.Or(t.now(), after.ETag)
}

// leaves notes what programs have saved as a new file, when that goes away from there before anybody knows whether the server has it. If it
// does, somebody else can go on with it, and those programs have not seen that. mu is held.
func (o *outbox) leaves(p string, programs map[int]bool, to *target) {
	if to == nil || to.now() != "" || len(programs) == 0 {
		return
	}
	tried := to.unanswered()
	if len(tried) == 0 {
		return
	}
	v := &view{Entry: Entry{ETag: outdated}, of: tried[len(tried)-1], at: time.Now(), left: time.Now(), read: true, past: true, tried: tried, unheard: to.silences()}
	o.views[p] = append(slices.DeleteFunc(o.views[p], func(one *view) bool { return one.past && one.ETag == outdated }), v)
	for program := range programs {
		o.goes(p, program, v, time.Now())
	}
	o.tidy(p)
}

// lastSeen is the version that somebody opened last, or nil.
func lastSeen(all []*view) (last *view) {
	for _, v := range all {
		if last == nil || v.at.After(last.at) {
			last = v
		}
	}
	return last
}

// own is the version of a file that some programs go by, or nil if they never read any. One that they still have open is what they
// are working with, even if they read a newer one meanwhile. One that they opened and of which nobody has read anything does not count:
// it can be the same as the one before, and nobody has looked. If they go by different ones, it is the oldest: the others may not know
// what that one leaves out. mu is held.
func (o *outbox) own(p string, programs []int) (oldest *view) {
	for _, program := range programs {
		var all []*view
		var first *view
		for _, v := range o.views[p] {
			open, is := v.by[program]
			if !v.read || !is {
				continue
			}
			if all = append(all, v); open > 0 && (first == nil || v.at.Before(first.at)) {
				first = v
			}
		}
		if v := cmp.Or(first, lastSeen(all)); v != nil && (oldest == nil || v.at.Before(oldest.at)) {
			oldest = v
		}
	}
	return oldest
}

// seen is the version of a file that some programs go by. If they never read any, it is the one that all others go by, or nil. One of
// which nobody has read anything counts only when there is no other: if it is what they mean after all, it turns out to be the same or
// both are kept. mu is held.
func (o *outbox) seen(p string, programs []int) (first *view) {
	if v := o.own(p, programs); v != nil {
		return v
	}
	here := present(o.views[p])
	all := slices.DeleteFunc(slices.Clone(here), func(v *view) bool { return !v.read })
	if len(all) == 0 {
		all = here
	}
	for _, v := range all {
		if v.users > 0 && (first == nil || v.at.Before(first.at)) {
			first = v
		}
	}
	if first != nil {
		return first
	}
	return lastSeen(all)
}

// sent notes a version that came from here and took the place of base. mu is held.
func (o *outbox) sent(d *draft, p, base, tag, of string) {
	o.called(p, base, Entry{ETag: tag}, of)
	v := o.began(d, p, tag, of)
	v.of, v.at, v.left = of, time.Now(), time.Now()
	v.beside, v.copy = "", nil
	// It is what is there, also when it follows one that was gone.
	v.past, v.tried, v.unheard = false, nil, nil
	if t := d.to; t != nil && t.made != nil {
		t.mixed = t.mixed || !subset(d.writers(), t.made)
	}
}

// called notes that a version has another tag now, or that one from here took its place. of is the sum of what is in that, if it is
// known. mu is held.
func (o *outbox) called(p, from string, to Entry, of string) {
	from = cmp.Or(from, outdated)
	o.turns(p, slices.IndexFunc(o.views[p], func(v *view) bool { return v.ETag == from }), to, of)
}

// tagged gives versions of a file that were read when the listing had no tags the one that they have, now that somebody knows it. mu is
// held.
func (o *outbox) tagged(p string, e Entry) {
	for e.ETag != "" {
		i := slices.IndexFunc(o.views[p], func(v *view) bool { return v.ETag == "" && v.is(e) })
		if i < 0 {
			return
		}
		o.turns(p, i, e, o.views[p][i].of)
	}
}

// turns does what called says for the version with the number i. mu is held.
func (o *outbox) turns(p string, i int, to Entry, of string) {
	j := slices.IndexFunc(o.views[p], func(v *view) bool { return v.ETag == to.ETag })
	switch {
	case i < 0 || i == j:
	case j < 0:
		o.views[p][i].Entry, o.views[p][i].of = to, of
	default:
		// Somebody has seen it under that one before the answer was here.
		was, is := o.views[p][i], o.views[p][j]
		// A copy beside the file is for those who made it, and not for others who go by this version from now on.
		with, other := is, was
		if with.beside == "" {
			with, other = was, is
		}
		if subset(slices.Collect(maps.Keys(other.by)), slices.Collect(maps.Keys(with.by))) {
			is.beside, is.copy = with.beside, with.copy
		} else {
			is.beside, is.copy = "", nil
		}
		for program, open := range was.by {
			o.goes(p, program, is, was.when[program])
			is.by[program] += open
		}
		is.unknown, is.read = is.unknown || was.unknown, is.read || was.read
		is.users += was.users
		if was.at.After(is.at) {
			is.at = was.at
		}
		was.same = is
		o.views[p] = slices.Delete(o.views[p], i, i+1)
		is.of = cmp.Or(is.of, of)
		o.tidy(p)
	}
}

// began finds the version of a file that all who have read a draft go on from: the one that it began with if the server has another
// one now, or the one that came of it. of is the sum of what is in that. mu is held.
func (o *outbox) began(d *draft, p, tag, of string) *view {
	// It may be one without a tag, or none at all.
	tag = cmp.Or(tag, outdated)
	i := slices.IndexFunc(o.views[p], func(v *view) bool { return v.ETag == tag })
	if i < 0 {
		// The drive was started after it was read, or nobody read it. It counts for others only until they read one.
		i = len(o.views[p])
		o.views[p] = append(o.views[p], &view{Entry: Entry{ETag: tag}, of: of, left: time.Now()})
	}
	v := o.views[p][i]
	v.read = true
	for program := range d.programs {
		o.goes(p, program, v, d.when[program])
	}
	o.tidy(p)
	return v
}

// another is the version that some programs go by, if what is here in the place of the file began with a later one of somebody else:
// what they save then goes beside it. to is where that goes, and they may have read it. It is nil if they can go on from there. mu
// is held.
func (o *outbox) another(p string, to *target, read map[int]bool, programs []int) *view {
	if to == nil {
		return nil
	}
	// Those who have read what is here know what is in it. One of the others can have written a part all the same.
	programs = slices.DeleteFunc(slices.Clone(programs), func(program int) bool { _, has := read[program]; return has })
	if v := o.own(p, programs); v != nil && !to.began(v) && !(v.past && to.now() == "") {
		return v
	}
	return nil
}

// began says whether a version is the one whose place something from here takes. One that was read when the listing had no tags is
// found by its size and its time. If nobody knows those any more, it is another one, and both are kept.
func (t *target) began(v *view) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if v.ETag != "" {
		return v.ETag == cmp.Or(t.tag, t.after.ETag, outdated)
	}
	return v.is(t.was)
}

// agree looks into the version that some programs go by and into the one that the draft at the path began with, before the two are
// taken for the work of different people: SharePoint gives a file another tag by itself. If they are the same, those programs go by
// the one of the draft from then on. A program can have put that draft out of the way for the new version.
func (o *outbox) agree(ctx context.Context, p string, programs ...int) error {
	o.mu.Lock()
	var v *view
	var to *target
	if d := o.at(p); d != nil {
		to = d.to
		v = o.another(p, to, d.programs, programs)
	} else if a := o.aways[p]; a != nil && a.there.ETag == "" {
		to = a.to
		v = o.another(p, to, a.d.programs, programs)
	}
	if v == nil {
		o.mu.Unlock()
		return nil
	}
	was, sums := v.Entry, []string{v.of}
	o.mu.Unlock()
	sums = append(sums, o.drive.blocks.held(p, was))
	sums = slices.DeleteFunc(sums, func(of string) bool { return of == "" })
	of, tag := to.contents(), to.now()
	if began := to.before(); of == "" && began.ETag != "" && len(sums) > 0 {
		var err error
		if of, err = o.fromHere(ctx, p, began, sums...); err != nil {
			// Without an answer, both are kept.
			return ctx.Err()
		}
	}
	if of == "" || !slices.Contains(sums, of) {
		return nil
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.turns(p, slices.Index(o.views[p], v), Entry{ETag: cmp.Or(tag, outdated)}, of)
	return nil
}

// alike finds the versions of a file that differ only by their tags from the one whose place something from here is about to take.
// Those who went by one of them go on from the new one too. Later nobody could tell any more that they were the same.
func (o *outbox) alike(p string, to *target) {
	o.mu.Lock()
	tag := cmp.Or(to.now(), outdated)
	var others []view
	for _, v := range o.views[p] {
		if v.ETag != tag && v.ETag != "" {
			others = append(others, *v)
		}
	}
	o.mu.Unlock()
	if len(others) == 0 {
		return
	}
	of := cmp.Or(to.contents(), o.drive.blocks.held(p, to.before()))
	if of == "" {
		return
	}
	found := false
	for _, v := range others {
		if cmp.Or(v.of, o.drive.blocks.held(p, v.Entry)) == of {
			o.mu.Lock()
			o.called(p, v.ETag, Entry{ETag: tag}, of)
			o.mu.Unlock()
			found = true
		}
	}
	if found {
		// That goes for the time after a crash too.
		o.drive.keepReaders(shortly)
	}
}

// apart gives a draft a name of its own next to a file, because what is there comes from somebody else who saved after the version v
// that this one began with. If the same programs have a copy there from the last time, it is the next version of that. mu is held.
func (o *outbox) apart(d *draft, p string, v *view) {
	d.beside = true
	writers := d.writers()
	var old *draft
	if v.beside != "" {
		old = o.at(v.beside)
	}
	// Those that nobody has a name for any more are one here, and need not be the same.
	several := v.ETag == outdated && v.beside != "" && (len(writers) == 0 || !subset(writers, v.copy.made))
	if v.beside == "" || several || v.copy.mixed || old != nil && (old.to != v.copy || !subset(old.writers(), v.copy.made) || old.wrote.After(d.wrote)) {
		// There is none, or somebody has worked on the copy since, or what waits there was written after this.
		o.differs(d, p)
		v.beside, v.copy = d.path, d.to
		v.copy.made, v.copy.copied = writers, true
		return
	}
	for _, program := range writers {
		if !slices.Contains(v.copy.made, program) {
			v.copy.made = append(v.copy.made, program)
		}
	}
	if old != nil {
		d.follows(old)
		o.gives(old, d)
	}
	o.move(d, v.beside, v.copy)
}

// subset says whether all of some programs are among others.
func subset(some, others []int) bool {
	return !slices.ContainsFunc(some, func(one int) bool { return !slices.Contains(others, one) })
}

// takes is where a new version of a file goes that some programs made, and which a listing has as now. They began with it at since. mu
// is held.
func (o *outbox) takes(p string, now Entry, since time.Time, programs ...int) *target {
	v := o.seen(p, programs)
	switch {
	case v == nil:
		was, unseen := o.drive.unseen(p, now, since)
		if !unseen {
			return &target{tag: now.ETag, was: now}
		}
		// Somebody else saved it, and nobody here knows that yet. The new version goes by the one before, and so beside the file.
		t := &target{tag: cmp.Or(was.ETag, outdated), was: was, blind: true}
		if u, there := o.fromUs[p]; there && u.guid == guid(cmp.Or(was.ETag, now.ETag)) {
			// It can still be the one from here, in which SharePoint has written something.
			t.of = u.of
		}
		return t
	case v.is(now):
		return &target{tag: now.ETag, was: now, of: v.of}
	case v.ETag == "":
		return &target{tag: outdated}
	}
	return &target{tag: v.ETag, was: v.Entry, of: v.of}
}

// instead is where a new version of a file goes that a program put out of the way. Windows does not say which one did that, and which
// one wrote the new version is known. mu is held.
func (o *outbox) instead(p string, a *absent, programs ...int) *target {
	delete(o.aways, p)
	if a.verdict != nil {
		// The program has deleted it, and what another one writes to it from now on goes nowhere.
		defer o.bury(a.d)
		o.stir()
	}
	if a.backup {
		a.grip = o.hold(false, p)
		o.stir()
	}
	if a.there.ETag != "" {
		if o.own(p, programs) != nil {
			return o.takes(p, a.there, time.Now(), programs...)
		}
	} else if v := o.another(p, a.to, a.d.programs, programs); v != nil {
		// The new one goes beside the file, and what was put away for it is still the last that the others know.
		a.d.home = p
		return &target{tag: cmp.Or(v.ETag, outdated), was: v.Entry, of: v.of}
	}
	// Now it is an older version, whatever became of it.
	if a.d.savedAt(""); a.to != nil && a.to.copied {
		a.to.mixed = true
	}
	return a.to
}

// goesHome puts a draft back into its place, when the program that put it away for a new version is done and deletes it, and that
// version went elsewhere. It says whether there was a reason to. mu is held.
func (o *outbox) goesHome(d *draft) bool {
	p := d.home
	if p == "" || d.was == nil || o.may(p) != nil {
		return false
	}
	d.home = ""
	// If this fails, both are there under the other names after a restart, and people hear of them.
	note := func(d *draft) { go func() { _ = o.noteAll(d, "") }() }
	if one := o.at(p); one != nil {
		if one.folder || one.to == nil || one.to == d.was {
			return false
		}
		o.apart(one, p, o.began(one, p, one.to.now(), one.to.contents()))
		note(one)
	}
	to := d.was
	d.was = nil
	d.savedAt("")
	o.move(d, p, to)
	note(d)
	return true
}

// apart gives an open file a draft of its own before anything is written to it, if its program goes by another version than the draft
// that is there. With keep, what is in that one is in the new one too. It returns nil when the program can go on with the one that
// is there.
func (f *File) apart(ctx context.Context, d *draft, keep bool) (*draft, error) {
	o := d.out
	f.mu.Lock()
	who, fits := f.who, !f.wrote && f.draft == d
	f.mu.Unlock()
	o.mu.Lock()
	p, v := o.passed(f, d, who)
	// What went beside the file can be deleted, or have a next version, and the file that the program has opened is still there.
	fits = fits && (p != d.path && !f.gone.Load() || o.counts(d)) && o.may(p) == nil && v != nil
	to := &target{}
	if fits && p != d.path {
		// It goes where the program has the file, and not beside it.
		to = &target{tag: cmp.Or(v.ETag, outdated), was: v.Entry, of: v.of}
	}
	n := o.newDraft(p)
	o.mu.Unlock()
	if !fits {
		return nil, nil
	}
	data, id, err := o.fresh()
	if err != nil {
		return nil, err
	}
	n.io.Lock()
	defer n.io.Unlock()
	n.data, n.id, n.to = data, id, to
	if keep {
		if n.size, err = io.CopyBuffer(struct{ io.Writer }{data}, struct{ io.Reader }{io.NewSectionReader(reads{ctx, d}, 0, math.MaxInt64)}, make([]byte, blockSize)); err != nil {
			n.empty()
			return nil, err
		}
	}
	if err := n.begin(); err != nil {
		n.erase()
		n.empty()
		return nil, err
	}
	f.mu.Lock()
	o.mu.Lock()
	now, v := o.passed(f, d, who)
	if v == nil || f.draft != d || f.wrote || now != p {
		o.mu.Unlock()
		f.mu.Unlock()
		n.erase()
		n.empty()
		return nil, nil
	}
	o.lets(d, f)
	f.join(n)
	n.by(who, true)
	if p != d.path && o.at(p) == nil {
		// Its program can go by another version by now.
		n.to = &target{tag: cmp.Or(v.ETag, outdated), was: v.Entry, of: v.of}
		o.put(n)
	} else {
		o.apart(n, p, v)
	}
	o.mu.Unlock()
	f.mu.Unlock()
	return n, nil
}

// passed is the version that the program of an open file goes by, if it is another one than the draft that is there began with, and the path that
// this is about. That is the one by which the program has opened the file, if the draft has gone beside it since: the program does not know what is
// in the draft, and would write over it. mu is held.
func (o *outbox) passed(f *File, d *draft, who int) (string, *view) {
	opened := f.here().path
	if _, knows := d.programs[who]; !knows && opened != d.path && d.beside {
		if v := o.own(opened, []int{who}); v != nil {
			return opened, v
		}
	}
	return d.path, o.another(d.path, d.to, d.programs, []int{who})
}

// counts says whether anything comes of what a program writes to a draft that it has open. That is also so for one that gave way to a
// newer version on the server, and not for one that is deleted, or was taken elsewhere when its folder was closed. mu is held.
func (o *outbox) counts(d *draft) bool {
	a := o.aways[d.path]
	return !d.dead && (a == nil || a.d != d)
}

// reads reads a draft for as long as somebody wants it.
type reads struct {
	ctx context.Context
	d   *draft
}

func (r reads) ReadAt(buf []byte, off int64) (int, error) { return r.d.readAt(r.ctx, buf, off) }

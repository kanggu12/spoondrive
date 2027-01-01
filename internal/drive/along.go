package drive

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"time"
)

// Finder is a remote that can say where something is by the number that it keeps wherever it goes.
type Finder interface {
	// Whereabouts returns the path of a file or a folder, or ErrNotFound when it is not in this library any more.
	Whereabouts(ctx context.Context, id string, folder bool) (string, error)
}

// way is what programs still have under a path that the server has given up: somebody else has moved the file or the folder that was
// there, or deleted the folder, while they worked with it. They know only the old path, and what they save there has to arrive.
type way struct {
	// from is the path that they know. For a folder that is nowhere it is the one where that would be now.
	from string
	// to is where it is now, or "" for a folder that is nowhere. That one is there for these programs only, with nothing in it but what they
	// write, and none of it is on the server until somebody saves a file or makes a folder there.
	to string
	// id is its number. When something with another one has the old path, that is what everybody means from then on.
	id     string
	folder bool
	// folders are those that are kept, when it is nowhere: the ones that programs work in, and all above them.
	folders map[string]bool
	// others are paths that something else has by now, first of all the old one of the folder. Somebody has made a new folder with that name, for
	// instance. Below them only what the programs had in hand by then still leads to where it is, and that is held. Both are in small letters, and
	// held is in order.
	others map[string]bool
	held   []string
	// unlisted are those of the others in which there may be something with the name of what is held.
	unlisted []string
	// stays is whether windows on it stay as well. They do while somebody has something in hand there, and not only read it.
	stays bool
	// programs are those that worked with it. All others get to know nothing of the old path. unknown is whether there was one without a number.
	programs map[int]bool
	unknown  bool
	// beside is whether it is only what a program has put out of the way of a new version, beside a file that is in another folder now.
	beside bool
	at     time.Time
	// used is when a program had something of it in hand last, and looked when somebody looked last whether a folder that is nowhere is back.
	used, looked time.Time
}

// hands is who works with something here.
type hands struct {
	// programs are the numbers of those that do, and unknown is whether there is one that has none.
	programs map[int]bool
	unknown  bool
	// folders are those that they work in.
	folders map[string]bool
	// some is whether anything here is about it, and busy whether that is more than what a program has read once: it has a file open, or a
	// document, or has written something that the server does not have.
	some, busy bool
}

const (
	// mostWays is how many of them there can be. A program that has read very many files could make one for each.
	mostWays = 100
	// checkWays is how often somebody looks whether they are still used. That goes through everything that programs have read.
	checkWays = 10 * time.Second
	// mostMissed is how many things that are missing in a listing are looked for at a time.
	mostMissed = 8
)

var (
	// errStill is said of what a listing does not have, when it is there after all or nobody knows where it is. What was known before counts on.
	errStill = fmt.Errorf("%w about where it is", ErrOffline)
	// errElsewhere is said of a file that is on its way to where somebody else has moved it, or its folder. It goes out from there.
	errElsewhere = errors.New("it is somewhere else now")
)

// browses says whether a program is one with which people look through folders. What it has read says nothing about what it does next. mu is
// held.
func (o *outbox) browses(program int) bool {
	return o.drive.Browses != nil && o.drive.Browses(program)
}

// passes says whether a program goes this way. One without a number has the file open already: Windows says who it is only then, and nobody
// else gets that far.
func (w *way) passes(program int) bool { return program == 0 || w.programs[program] }

// leadsOn says whether one leads a program from a path to somewhere else. mu is held.
func (o *outbox) leadsOn(w *way, program int, p string) bool {
	if w.to == "" || !w.passes(program) || !under(w.from, p) {
		return false
	}
	if len(w.others) == 0 {
		return true
	}
	at, next := strings.ToLower(p), ""
	for ; !w.others[at]; at = parent(at) {
		if next = at; at == "" {
			return false
		}
	}
	// next is the first on the way that nothing else has. It is not in the new folder, and so it is the one that the program means.
	if next != "" && w.holds(next) {
		return true
	}
	// A program that saves makes other files beside the one that it has in hand. Where nothing can be changed here, those are not meant for the new
	// folder.
	return program != 0 && len(w.held) > 0 && o.may(p) != nil && !o.drive.lists(p)
}

// lists says whether the last listing of a folder has something with this name.
func (d *Drive) lists(p string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	f := d.last(parent(p))
	if f == nil {
		return false
	}
	_, is := f.byName[path.Base(p)]
	return is
}

// holds says whether programs had something in hand at a path or below it, which is in small letters.
func (w *way) holds(p string) bool {
	_, is := slices.BinarySearch(w.held, p)
	i, _ := slices.BinarySearch(w.held, p+"/")
	return is || i < len(w.held) && below(p, w.held[i])
}

// done says whether something else has all the paths that led on.
func (w *way) done() bool {
	return !slices.ContainsFunc(w.held, func(p string) bool { return !w.others[p] })
}

// givesUp notes that something else has a path by now, which may be an old one of something, and says whether nothing leads on there any more. mu is
// held.
func (o *outbox) givesUp(w *way, p string) bool {
	switch at := strings.ToLower(p); {
	case w.to == "":
		delete(w.folders, p)
		return len(w.folders) == 0
	case !w.folder && strings.EqualFold(w.from, p):
		o.behind(w, p)
		return true
	case !w.folder:
		return false
	case len(w.others) > 0:
		if w.others[parent(at)] {
			o.misses(w, p)
		}
	case strings.EqualFold(w.from, p):
		w.others = map[string]bool{}
		o.holding(w)
		o.misses(w, p)
	default:
		return false
	}
	return w.done()
}

// holding finds out what programs have in hand of a folder that they know under an old path. mu is held.
func (o *outbox) holding(w *way) {
	held := map[string]bool{}
	for _, p := range w.held {
		held[p] = true
	}
	o.uses(func(at string) bool { return at != w.to && below(w.to, at) }, func(at string, program int, _ bool) {
		if w.programs[program] || program == 0 && w.unknown {
			held[strings.ToLower(w.from+at[len(w.to):])] = true
		}
	})
	w.held = slices.Sorted(maps.Keys(held))
}

// misses notes that something else has a path at which programs had something in hand, or below it. mu is held.
func (o *outbox) misses(w *way, p string) {
	at := strings.ToLower(p)
	if w.others[at] || !w.holds(at) {
		return
	}
	w.others[at] = true
	if _, only := slices.BinarySearch(w.held, at); !only {
		w.unlisted = append(w.unlisted, p)
	}
	o.behind(w, p)
}

// behind leaves what programs have read by a way at the path that they know, now that something else gets it. Without that they would write over
// a file that they have never seen, as if they had meant that one. mu is held.
func (o *outbox) behind(w *way, p string) {
	now := w.to + p[len(w.from):]
	for _, some := range o.in {
		for _, d := range some {
			// What they have made and what waits here has no version yet that they could go by. It is not what comes to this path all the same.
			if d.folder || d.dead || d.to == nil || !under(now, d.path) {
				continue
			}
			var made *view
			was := p + d.path[len(now):]
			for program := range d.programs {
				if slices.ContainsFunc(present(o.views[d.path]), func(v *view) bool { _, is := v.by[program]; return is && v.read }) {
					continue
				}
				if made == nil {
					made = &view{Entry: Entry{ETag: outdated}, at: time.Now(), left: time.Now(), read: true, past: true}
					o.views[was] = append(o.views[was], made)
				}
				o.goes(was, program, made, d.when[program])
			}
		}
	}
	for at, all := range maps.Clone(o.views) {
		if !under(now, at) {
			continue
		}
		was := p + at[len(now):]
		for _, v := range present(all) {
			if !v.read || len(v.by) == 0 {
				continue
			}
			i := slices.IndexFunc(o.views[was], func(one *view) bool { return one.past && one.is(v.Entry) })
			if i < 0 {
				o.views[was] = append(o.views[was], &view{Entry: v.Entry, of: v.of, at: v.at, left: time.Now(), read: true, past: true})
				i = len(o.views[was]) - 1
			}
			for program := range v.by {
				// Windows does not say who asks for a file under the old path, and so any of them can know only that.
				o.goes(was, program, o.views[was][i], v.when[program])
			}
		}
	}
}

// joins has a way be there for a program too that has opened a file by it.
func (d *Drive) joins(program int, asked string) {
	o := d.out.Load()
	if o == nil || program == 0 {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.browses(program) {
		return
	}
	at := o.leadsTo(0, asked)
	for _, w := range o.ways {
		if w.programs != nil && o.leadsOn(w, 0, asked) && w.to+asked[len(w.from):] == at {
			w.programs[program] = true
		}
	}
}

// closes notes that programs have closed a document, because they have deleted the file beside it that said so. What they save under its name after
// that can be another document. mu is held.
func (o *outbox) closes(lock string, programs map[int]bool) {
	of := func(p string) bool { return parent(p) == parent(lock) && documentOf(path.Base(lock), path.Base(p)) }
	shut := map[string]bool{}
	for p := range o.views {
		if of(p) {
			shut[p] = true
		}
	}
	o.endWays(func(w *way) bool {
		if w.folder || w.to == "" || !of(w.from) && !of(w.to) {
			return false
		}
		shut[w.to] = true
		maps.DeleteFunc(w.programs, func(program int, _ bool) bool { _, is := programs[program]; return is })
		return len(w.programs) == 0 && !w.unknown
	})
	for p := range shut {
		if o.shut[p] == nil {
			o.shut[p] = map[int]bool{}
		}
		for program := range programs {
			o.shut[p][program] = true
		}
	}
}

// leads returns where a path is now for the program that asks. What comes out is a path of the server, and no program knows it by that. So
// nobody may ask with it again: two folders can have changed their names with each other.
func (d *Drive) leads(ctx context.Context, p string) string {
	if o := d.out.Load(); o == nil || o.onWays.Load() == 0 {
		return p
	}
	return d.leadsFor(asks(ctx), p)
}

func (d *Drive) leadsFor(program int, p string) string {
	o := d.out.Load()
	if o == nil || o.onWays.Load() == 0 {
		return p
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.leadsTo(program, p)
}

// leadsTo is leads for who holds mu.
func (o *outbox) leadsTo(program int, p string) string {
	var next *way
	for _, w := range o.ways {
		if !o.leadsOn(w, program, p) {
			continue
		}
		// The nearest one counts: a file can have gone out of a folder that went elsewhere after that. Of two folders that had the same name one
		// after the other, the first one leads only to what was in hand there.
		if next == nil || len(w.from) > len(next.from) || len(w.from) == len(next.from) && (len(w.others) > 0 || len(next.others) == 0) {
			next = w
		}
	}
	at := p
	if next != nil {
		at = next.to + p[len(next.from):]
	}
	if scratch(path.Base(p)) {
		// Also when it is known who asks: a listing that comes in the middle of a save can change where the path leads.
		return o.lastWritten(p, at)
	}
	return at
}

// lastWritten is where a program that nobody knows finds a file that it has made for itself. Windows does not say who gives such a file the name of a
// document. When a folder has another name now and there is a new one with the old name, programs can have made one in each of them, with the same
// name. Then it is the one that was written last, since a program does both at once. Otherwise it is the one at at. mu is held.
func (o *outbox) lastWritten(p, at string) string {
	is := o.at(at)
	look := func(other string) {
		if d := o.at(other); d != nil && d != is && d.to == nil && (is == nil || is.to == nil && is.entry().Modified.Before(d.entry().Modified)) {
			at, is = other, d
		}
	}
	look(p)
	for _, w := range o.ways {
		if w.to != "" && under(w.from, p) {
			look(w.to + p[len(w.from):])
		}
	}
	return at
}

// bothLead is leads for a file and for the name that it gets. A program that puts an old version out of the way does that in the same folder.
// When somebody else has moved the file into another one, that other name is there too, and beside is true.
func (d *Drive) bothLead(ctx context.Context, from, to string) (at, next string, beside bool) {
	at, next = d.leads(ctx, from), d.leads(ctx, to)
	if at == from || !strings.EqualFold(parent(from), parent(to)) || strings.EqualFold(parent(at), parent(next)) {
		return at, next, false
	}
	if near := path.Join(parent(at), path.Base(to)); scratch(path.Base(to)) || backupName(from, to) {
		return at, near, true
	}
	return at, next, false
}

// goesBeside has those who work with a file find again what one of them has put out of the way there.
func (d *Drive) goesBeside(ctx context.Context, file, from, to string) {
	o, program := d.out.Load(), asks(ctx)
	o.mu.Lock()
	defer o.mu.Unlock()
	w := &way{from: from, to: to, beside: true, programs: map[int]bool{}, unknown: program == 0}
	for _, one := range o.ways {
		if o.leadsOn(one, program, file) {
			maps.Copy(w.programs, one.programs)
		}
	}
	if program != 0 {
		w.programs[program] = true
	}
	o.addWay(w)
}

// under is below for a path as a program writes it, in any case.
func under(folder, p string) bool {
	return len(p) >= len(folder) && strings.EqualFold(p[:len(folder)], folder) && (len(p) == len(folder) || p[len(folder)] == '/')
}

// led calls do with a path as it is now, and once more if somebody has found out meanwhile that it is elsewhere.
func led[T any](ctx context.Context, d *Drive, p string, do func(at string) (T, error)) (T, error) {
	at := d.leads(ctx, p)
	for {
		is, err := do(at)
		if !errors.Is(err, ErrNotFound) {
			return is, err
		}
		if !d.anew(ctx, p, at) {
			return is, err
		}
		at = d.leads(ctx, p)
	}
}

// anew says whether a path leads somewhere else than to at, where nothing is. If it does not, it looks for what the program has read there.
func (d *Drive) anew(ctx context.Context, p, at string) bool {
	if d.leads(ctx, p) != at {
		return true
	}
	d.wanted(ctx, at)
	return d.leads(ctx, p) != at
}

// wanted finds out where a file is that a program asks for once more, after it has read it, and that is not there any more. An editor has it on
// the screen, and saves it under the name that it knows.
func (d *Drive) wanted(ctx context.Context, p string) {
	o := d.out.Load()
	if o == nil {
		return
	}
	o.mu.Lock()
	seen := len(o.views[p]) > 0
	o.mu.Unlock()
	if !seen {
		// Programs look for many names that were never there.
		return
	}
	program := asks(ctx)
	if program == 0 {
		return
	}
	o.mu.Lock()
	moves, v := d.trail.length(), o.own(p, []int{program})
	if v == nil || v.past || v.nowhere || o.shut[p][program] || o.browses(program) || o.ourselves(p, guid(v.ETag)) || o.at(p) != nil || o.aways[p] != nil {
		o.mu.Unlock()
		return
	}
	id := guid(v.ETag)
	o.mu.Unlock()
	if err := d.lostFile(ctx, p, id, moves); errors.Is(err, ErrNotFound) && d.leads(ctx, p) == p {
		o.mu.Lock()
		v.nowhere = true
		o.mu.Unlock()
	}
}

// kept returns a folder that is there only for the program that asks, because somebody else has deleted it while that worked in it.
func (o *outbox) kept(ctx context.Context, p string) (Entry, bool) {
	if o == nil || o.onWays.Load() == 0 {
		return Entry{}, false
	}
	program := asks(ctx)
	o.mu.Lock()
	w := o.keepsNow(p)
	if w == nil || !w.passes(program) {
		o.mu.Unlock()
		return Entry{}, false
	}
	is, above := Entry{Name: path.Base(p), Folder: true, Modified: w.at.UTC().Truncate(time.Second)}, parent(w.from)
	look := time.Since(w.looked) > fresh
	if look {
		w.looked = time.Now()
	}
	o.mu.Unlock()
	if look {
		// Somebody can have taken it out of the bin, and nothing else that the program in it asks for would show that.
		if f, err := o.drive.folder(ctx, above, fresh); err == nil {
			o.listedAgain(above, f.byName, f.asked)
			return o.kept(ctx, p)
		}
	}
	return is, true
}

// keepsNow returns what keeps a folder that the server does not have any more, or nil. mu is held.
func (o *outbox) keepsNow(p string) *way {
	if i := slices.IndexFunc(o.ways, func(w *way) bool { return w.to == "" && w.folders[p] }); i >= 0 {
		return o.ways[i]
	}
	return nil
}

// stays says whether windows stay on a folder that somebody else has deleted.
func (o *outbox) stays(p string) bool {
	if o == nil || o.onWays.Load() == 0 {
		return false
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	w := o.keepsNow(p)
	return w != nil && w.stays
}

// inHands finds out who works with what is at a path or below it. mu is held.
func (o *outbox) inHands(p string) hands {
	h := hands{programs: map[int]bool{}, folders: map[string]bool{}}
	o.uses(func(at string) bool { return below(p, at) }, func(at string, program int, holds bool) {
		h.by(program, holds)
		for dir := at; dir != p; {
			dir = parent(dir)
			h.folders[dir] = true
		}
	})
	return h
}

// by notes one more. nobody stands for a file that goes out from here, whoever wrote it.
func (h *hands) by(program int, holds bool) {
	h.some, h.busy = true, h.busy || holds
	switch {
	case program == nobody:
	case program == 0:
		h.unknown = true
	default:
		h.programs[program] = true
	}
}

const nobody = -1

// uses calls one for each program that works with something at the paths that are wanted. holds is whether it has that in hand now, and has not
// only read it. mu is held.
func (o *outbox) uses(wanted func(at string) bool, one func(at string, program int, holds bool)) {
	type is struct{ runs, browses bool }
	known := map[int]is{}
	uses := func(at string, program int, holds bool) {
		if program <= 0 {
			if holds {
				one(at, program, true)
			}
			return
		}
		p, asked := known[program]
		if !asked {
			p.runs = o.runs(program)
			p.browses = p.runs && o.browses(program)
			known[program] = p
		}
		if p.runs && (holds || !p.browses) {
			one(at, program, holds)
		}
	}
	for at, all := range o.views {
		if !wanted(at) {
			continue
		}
		for _, v := range present(all) {
			if !v.read {
				continue
			}
			for program, open := range v.by {
				if open > 0 || !o.shut[at][program] {
					uses(at, program, open > 0)
				}
			}
			uses(at, 0, v.unknown && v.users > 0)
		}
	}
	for _, all := range o.files {
		for f := range all {
			if at := f.here().path; wanted(at) {
				uses(at, f.who, true)
			}
		}
	}
	written := func(d *draft) {
		unsent := d.to != nil && !d.rested()
		if d.dead || d.users == 0 && !unsent && d.to != nil || !wanted(d.path) {
			return
		}
		for program := range d.programs {
			uses(d.path, program, true)
		}
		uses(d.path, 0, d.users > 0 && len(d.programs) == 0)
		uses(d.path, nobody, unsent)
	}
	for _, some := range o.in {
		for _, d := range some {
			written(d)
		}
	}
	for d := range o.loose {
		written(d)
	}
}

// openWith finds out who works with a file: as inHands, and with the programs that have put a file beside it to say that they have the
// document open. Word reads all of a document at the start, and holds nothing open after that. mu is held.
func (o *outbox) openWith(p string) hands {
	h := o.inHands(p)
	for name, d := range o.in[parent(p)] {
		if d.to != nil || !besides(name) || !documentOf(name, path.Base(p)) {
			continue
		}
		for program := range d.programs {
			if o.runs(program) {
				h.by(program, true)
			}
		}
	}
	return h
}

// numberOf returns the number of a folder as far as a listing has said it, or "". Those that come out of the index have none.
func (d *Drive) numberOf(p string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if f := d.last(p); f != nil && f.self != "" {
		return f.self
	}
	if f := d.last(parent(p)); f != nil {
		if e := f.byName[path.Base(p)]; e.Folder {
			return guid(e.ETag)
		}
	}
	return ""
}

// numberIn returns the number that the listing of the folder with the number above has for the one in it at a path, or "".
func (d *Drive) numberIn(p, above string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	f := d.last(parent(p))
	if f == nil || above == "" || !strings.EqualFold(f.self, above) {
		return ""
	}
	if e := f.byName[path.Base(p)]; e.Folder {
		return guid(e.ETag)
	}
	return ""
}

// listsIt says whether a listing that is not older than that has a folder with this number at a path.
func (d *Drive) listsIt(p, id string, most time.Duration) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	f := d.last(parent(p))
	if f == nil || time.Since(f.asked) >= most {
		return false
	}
	e := f.byName[path.Base(p)]
	return e.Folder && strings.EqualFold(guid(e.ETag), id)
}

// remembers keeps the numbers of folders that nobody can list any more.
func (d *Drive) remembers(folders map[string]bool) {
	numbers := map[string]string{}
	for p := range folders {
		if id := d.numberOf(p); id != "" {
			numbers[p] = id
		}
	}
	d.wasAt(numbers)
}

// wasAt notes the numbers of folders at paths where they are not any more.
func (d *Drive) wasAt(numbers map[string]string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.goneNumbers == nil || len(d.goneNumbers) > mostGone {
		d.goneNumbers = map[string]string{}
	}
	maps.Copy(d.goneNumbers, numbers)
}

// mostGone is how many of these are kept.
const mostGone = 1000

// isThere forgets the numbers of folders that were at a path before, when a listing has another one there. mu is held.
func (d *Drive) isThere(p string, f *folder) {
	for at, id := range d.goneNumbers {
		if e, there := f.byName[path.Base(at)]; parent(at) == p && there && e.Folder && !strings.EqualFold(guid(e.ETag), id) {
			maps.DeleteFunc(d.goneNumbers, func(one, _ string) bool { return below(at, one) })
		}
	}
}

// numberBefore is numberOf, also for a folder that is gone.
func (d *Drive) numberBefore(p string) string {
	if id := d.numberOf(p); id != "" {
		return id
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.goneNumbers[p]
}

// numbersAt are the numbers of the folders that may be meant by a path: the one that a listing has said, and those in which something was saved that
// waits still. Nobody may have listed that one since the start, or another folder can have the name by now.
func (d *Drive) numbersAt(p string) (all []string) {
	if id := d.numberBefore(p); id != "" {
		all = append(all, strings.ToLower(id))
	}
	o := d.out.Load()
	if o == nil {
		return all
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	for in, some := range o.in {
		if !below(p, in) {
			continue
		}
		for _, one := range some {
			if id := strings.ToLower(one.insideOf(p)); id != "" && !slices.Contains(all, id) {
				all = append(all, id)
			}
		}
	}
	return all
}

// viewed are the folders at a path and below it that somebody has in view.
func (d *Drive) viewed(p string) []string {
	l := &d.lookout
	l.mu.Lock()
	defer l.mu.Unlock()
	all := map[string]bool{}
	for w := range l.watched {
		if below(p, w.p) {
			all[w.p] = true
		}
	}
	return slices.Collect(maps.Keys(all))
}

// stands returns the folders at a path and below it that programs are in. Those hear of nothing, and still go along.
func (d *Drive) stands(p string) []string {
	if d.Stands == nil {
		return nil
	}
	return d.Stands(p)
}

// ourselves says whether something is gone from a path because of what was done here, or somebody is finding out about that. id is its number, or
// "" when nobody knows that: something else can have been there before. mu is held.
func (o *outbox) ourselves(p, id string) bool {
	if o.waits(p) {
		return true
	}
	for at := p; at != ""; at = parent(at) {
		if t, gone := o.tombs[at]; gone && (at != p || !t.another(id)) {
			return true
		}
	}
	return false
}

// another says whether a number is that of something else than what went away.
func (t tomb) another(id string) bool {
	return id != "" && t.guid != "" && !strings.EqualFold(id, t.guid)
}

// whereabouts asks where something is. SharePoint takes a path in any case of its letters, and what is saved has to go to exactly the folder that a
// person has named. So if only the case of that one has changed, all below it is where it was, and the answer has the name that they gave.
func (d *Drive) whereabouts(ctx context.Context, finder Finder, id string, folder bool) (string, error) {
	now, err := finder.Whereabouts(ctx, id, folder)
	o := d.out.Load()
	if err != nil || o == nil {
		return now, err
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	is := now
	for _, f := range o.open {
		switch {
		case f == "" || below(f, now) || below(now, f):
			// This is how it is written there.
			return now, nil
		case under(f, now):
			is = f + now[len(f):]
		case under(now, f):
			is = f[:len(now)]
		}
	}
	return is, nil
}

// Numbered returns the path of what has a number on SharePoint, or ErrNotFound when it is not in this library.
func (d *Drive) Numbered(ctx context.Context, id string, folder bool) (string, error) {
	finder, can := d.remote.(Finder)
	if !can {
		return "", ErrNotFound
	}
	return d.whereabouts(ctx, finder, id, folder)
}

// lostFolder finds out what became of a folder that the server does not have, if anybody here has something to do with it, and does what
// follows from that. It returns ErrNotFound when it is not there, and errStill when it is, or when nobody knows.
func (d *Drive) lostFolder(ctx context.Context, p string) error {
	finder, can := d.remote.(Finder)
	o := d.out.Load()
	if !can || p == "" {
		return ErrNotFound
	}
	// It can be one that was nowhere for some time.
	viewed, id := len(d.viewed(p)) > 0 || len(d.stands(p)) > 0, d.numberBefore(p)
	if o == nil {
		if !viewed || id == "" {
			return ErrNotFound
		}
		return d.onlySeen(ctx, finder, p, id)
	}
	o.mu.Lock()
	known, h, moves := o.ourselves(p, id), o.inHands(p), d.trail.length()
	o.mu.Unlock()
	if known || !h.some && !viewed {
		return ErrNotFound
	}
	now, err := "", ErrNotFound
	if id != "" {
		now, err = d.whereabouts(ctx, finder, id, true)
	} else if at, e := o.traced(ctx, finder, p); e != nil {
		return errStill
	} else if at != "" {
		// The drive has started again since somebody listed it, and still something from here belongs there.
		now, err = at, nil
	} else if _, e := o.remote.Stat(ctx, p); !errors.Is(e, ErrNotFound) {
		// Once can be a mistake of the server.
		return errStill
	} else if up := d.goneWith(ctx, p); up != "" {
		return d.lostFolder(ctx, up)
	}
	switch {
	case err == nil && now == p, err != nil && !errors.Is(err, ErrNotFound):
		return errStill
	case err == nil:
		from, to, number := d.highest(ctx, p, now, id)
		if d.fits(ctx, from, to) {
			if d.along(ctx, from, to, number, true, moves) != nil {
				return errStill
			}
			if from != p {
				d.afresh(ctx, from)
			}
			return ErrNotFound
		}
		d.keepFolder(ctx, p, Trouble{Path: from, To: to, Closed: true})
		return ErrNotFound
	}
	d.keepFolder(ctx, p, Trouble{Gone: true})
	return ErrNotFound
}

// goneWith returns the next folder above one whose number is known, if the server does not have that one either. Nobody has listed it since it went
// elsewhere, and it can have done so once more, with all that is in it.
func (d *Drive) goneWith(ctx context.Context, p string) string {
	for up := parent(p); up != ""; up = parent(up) {
		if d.numberBefore(up) == "" {
			continue
		}
		if _, err := d.out.Load().remote.Stat(ctx, up); errors.Is(err, ErrNotFound) {
			return up
		}
		break
	}
	return ""
}

// replaced takes along what programs here have in hand in a folder that somebody else has moved, when another one has its name already. id is the
// number of the one that they know. Windows stay: they show what is in the folder with that name.
func (d *Drive) replaced(ctx context.Context, p, id string) {
	finder, can := d.remote.(Finder)
	o := d.out.Load()
	if !can || o == nil {
		return
	}
	o.mu.Lock()
	known, h, moves := o.ourselves(p, id), o.inHands(p), d.trail.length()
	o.mu.Unlock()
	if known || !h.some {
		return
	}
	if now, err := d.whereabouts(ctx, finder, id, true); err == nil && now != p && d.fits(ctx, p, now) {
		if d.along(ctx, p, now, id, true, moves) != nil {
			// What is saved goes beside what the new folder has.
			return
		}
		d.afresh(ctx, p)
	}
}

// afresh looks whether there is another folder with the name of one that went along. That one is out of the listing above now, and it would say that
// there is none. The next one has the new folder, and with that those who worked in the old one find what is in there too. Windows asks for a whole
// path at once, and never for the one above.
func (d *Drive) afresh(ctx context.Context, p string) {
	above, o := parent(p), d.out.Load()
	if _, kept := o.kept(ctx, above); kept || o != nil && o.unborn(above) {
		// That one is only here, and the server knows nothing of it.
		return
	}
	d.index.doubt(above)
	d.mu.Lock()
	// The listing that is here stays until there is an answer. Without a network it is all that there is to see.
	next := d.coming[above]
	if next == nil {
		next = d.start(above)
	}
	d.mu.Unlock()
	next.wanted.Store(true)
	soon, cancel := context.WithTimeout(ctx, enough)
	defer cancel()
	select {
	case <-next.done:
	case <-soon.Done():
	}
}

// onlySeen is lostFolder in a library from which nothing is saved. Only the windows go along there.
func (d *Drive) onlySeen(ctx context.Context, finder Finder, p, id string) error {
	now, err := d.whereabouts(ctx, finder, id, true)
	switch {
	case errors.Is(err, ErrNotFound):
		return ErrNotFound
	case err != nil, now == p:
		return errStill
	}
	from, to, id := d.highest(ctx, p, now, id)
	if d.goes(from, false) {
		// Another listing has said so already.
		return ErrNotFound
	}
	d.setOff(1, from, to)
	d.moved(from, to, movedFolder(to, id), true)
	go d.wentTo(from, to)
	return ErrNotFound
}

// movedFolder is what is known of a folder in its new place before that is listed.
func movedFolder(to, id string) Entry {
	return Entry{Name: path.Base(to), Folder: true, Modified: time.Now().UTC().Truncate(time.Second), ETag: `"{` + id + `},1"`}
}

// lostFile is lostFolder for a file that a listing does not have any more. Nothing is kept of one that is gone: the next version of it is a new
// file, and nobody has to do anything for that.
func (d *Drive) lostFile(ctx context.Context, p, id string, moves int) error {
	finder, can := d.remote.(Finder)
	if !can || id == "" {
		return ErrNotFound
	}
	now, err := d.whereabouts(ctx, finder, id, false)
	switch {
	case errors.Is(err, ErrNotFound):
		return ErrNotFound
	case err != nil, now == p:
		return errStill
	}
	from, to, id := d.highest(ctx, p, now, id)
	folder := from != p
	switch {
	case !d.fits(ctx, from, to):
		return ErrNotFound
	case d.along(ctx, from, to, id, folder, moves) != nil:
		return errStill
	}
	if folder {
		d.afresh(ctx, from)
	}
	return ErrNotFound
}

// missed looks for what programs here work with in a folder, and what a new listing of it does not have any more. It returns the listing with
// what is there after all.
func (d *Drive) missed(ctx context.Context, p string, entries []Entry, asked time.Time) []Entry {
	o := d.out.Load()
	if _, can := d.remote.(Finder); !can {
		return entries
	}
	there := make(map[string]bool, len(entries))
	// others are the folders that have the name of another one, with the number of that.
	others := map[string]string{}
	left := 0
	d.mu.Lock()
	before := d.last(p)
	for _, e := range entries {
		there[e.Name] = true
		id := guid(e.ETag)
		if o == nil || before == nil || id == "" || !e.Folder {
			continue
		}
		at, was := path.Join(p, e.Name), before.self
		if e.Name != itself {
			if was = guid(before.byName[e.Name].ETag); !before.byName[e.Name].Folder {
				continue
			}
			if inside := d.last(at); inside != nil && inside.self != "" {
				// Somebody has listed that one since, and all that is known there is about it.
				was = inside.self
			}
		}
		if was != "" && !strings.EqualFold(was, id) {
			others[at] = was
		}
	}
	if before != nil {
		for name, e := range before.byName {
			if e.Folder && !there[name] {
				left++
			}
		}
	}
	d.mu.Unlock()
	for _, at := range slices.Sorted(maps.Keys(others))[:min(len(others), mostMissed)] {
		d.replaced(ctx, at, others[at])
	}
	// step is the first name on the way from the folder to a path, and whether there are more.
	step := func(at string) (name string, more bool) {
		if at == p || !below(p, at) {
			return "", false
		}
		if p != "" {
			at = at[len(p)+1:]
		}
		name, _, more = strings.Cut(at, "/")
		return name, more
	}
	gone := map[string]bool{}
	inside := d.viewed(p)
	if left > 0 {
		inside = append(inside, d.stands(p)...)
	}
	for _, at := range inside {
		// The windows on it go along too, and those that show this folder are not told before that.
		if name, _ := step(at); name != "" && !there[name] {
			gone[name] = true
		}
	}
	ids, moves := map[string]string{}, 0
	if o != nil {
		moves = o.lacks(p, step, there, gone, ids, asked)
	}
	for _, name := range slices.Sorted(maps.Keys(gone))[:min(len(gone), mostMissed)] {
		var err error
		if at := path.Join(p, name); gone[name] {
			err = d.lostFolder(ctx, at)
		} else {
			err = d.lostFile(ctx, at, ids[name], moves)
		}
		if !errors.Is(err, errStill) {
			continue
		}
		d.mu.Lock()
		if f := d.last(p); f != nil {
			if e, was := f.byName[name]; was {
				// The listing can have it in another case.
				entries = append(slices.DeleteFunc(entries, func(o Entry) bool { return strings.EqualFold(o.Name, name) }), e)
			}
		}
		d.mu.Unlock()
	}
	return entries
}

// lacks adds what programs here work with and a listing does not have any more. gone says for each name whether that is a folder, and ids has the
// numbers of the files. asked is when the server was asked. It returns how many moves there were by then.
func (o *outbox) lacks(p string, step func(at string) (string, bool), there, gone map[string]bool, ids map[string]string, asked time.Time) (moves int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	moves = o.drive.trail.length()
	o.uses(func(at string) bool { name, _ := step(at); return name != "" && !there[name] }, func(at string, _ int, _ bool) {
		name, folder := step(at)
		gone[name] = gone[name] || folder
	})
	maps.DeleteFunc(gone, func(name string, folder bool) bool {
		at := path.Join(p, name)
		one := o.at(at)
		if o.aways[at] != nil {
			return true
		}
		if one != nil && (one.to == nil || one.to.now() == "" || one.rested() && !asked.After(one.settledAt)) {
			// It is only here, or was not there yet when the server was asked.
			return true
		}
		if folder {
			// Whoever looks for it knows its number.
			return false
		}
		if one != nil {
			ids[name] = guid(one.to.now())
		} else if v := lastSeen(present(o.views[at])); v != nil {
			ids[name] = guid(v.ETag)
		}
		return ids[name] == "" || o.ourselves(at, ids[name]) || !o.openWith(at).busy
	})
	return moves
}

// highest finds out whether something is elsewhere because a folder above it is, and returns the uppermost one for which that is so. All that is
// in there went the same way. When things can be saved only in a part of that in the new place, it is the uppermost one that can follow. If none can,
// it is the one that a person has to open there. id is the number of what is asked about, and number that of what is returned.
func (d *Drive) highest(ctx context.Context, p, now, id string) (from, to, number string) {
	asks, can := d.remote.(interface {
		Facts(ctx context.Context, p string, folder bool) (Facts, error)
	})
	a, b, same := strings.Split(p, "/"), strings.Split(now, "/"), 0
	for same < min(len(a), len(b))-1 && a[len(a)-1-same] == b[len(b)-1-same] {
		same++
	}
	o, found := d.out.Load(), false
	for ; can && same > 0; same-- {
		up, there := strings.Join(a[:len(a)-same], "/"), strings.Join(b[:len(b)-same], "/")
		numbers := d.numbersAt(up)
		if len(numbers) == 0 || below(up, there) || below(there, up) {
			continue
		}
		fits := o == nil || d.fits(ctx, up, there)
		if found && !fits {
			continue
		}
		// The names alone say too little: somebody can have taken the file out of one folder and put it into another one.
		is, err := asks.Facts(ctx, there, true)
		if err != nil || !slices.Contains(numbers, strings.ToLower(is.ID)) {
			continue
		}
		if fits {
			return up, there, is.ID
		}
		from, to, number, found = up, there, is.ID, true
	}
	if found && !d.fits(ctx, p, now) {
		return from, to, number
	}
	return p, now, id
}

// fits says whether what is known here can go where somebody else has moved a file or a folder. What was saved here would be stuck in a
// folder that is not open for changes, and a folder that is open stays the one that a person has named, until they name it where it is now.
func (o *outbox) fits(from, to string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	named := false
	for _, f := range o.open {
		if !below(from, f) {
			continue
		}
		now := to + f[len(from):]
		if named = slices.Contains(o.open, now) || Inside(o.open, now); !named {
			return false
		}
	}
	return named || o.may(from) != nil || o.may(to) == nil
}

// regains looks once more for the folders that are only here, because a person has opened others for changes. One of those can be where such a folder
// is now, and then all that was saved in it goes there. mu is held.
func (o *outbox) regains() {
	// Whoever is at it already starts from the beginning.
	close(o.lately)
	o.lately = make(chan struct{})
	finder, can := o.remote.(Finder)
	if !can {
		return
	}
	for _, w := range o.ways {
		if w.to == "" {
			o.until(w, func() error { return o.regain(finder, w) })
		}
	}
	for in := range o.in {
		if up := o.at(in); up == nil || !up.remade || up.to == nil || up.to.now() != "" || o.keepsNow(in) != nil {
			continue
		}
		// The drive has started again since something was saved there, and no program works in it any more.
		o.until(in, func() error {
			ctx, stop := context.WithTimeout(context.Background(), awaited)
			defer stop()
			var gone []string
			for {
				at, id := o.marked(in, gone...)
				if id == "" || !below(at, in) {
					return nil
				}
				if _, err := o.drive.whereabouts(ctx, finder, id, true); errors.Is(err, ErrNotFound) {
					// Somebody has deleted it, and the one above it can still be there.
					gone = append(gone, id)
					continue
				}
				err := o.sought(ctx, at, id, true)
				if errors.Is(err, errElsewhere) || errors.Is(err, errAgain) {
					return nil
				}
				return err
			}
		})
	}
}

// until does something in the background until it goes well, with a pause after each time that it does not. of is what it is for, and nobody does
// two of them for the same. It ends when nothing is open for changes any more. mu is held.
func (o *outbox) until(of any, do func() error) {
	if o.regaining[of] {
		return
	}
	o.regaining[of] = true
	go func() {
		wait := soonest
		for n := 1; ; n++ {
			o.mu.Lock()
			opened, may := o.lately, len(o.open) > 0
			o.mu.Unlock()
			var err error
			if may {
				err = do()
			}
			o.mu.Lock()
			if n >= mostRegains && !errors.Is(err, ErrOffline) {
				// What waits is not forgotten. It is looked for as seldom as anything else is tried that was refused.
				wait = stubborn
			}
			if o.lately == opened && err == nil {
				// After a sign-in, or when a person has the drive send what waits, somebody looks again.
				delete(o.regaining, of)
				o.mu.Unlock()
				return
			}
			o.mu.Unlock()
			pause := time.NewTimer(wait)
			select {
			case <-opened:
				// A person has opened another folder, and that can be the right one.
				wait, n = soonest, 0
			case <-pause.C:
				if wait != stubborn {
					wait = min(2*wait, latest)
				}
			}
			pause.Stop()
		}
	}()
}

// mostRegains is how often somebody looks one time soon after the other when that does not go well.
const mostRegains = 12

// marked returns a folder whose number is known because something was saved in it or below it, also before the drive started again: the one at a
// path, or the nearest one above it, or one below it. id is "" when there is none. Those in but do not count.
func (o *outbox) marked(p string, but ...string) (at, id string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	better := func(of string) bool {
		switch {
		case below(of, p):
			return id == "" || !below(at, p) || len(of) > len(at)
		case below(p, of):
			return id == "" || !below(at, p) && len(of) < len(at)
		}
		return false
	}
	for _, some := range o.in {
		for _, d := range some {
			d.mu.Lock()
			for _, n := range d.inside {
				if !slices.Contains(but, n.ID) && better(n.Of) {
					at, id = n.Of, n.ID
				}
			}
			d.mu.Unlock()
		}
	}
	return at, id
}

// traced asks where a folder is whose number nobody knows, by one that is marked, or by what programs have in hand below it. It returns "" when that
// says nothing about this one.
func (o *outbox) traced(ctx context.Context, finder Finder, p string) (string, error) {
	at, id := o.marked(p)
	if id == "" {
		return o.tracedByHands(ctx, finder, p)
	}
	is, err := o.drive.whereabouts(ctx, finder, id, true)
	switch {
	case errors.Is(err, ErrNotFound) || err == nil && at != p && below(at, p) && is == at:
		return "", nil
	case err != nil:
		return "", err
	}
	// What is saved there from now on is not marked by any listing.
	o.drive.wasAt(map[string]string{at: id})
	if below(at, p) {
		return is + p[len(at):], nil
	}
	if now, same := strings.CutSuffix(is, at[len(p):]); same {
		return now, nil
	}
	// It went out of this one.
	return "", nil
}

// tracedByHands asks for a few of the things that programs here work with in a folder. What has the same path below it as before went with it. If they
// are in different places, each of them went by itself, and that says nothing about the folder.
func (o *outbox) tracedByHands(ctx context.Context, finder Finder, p string) (string, error) {
	type one struct {
		at, id string
		folder bool
	}
	var some []one
	o.mu.Lock()
	for at := range o.inHands(p).folders {
		if id := o.drive.numberBefore(at); id != "" && at != p {
			some = append(some, one{at, id, true})
		}
	}
	files := map[string]bool{}
	o.uses(func(at string) bool { return at != p && below(p, at) }, func(at string, _ int, _ bool) { files[at] = true })
	for at := range files {
		if v := lastSeen(present(o.views[at])); v != nil && guid(v.ETag) != "" {
			some = append(some, one{at, guid(v.ETag), false})
		}
	}
	o.mu.Unlock()
	// A folder tells more than a file, and the nearest one the most.
	slices.SortFunc(some, func(a, b one) int {
		if a.folder != b.folder {
			if a.folder {
				return -1
			}
			return 1
		}
		return cmp.Or(len(a.at)-len(b.at), strings.Compare(a.at, b.at))
	})
	if len(some) == 0 {
		return "", nil
	}
	if _, err := o.remote.Stat(ctx, p); err == nil {
		// It is there after all.
		return p, nil
	} else if !errors.Is(err, ErrNotFound) {
		return "", err
	}
	at := ""
	for _, one := range some[:min(len(some), mostTraced)] {
		is, err := o.drive.whereabouts(ctx, finder, one.id, one.folder)
		if errors.Is(err, ErrNotFound) {
			continue
		} else if err != nil {
			return "", err
		}
		now, same := strings.CutSuffix(is, one.at[len(p):])
		if !same || now == "" || at != "" && now != at {
			return "", nil
		}
		at = now
	}
	return at, nil
}

// mostTraced is how many of them somebody asks for. Each is a request.
const mostTraced = 3

// regain takes what is kept of a folder that was nowhere to where that is now, if something can be saved there. An error means that nobody knows yet.
func (o *outbox) regain(finder Finder, w *way) error {
	ctx, stop := context.WithTimeout(context.Background(), awaited)
	defer stop()
	o.mu.Lock()
	from := w.from
	o.mu.Unlock()
	now, err := "", error(nil)
	if w.id != "" {
		now, err = o.drive.whereabouts(ctx, finder, w.id, true)
	} else {
		now, err = o.traced(ctx, finder, from)
	}
	if errors.Is(err, ErrNotFound) {
		return nil
	} else if err != nil {
		return err
	}
	if now == "" || now == from || !o.drive.fits(ctx, from, now) {
		return nil
	}
	o.mu.Lock()
	if !slices.Contains(o.ways, w) || w.from != from {
		// The programs in it are done, or a folder above it has another name.
		still := slices.Contains(o.ways, w)
		o.mu.Unlock()
		if still {
			return errAgain
		}
		return nil
	}
	// It is not gone any more, and nothing was done here.
	was := o.tombs[from]
	o.endWays(func(one *way) bool { return one == w })
	delete(o.tombs, from)
	moves := o.drive.trail.length()
	o.mu.Unlock()
	if err = o.drive.along(ctx, from, now, w.id, true, moves); err == nil {
		o.drive.afresh(ctx, from)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if err != nil {
		if o.addWay(w); was.folder {
			o.tombs[from] = was
		}
		return err
	}
	// What was refused where nothing is any more has a place again.
	o.needless()
	o.again()
	return nil
}

// along takes everything that is known here of a file or a folder to where somebody else has moved it, as if that had been done here. moves is
// how many moves there were when somebody found out.
func (d *Drive) along(ctx context.Context, from, to, id string, folder bool, moves int) error {
	if folder {
		if legs := d.ring(ctx, leg{from, to, id}); legs != nil {
			return d.goRound(ctx, legs, moves)
		}
	}
	o, until := d.out.Load(), time.Now().Add(awaited)
	o.mu.Lock()
	if err := o.clears(ctx, until, from, to); err != nil {
		o.mu.Unlock()
		return err
	}
	if d.trail.since(moves, from) {
		// Somebody else has found out as well, and was faster.
		o.mu.Unlock()
		return nil
	}
	busy := o.openWith(from).busy
	grip := o.hold(true, from, to)
	err := o.calmBelow(ctx, until, from, to)
	o.mu.Unlock()
	defer func() {
		o.mu.Lock()
		o.letGo(grip)
		o.mu.Unlock()
	}()
	if err != nil {
		return err
	}
	now, sure := movedFolder(to, id), true
	v := &voyage{note: note{From: from, To: to, Folder: folder, ID: strings.ToLower(id), At: time.Now()}, theirs: true}
	if !folder {
		if now, err = o.remote.Stat(ctx, to); err != nil {
			return err
		}
		d.mu.Lock()
		var was Entry
		if f := d.last(parent(from)); f != nil {
			was = f.byName[path.Base(from)]
		}
		d.mu.Unlock()
		// Whoever has given it another name can have saved it too. Then what is saved here goes beside it, as always.
		sure = was.ETag != "" && !was.Folder && alike(was, now)
		v.Tag, v.Size = was.ETag, was.Size
	}
	if folder {
		// Before anybody can find out from a listing.
		d.setOff(1, from, to)
	}
	o.mu.Lock()
	// A program can have begun to save something there since then. That would be hidden by what comes there, and lost.
	if err = o.calmBelow(ctx, until, from, to); err != nil {
		o.mu.Unlock()
		if folder {
			d.setOff(-1, from, to)
		}
		return err
	}
	if folder {
		o.dropRemade(from)
	}
	drafts := o.relocates(v, now, sure)
	o.mu.Unlock()
	o.meet(to)
	d.moved(from, to, now, sure)
	o.looksInto()
	how := "moved"
	if parent(from) == parent(to) {
		how = "renamed"
	}
	o.tell("%s is now %s, because it was %s on SharePoint", from, to, how)
	o.mu.Lock()
	asked := o.toldAway[from] == to
	o.mu.Unlock()
	if busy && !asked {
		// Otherwise a person has heard where it is, and has opened that place.
		o.trouble(Trouble{Path: from, To: to})
	}
	for _, one := range drafts {
		one.io.Lock()
		if err := one.note(); err != nil {
			o.tell("%s could not be written down again: %v", one.entry().Name, err)
		}
		one.io.Unlock()
	}
	if folder {
		go d.wentTo(from, to)
	}
	return nil
}

// wentTo passes on that somebody else has moved a folder, and has the windows left that nobody could take along.
func (d *Drive) wentTo(from, to string) {
	if d.Went != nil {
		d.Went(from, to)
	}
	d.setOff(-1, from, to)
	for _, at := range d.viewed(from) {
		d.tell(at, true)
	}
	// What the windows above have not heard by this is news for them.
	d.tell(parent(from), false)
	d.tell(parent(to), false)
}

// meet has those who have a file open since it had its old path be one with those who have found it under the new one.
func (o *outbox) meet(to string) {
	var all []*File
	o.mu.Lock()
	for number, files := range o.files {
		for f := range files {
			if s := f.here(); below(to, s.path) && o.drive.number(s.path, s.entry) != number {
				all = append(all, f)
			}
		}
	}
	o.mu.Unlock()
	for _, f := range all {
		f.mu.Lock()
		o.mu.Lock()
		if was := f.number; o.files[was][f] {
			if delete(o.files[was], f); len(o.files[was]) == 0 {
				delete(o.files, was)
			}
			s := f.here()
			f.number = o.drive.number(s.path, s.entry)
			if o.files[f.number] == nil {
				o.files[f.number] = map[*File]bool{}
			}
			o.files[f.number][f] = true
		}
		one := o.numbers[f.number]
		if one != nil && f.draft == nil && !f.plain {
			delete(o.files[f.number], f)
			f.join(one)
		}
		o.mu.Unlock()
		f.mu.Unlock()
	}
}

// since says whether something was moved away from a path, or a folder above it was, after so many other moves.
func (t *trail) since(moves int, from string) bool {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return slices.ContainsFunc(t.all[min(moves, len(t.all)):], func(r relocation) bool { return below(r.from, from) })
}

// quietBelow waits until nothing below a path is on its way to the server or about to be changed, and returns whether that took any time. mu is held, and
// free meanwhile.
func (o *outbox) quietBelow(ctx context.Context, until time.Time, from string) (waited bool, err error) {
	var on <-chan struct{}
	for _, s := range o.starting {
		if below(from, s.path) {
			on = s.done
		}
	}
	for in, some := range o.in {
		for _, d := range some {
			if (below(from, in) || d.path == from) && (d.going || d.to != nil && d.to.busy) {
				on = o.moved
			}
		}
	}
	if on != nil {
		return true, o.pause(ctx, until, on, errUnsent)
	}
	for p, a := range o.aways {
		if below(from, p) && (a.backup || a.verdict != nil) {
			// Somebody finds out at this moment what becomes of it, under the path that it has.
			return false, errJudged
		}
	}
	return false, nil
}

// dropRemade forgets folders that were to be made again for what waits in them. At the new place they are there, with all that is in them, and would look
// empty. mu is held.
func (o *outbox) dropRemade(from string) {
	for in, some := range o.in {
		for _, one := range some {
			if below(from, in) && one.remade && one.to != nil && one.to.now() == "" {
				o.drop(one)
			}
		}
	}
}

// leg is one folder that somebody else has moved, with its number.
type leg struct{ from, to, id string }

// ring returns the folders that have got the names of each other while something waits in each of them, beginning with this one, or nil. None of them
// could go first, because what waits in the next one is in its way.
func (d *Drive) ring(ctx context.Context, first leg) []leg {
	o, all := d.out.Load(), []leg{first}
	finder, can := o.remote.(Finder)
	if !can {
		return nil
	}
	for len(all) < mostInARing {
		last := all[len(all)-1]
		o.mu.Lock()
		id := o.waitsFrom(last.to, last.id)
		o.mu.Unlock()
		if id == "" {
			// That place is free, or it will be without any help.
			return nil
		}
		now, err := d.whereabouts(ctx, finder, id, true)
		if err != nil || now == last.to || !o.fits(last.to, now) {
			return nil
		}
		if all = append(all, leg{last.to, now, id}); now == first.from {
			return all
		}
	}
	return nil
}

// waitsFrom returns the number of another folder than this one if something waits at a path that was saved in that other one, or "". mu is held.
func (o *outbox) waitsFrom(p, but string) string {
	for in, some := range o.in {
		if !below(p, in) {
			continue
		}
		for _, d := range some {
			if d.to == nil || d.rested() {
				continue
			}
			if id := d.insideOf(p); id != "" && !strings.EqualFold(id, but) {
				return id
			}
		}
	}
	return ""
}

// goRound is along for all folders of a ring at once. What is known here does what the server did: one goes to a place that nobody else has, the others
// follow one after the other, and that one comes last. Windows stay, because each of the paths is still that of a folder.
func (d *Drive) goRound(ctx context.Context, legs []leg, moves int) error {
	o, until := d.out.Load(), time.Now().Add(awaited)
	var paths []string
	for _, l := range legs {
		paths = append(paths, l.from)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if err := o.clears(ctx, until, paths...); err != nil {
		return err
	}
	if slices.ContainsFunc(paths, func(p string) bool { return d.trail.since(moves, p) }) {
		// Somebody else has found out as well, and was faster.
		return nil
	}
	busy := map[string]bool{}
	for _, p := range paths {
		busy[p] = o.openWith(p).busy
	}
	grip := o.hold(true, paths...)
	defer func() { o.letGo(grip) }()
	for i := 0; i < len(paths); i++ {
		waited, err := o.quietBelow(ctx, until, paths[i])
		if err != nil {
			return err
		} else if waited {
			// Meanwhile something can have begun in one of the others.
			i = -1
		}
	}
	for _, l := range legs {
		for in, some := range o.in {
			for _, one := range some {
				if id := one.insideOf(l.from); below(l.from, in) && one.to != nil && !one.rested() && id != "" && !strings.EqualFold(id, l.id) {
					// This one does not go along. It was saved after the names had changed and is where it belongs, or it is from a third folder. What
					// comes here can have the same name, and would take its place. So it goes out first.
					return errUnsent
				}
			}
		}
	}
	// No name on SharePoint has this in it.
	aside := "\x00/" + legs[0].id
	steps := []leg{{legs[0].from, aside, legs[0].id}}
	for i := len(legs) - 1; i > 0; i-- {
		steps = append(steps, legs[i])
	}
	steps = append(steps, leg{aside, legs[0].to, legs[0].id})
	var drafts []*draft
	for _, l := range steps {
		o.dropRemade(l.from)
		v := &voyage{note: note{From: l.from, To: l.to, Folder: true, ID: strings.ToLower(l.id), At: time.Now()}, theirs: true}
		for _, one := range o.relocates(v, movedFolder(l.to, l.id), true) {
			if !slices.Contains(drafts, one) {
				drafts = append(drafts, one)
			}
		}
	}
	// Nothing leads to that place any more.
	delete(o.tombs, aside)
	o.endWays(func(w *way) bool { return below(aside, w.from) })
	// What programs have read is known in the new place too, and for this one every listing of the library would ask the server.
	maps.DeleteFunc(o.views, func(p string, _ []*view) bool { return below(aside, p) })
	o.mu.Unlock()
	for _, l := range steps {
		d.moved(l.from, l.to, movedFolder(l.to, l.id), true)
	}
	d.mu.Lock()
	maps.DeleteFunc(d.goneNumbers, func(p, _ string) bool { return below(aside, p) })
	d.mu.Unlock()
	for _, l := range legs {
		o.meet(l.to)
	}
	o.looksInto()
	for _, one := range drafts {
		one.io.Lock()
		if err := one.note(); err != nil {
			o.tell("%s could not be written down again: %v", one.entry().Name, err)
		}
		one.io.Unlock()
	}
	for _, l := range legs {
		o.tell("%s is now %s, because they have traded names on SharePoint", l.from, l.to)
		if busy[l.from] {
			o.trouble(Trouble{Path: l.from, To: l.to})
		}
		for _, at := range append(d.viewed(l.from), parent(l.from)) {
			d.tell(at, false)
		}
	}
	for _, l := range legs[1:] {
		go d.afresh(Unattended(context.Background()), l.from)
	}
	o.mu.Lock()
	return nil
}

// calmBelow waits until nothing below a path is on its way to the server or about to be changed, and the other place has room for all of it. mu
// is held, and free meanwhile.
func (o *outbox) calmBelow(ctx context.Context, until time.Time, from, to string) error {
	for {
		if waited, err := o.quietBelow(ctx, until, from); err != nil {
			return err
		} else if waited {
			continue
		}
		if o.waitIn(to, from) {
			return errUnsent
		}
		if d := o.at(to); d != nil && o.at(from) != nil {
			// Somebody here has found it under its new name already.
			if d.to == nil || !d.rested() {
				return errUnsent
			}
			o.take(d)
			if d.users == 0 {
				o.bury(d)
			}
		}
		return nil
	}
}

// goesOn returns the ways for the programs that work with something which somebody else is about to have moved. mu is held.
func (o *outbox) goesOn(v *voyage) (all []*way) {
	h := o.inHands(v.From)
	if !v.Folder {
		h = o.openWith(v.From)
	}
	goes := func(from string, programs map[int]bool, unknown bool) {
		if len(programs) > 0 || unknown {
			all = append(all, &way{from: from, to: v.To, id: v.ID, folder: v.Folder, programs: programs, unknown: unknown})
		}
	}
	goes(v.From, maps.Clone(h.programs), h.unknown)
	for _, w := range o.ways {
		if w.to == "" || w.to == v.From || !below(w.to, v.From) {
			continue
		}
		// It is in a folder that they know under an older name, and that is how they ask for it.
		from, programs := w.from+v.From[len(w.to):], map[int]bool{}
		for program := range h.programs {
			if o.leadsTo(program, from) == v.From {
				programs[program] = true
			}
		}
		if !strings.EqualFold(from, v.To) {
			goes(from, programs, h.unknown && w.unknown)
		}
	}
	return all
}

func (o *outbox) addWay(w *way) {
	w.at, w.used, w.looked = time.Now(), time.Now(), time.Now()
	if len(o.ways) >= mostWays {
		o.ways = slices.Delete(o.ways, 0, 1)
	}
	o.ways = append(o.ways, w)
	o.onWays.Store(int32(len(o.ways)))
}

// endWays forgets those that lead nowhere any more. mu is held.
func (o *outbox) endWays(over func(*way) bool) {
	o.ways = slices.DeleteFunc(o.ways, over)
	o.onWays.Store(int32(len(o.ways)))
}

// newAt notes that something new has a path here, which may be an old one of something else. mu is held.
func (o *outbox) newAt(p string) {
	if len(o.ways) == 0 {
		return
	}
	o.endWays(func(w *way) bool { return o.givesUp(w, p) })
}

// listedAgain notes that the server has something in a folder that was gone from there. asked is when it was asked for that. The same thing in
// a listing of about the same time means only that this listing is behind.
func (o *outbox) listedAgain(p string, all map[string]Entry, asked time.Time) {
	if o == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	maps.DeleteFunc(o.tombs, func(at string, t tomb) bool {
		e, there := all[path.Base(at)]
		if parent(at) != p || !there || e.Folder != t.folder {
			return false
		}
		// Whatever becomes of this one was not done here. Another file says nothing: an older listing can still have the one that is gone.
		if t.another(guid(e.ETag)) {
			return t.folder
		}
		return asked.Sub(t.at) > buried
	})
	in := strings.ToLower(p)
	o.endWays(func(w *way) bool {
		if w.others[in] {
			o.holding(w)
			for name := range all {
				o.misses(w, path.Join(p, name))
			}
			return w.done()
		}
		e, there := all[path.Base(w.from)]
		if parent(w.from) != p || !there || len(w.others) > 0 {
			return false
		}
		switch id := guid(e.ETag); {
		case (id == "" || w.id == "" || strings.EqualFold(id, w.id)) && asked.Sub(w.at) <= buried:
			// Nobody knows whether this is another one, or this listing is behind.
			return false
		case w.to == "":
			for at := range w.folders {
				go o.drive.tell(at, false)
			}
			return true
		}
		// It is back, or another one has its name. What programs have in hand is known where it was in between, and it can be elsewhere still.
		return o.givesUp(w, w.from)
	})
}

// looksInto lists the folders that have got an old path of others, to know what they have in the place of what programs have in hand.
func (o *outbox) looksInto() {
	if o == nil || o.onWays.Load() == 0 {
		return
	}
	var all []string
	o.mu.Lock()
	for _, w := range o.ways {
		all, w.unlisted = append(all, w.unlisted...), nil
	}
	o.mu.Unlock()
	for _, p := range all {
		go func() {
			if f, err := o.drive.folder(context.Background(), p, fresh); err == nil {
				// It can have been listed before anybody knew that this one is another.
				o.listedAgain(p, f.byName, f.asked)
				o.looksInto()
			}
		}()
	}
}

// restWays forgets the ways that no program goes any more. mu is held.
func (o *outbox) restWays() {
	if len(o.ways) == 0 || time.Since(o.waysAt) < checkWays {
		return
	}
	o.waysAt = time.Now()
	o.endWays(func(w *way) bool {
		if w.beside && o.at(w.to) == nil {
			return true
		}
		at := w.to
		if at == "" {
			at = w.from
		}
		h := o.inHands(at)
		if !w.folder {
			h = o.openWith(at)
		}
		if h.busy {
			w.used = time.Now()
		} else if w.stays {
			w.stays = false
			go o.drive.tell(w.from, true)
		}
		idle := time.Since(w.used)
		maps.DeleteFunc(w.programs, func(program int, _ bool) bool {
			// A file manager is there all the time, and somebody can give it something new for the old path.
			return !o.runs(program) || o.browses(program) && idle > aside
		})
		return idle > knownFor || len(w.programs) == 0 && !(w.unknown && idle < aside)
	})
}

// keepFolder leaves a folder that somebody else has deleted to the programs that work in it. Without it, Word can neither save its document nor say
// why, and the person has to find another place for it. why is what the person hears about it.
func (d *Drive) keepFolder(ctx context.Context, p string, why Trouble) {
	o := d.out.Load()
	o.mu.Lock()
	may, h := o.may(path.Join(p, "x")) == nil, o.inHands(p)
	o.mu.Unlock()
	if !may || len(h.programs) == 0 && !h.unknown {
		return
	}
	// Those above it that are gone too belong to it. Many systems go through all of them.
	top := p
	for up := parent(p); up != ""; up = parent(up) {
		if _, err := o.remote.Stat(ctx, up); !errors.Is(err, ErrNotFound) {
			break
		}
		top = up
	}
	id := d.numberOf(top)
	o.mu.Lock()
	if o.ourselves(top, id) {
		o.mu.Unlock()
		return
	}
	h = o.inHands(top)
	for dir := p; dir != top; dir = parent(dir) {
		h.folders[dir] = true
	}
	h.folders[top] = true
	folders := maps.Clone(h.folders)
	var gone []*draft
	for in, some := range o.in {
		for _, d := range some {
			if (below(top, in) || d.path == top) && d.to != nil && d.rested() {
				gone = append(gone, d)
			}
		}
	}
	for _, d := range gone {
		// The server had it, and it went with the folder.
		o.take(d)
		if d.users == 0 {
			o.bury(d)
		}
	}
	o.addWay(&way{from: top, id: id, folder: true, folders: h.folders, programs: h.programs, unknown: h.unknown, stays: h.busy})
	o.tombs[top] = tomb{guid: strings.ToLower(id), folder: true, at: time.Now()}
	// Nothing from here makes the folder again that a person has opened for changes, because that would be outside of it.
	why.Stuck = slices.ContainsFunc(o.open, func(f string) bool { return below(top, f) })
	o.mu.Unlock()
	if why.Stuck && why.To != "" {
		why.Opened = o.openedAt(why.Path, why.To)
	}
	if why.Gone {
		why.Path = top
		o.tell("%s was deleted on SharePoint. It is here until the programs that work in it are done", top)
	} else {
		o.tell("%s is now %s, where nothing can be saved from here. The old one is here until the programs that work in it are done", why.Path, why.To)
	}
	switch {
	case !h.busy:
	case why.Opened != "":
		o.mu.Lock()
		o.isElsewhere(why)
		o.mu.Unlock()
	default:
		o.trouble(why)
	}
	d.remembers(folders)
	d.unlist(top, true)
	// Windows on what is kept see only what is from here now, and all others are left.
	for _, at := range d.viewed(top) {
		d.tell(at, !h.busy || !h.folders[at])
	}
}

// sought finds out whether what a file from here belongs to is somewhere else now, and has everything that is known here follow it there. It
// returns nil when it is nowhere, or where nothing can be saved from here.
func (o *outbox) sought(ctx context.Context, p, id string, folder bool) error {
	finder, can := o.remote.(Finder)
	o.mu.Lock()
	t, ours := o.tombs[p]
	// Another folder can have had the name after this one, and that is the one which a program here has moved or deleted.
	ours = ours && (folder && t.folder && !t.another(id) || !folder && t.guid == id)
	moves := o.drive.trail.length()
	o.mu.Unlock()
	if id == "" || !can || ours {
		return nil
	}
	now, err := o.drive.whereabouts(ctx, finder, id, folder)
	switch {
	case errors.Is(err, ErrNotFound):
		return nil
	case err != nil:
		return err
	case now == p:
		return errAgain
	}
	from, to, id := o.drive.highest(ctx, p, now, id)
	if !o.drive.fits(ctx, from, to) {
		return nil
	}
	folder = folder || from != p
	// That waits until everything on its way there has its answer, and so does this one.
	go func() {
		late, stop := context.WithTimeout(context.Background(), awaited)
		defer stop()
		err := o.drive.along(late, from, to, id, folder, moves)
		if err == nil && folder {
			o.drive.afresh(late, from)
		}
		o.mu.Lock()
		defer o.mu.Unlock()
		if o.needless(); err != nil {
			o.staysBehind(from, to, id, err)
			// Somebody can wait for everything to go out, and this does not.
			o.stir()
			return
		}
		delete(o.behindOf, from)
		// What was refused where nothing is any more has a place again.
		o.again()
	}()
	return errElsewhere
}

// laggard is a folder that somebody else has moved, and that could not go along yet.
type laggard struct {
	id, to, why string
	// full is when something waits in the new place that is from another folder. It can need a person before it goes.
	full bool
	// tried is when somebody has tried it last, next when somebody does so again, and times how often that was in vain.
	tried, next time.Time
	times       int
}

// staysBehind notes that. Everything that waits in there would ask for it again and again. mu is held.
func (o *outbox) staysBehind(from, to, id string, err error) {
	if o.behindOf == nil {
		o.behindOf = map[string]laggard{}
	}
	l := o.behindOf[from]
	if l.id != id || l.why != err.Error() {
		o.tell("%s is now %s on SharePoint, and what is here could not follow it yet: %v", from, to, err)
	}
	if l.id != id || l.to != to {
		l.times = 0
	}
	l.id, l.to, l.why, l.full = id, to, err.Error(), errors.Is(err, errUnsent)
	l.tried = time.Now()
	l.next = l.tried.Add(min(time.Second<<min(l.times, 10), occupied))
	l.times++
	o.behindOf[from] = l
}

// isBehind says whether something waits for its folder, and nobody has to ask about that at the moment.
func (o *outbox) isBehind(d *draft, p string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	for from, l := range o.behindOf {
		if id := d.insideOf(from); below(from, p) && time.Now().Before(l.next) && (id == "" || strings.EqualFold(id, l.id)) {
			return true
		}
	}
	return false
}

// stuckBehind returns the folders that could not go along a few times, which takes some seconds, because something from another folder waits in the new
// place. What waits there can need a person, and only that one says so. mu is held.
func (o *outbox) stuckBehind() map[string]laggard {
	stuck := map[string]laggard{}
	for from, l := range o.behindOf {
		if !l.full || l.times <= 2 || time.Since(l.tried) > 3*occupied {
			// It can have gone along in another way, or has its old name again. As long as it is stuck somebody tries it every half minute.
			continue
		}
		for in, some := range o.in {
			if !below(l.to, in) {
				continue
			}
			for _, d := range some {
				if d.to != nil && !d.rested() {
					stuck[from] = l
				}
			}
		}
	}
	return stuck
}

// behindWhat says in words why something cannot follow its folder, if that is one of those, or returns "".
func (o *outbox) behindWhat(stuck map[string]laggard, d *draft, p string) string {
	for from, l := range stuck {
		// The folder itself can be a new one with that name.
		if id := d.insideOf(from); p != from && below(from, p) && (id == "" || strings.EqualFold(id, l.id)) {
			return "the folder is " + path.Join(o.drive.Name, l.to+parent(p)[len(from):]) + " now, and what waits there has to go first"
		}
	}
	return ""
}

// goesAfter finds out whether a new file is the next version of one that its program has read, and that somebody else has given another name
// since. To the program it looks as if it was gone.
func (o *outbox) goesAfter(ctx context.Context, j job) error {
	j.to.mu.Lock()
	was, of, new := j.to.after, j.to.afterOf, j.to.tag == ""
	if !new {
		j.to.after = Entry{}
	}
	// Otherwise it stays until there is an answer: somebody who has read this version can save meanwhile.
	j.to.mu.Unlock()
	id := guid(was.ETag)
	finder, can := o.remote.(Finder)
	if id == "" || !new || !can {
		return nil
	}
	again := func() {
		j.to.mu.Lock()
		defer j.to.mu.Unlock()
		j.to.after, j.to.afterOf = was, of
	}
	now, err := o.drive.whereabouts(ctx, finder, id, false)
	switch {
	case errors.Is(err, ErrNotFound):
		// Somebody can take it out of the bin before this one is on the server.
		again()
		return nil
	case err != nil:
		again()
		return err
	case now != j.path && !o.drive.fits(ctx, j.path, now):
		// It goes out as a new file. If there is no folder for it any more it cannot, before a person opens the one where that is now, and it is
		// the next version then.
		again()
		return nil
	}
	j.to.mu.Lock()
	j.to.tag, j.to.was, j.to.of, j.to.after = was.ETag, was, of, Entry{}
	j.to.mu.Unlock()
	if now == j.path {
		return nil
	}
	return o.sought(ctx, j.path, id, false)
}

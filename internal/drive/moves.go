package drive

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kanggu12/spoondrive/internal/place"
	"github.com/kanggu12/spoondrive/internal/system"
)

// spot is where an open file is, and which version it is. moves is how many moves that takes account of.
type spot struct {
	path  string
	entry Entry
	moves int
}

// relocation is a move that was made. was and now are the version of a file before and after it, if they are the same but for the
// tag, and otherwise nothing. theirs is whether somebody else has made it, and programs here know only the old path.
type relocation struct {
	from, to string
	was, now Entry
	theirs   bool
}

// trail are all moves since the start, in their order. Whoever has a file open finds by them where it is now.
type trail struct {
	n atomic.Int64

	mu  sync.RWMutex
	all []relocation
}

func (t *trail) length() int { return int(t.n.Load()) }

func (t *trail) add(r relocation) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.all = append(t.all, r)
	t.n.Store(int64(len(t.all)))
}

// here returns where the file is now, and which version it is.
func (f *File) here() *spot {
	s := f.at.Load()
	t := &f.drive.trail
	if s.moves == t.length() {
		return s
	}
	t.mu.RLock()
	next := *s
	for _, r := range t.all[s.moves:] {
		if !below(r.from, next.path) {
			continue
		}
		next.path = r.to + strings.TrimPrefix(next.path, r.from)
		if r.was.ETag != "" && next.entry.draft == nil && alike(r.was, next.entry) && (next.entry.ETag == "" || next.entry.ETag == r.was.ETag) {
			f.seen.moved(r.was.ETag, r.now.ETag)
			next.entry = r.now
		}
	}
	next.moves = len(t.all)
	t.mu.RUnlock()
	// If this fails, another one has done the same.
	f.at.CompareAndSwap(s, &next)
	return f.at.Load()
}

// before returns the path at which the file was when it was opened, if somebody else has moved it since then.
func (f *File) before() string {
	s, t := f.first, &f.drive.trail
	if s == nil || s.moves == t.length() {
		return ""
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	for _, r := range t.all[s.moves:] {
		if below(r.from, s.path) {
			if !r.theirs {
				return ""
			}
			return s.path
		}
	}
	return ""
}

// elsewhere says whether a part of the file could not be read only because the file is somewhere else than at was, and waits for it
// to arrive there.
func (f *File) elsewhere(ctx context.Context, was *spot, why error) bool {
	if !errors.Is(why, ErrNotFound) && !errors.Is(why, ErrChanged) {
		return false
	}
	if o := f.drive.out.Load(); o != nil {
		o.mu.Lock()
		h := o.movingAt(was.path)
		o.mu.Unlock()
		if h != nil {
			late := time.NewTimer(awaited)
			defer late.Stop()
			select {
			case <-h.over:
			case <-late.C:
				return false
			case <-ctx.Done():
				return false
			}
		}
	}
	return f.here() != was
}

// note is what the disk has of a move from before it is asked for until its end is known. It serves to find out what became of it, and
// nothing is ever moved because of one.
type note struct {
	From, To string
	Folder   bool   `json:",omitempty"`
	ID       string // The number of what is moved.
	Tag      string `json:",omitempty"`
	Label    string `json:",omitempty"`
	Size     int64  `json:",omitempty"`
	At       time.Time
}

// voyage is a move whose end is not known yet. The lock of the outbox guards what is below key.
type voyage struct {
	note
	key string

	grip *grip
	over chan struct{}
	err  error
	// backup is set when a program has given a file the name of a backup.
	backup *absent
	// watched is whether somebody finds out about it.
	watched bool
	// theirs is whether somebody else has moved it. Programs that work with it know only the old path then.
	theirs bool
	// broke is when the connection broke off on which the answer was to come, or nothing after a restart.
	broke time.Time
}

// errStayed is said of a move that did not take place.
var errStayed = errors.New("SharePoint did not move it")

const (
	// arrives is how long a request may still come to something after nobody answered it. A large folder takes the server longer, and
	// arrivesAll is for those.
	arrives    = 2 * time.Minute
	arrivesAll = 5 * time.Minute
	// puzzled is after how long a person hears that nobody knows what became of a move.
	puzzled = 10 * time.Minute
	// rarely is how often somebody asks then.
	rarely = 30 * time.Second
	// sails is the end of the names of the notes.
	sails = ".moving"
)

// renames says whether only the letters of the name are other ones, large or small. Both names are the same place then.
func (n note) renames() bool { return strings.EqualFold(n.From, n.To) }

// transfer moves something on the server that has the name to itself, and all that is known of it here. With a backup it is what a
// program gave such a name, and it waits as long as that takes.
func (o *outbox) transfer(ctx context.Context, until time.Time, from, to string, have Entry, backup *absent) error {
	if below(from, to) && !strings.EqualFold(from, to) {
		return ErrStays
	}
	// What it goes into has to be there.
	if err := o.push(ctx, until, func(d *draft) bool { return d.to != nil && d.folder && d.path != to && below(d.path, to) }, nil); err != nil {
		return err
	}
	v := &voyage{note: note{From: from, To: to, Folder: have.Folder}, backup: backup, over: make(chan struct{})}
	for v.grip == nil {
		// What was saved here goes first, so that it is in the history under both names.
		if err := o.push(ctx, until, func(d *draft) bool { return d.to != nil && below(from, d.path) }, nil); err != nil {
			return err
		}
		if err := o.embark(ctx, until, v, have); err != nil {
			return err
		}
	}
	err := o.sail(ctx, v, have)
	if !errors.Is(err, ErrUnsure) {
		o.land(ctx, v, err)
		if !v.Folder && errors.Is(err, ErrLocked) {
			err = o.whose(ctx, from, err, 1)
		}
		return err
	}
	o.mu.Lock()
	o.voyages[v], v.broke = true, time.Now()
	o.watch(v)
	defer o.mu.Unlock()
	if backup != nil {
		until = time.Now().Add(entombed)
	}
	if err := o.pause(ctx, until, v.over, errMoving); err != nil {
		return err
	}
	return v.err
}

// embark holds both places once nothing happens there any more. Without an error and without a grip, there is something to send first.
func (o *outbox) embark(ctx context.Context, until time.Time, v *voyage, have Entry) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if err := o.clears(ctx, until, v.From, v.To); err != nil {
		return err
	}
	if err := o.mayTake(v.From); err != nil {
		return err
	}
	if err := o.may(v.To); err != nil {
		return err
	}
	if v.backup != nil && o.aways[v.From] != v.backup || v.backup == nil && (o.at(v.From) != have.draft || o.at(v.To) != nil || o.aways[v.To] != nil) {
		return errAgain
	}
	for _, s := range o.starting {
		if below(v.From, s.path) {
			return errWriting
		}
	}
	if o.waitIn(v.To, v.From) {
		return errUnsent
	}
	for p, a := range o.aways {
		if a == v.backup || !below(v.From, p) {
			continue
		}
		switch {
		case a.backup:
			// A person gave it that name, and that need not wait for a minute.
			a.at = time.Time{}
			o.stir()
			return o.pause(ctx, until, o.moved, errMoving)
		case a.verdict != nil:
			return errJudged
		}
	}
	for in, some := range o.in {
		for _, d := range some {
			if !below(v.From, in) && d.path != v.From || d.to == nil {
				continue
			}
			d.mu.Lock()
			settled := d.settled
			d.mu.Unlock()
			if d.to.busy || d.going {
				return o.pause(ctx, until, o.moved, errUnsent)
			}
			if !settled {
				return nil
			}
		}
	}
	v.grip = o.hold(true, v.From, v.To)
	return nil
}

// waitIn says whether something waits here that was saved in a folder which is not there. Somebody else has deleted that, or it goes to
// the server soon. What the server had already went with the folder, and is not known here any more after this. What never goes there
// keeps nobody waiting: it is in the folder that gets this name, which is from now. mu is held.
func (o *outbox) waitIn(p, from string) bool {
	for at := range o.aways {
		if below(p, at) {
			// Something in it waits for its new version or its new name, and the file of the other folder would be hidden meanwhile.
			return true
		}
	}
	var gone []*draft
	for in, some := range o.in {
		if !below(p, in) {
			continue
		}
		for _, d := range some {
			if d.to != nil && !d.rested() {
				return true
			}
			// A folder that somebody else has moved can have been in use here under both names.
			other := o.at(from + d.path[len(p):])
			switch {
			case d.to != nil:
				gone = append(gone, d)
			case other == nil:
			case theirs(d.path, d.origin), d.users > 0 && other.users > 0:
				// Both have something of a person under this name, or a program is at each of them.
				return true
			case d.users > 0 || other.users == 0 && other.entry().Modified.Before(d.entry().Modified):
				// A program is at this one, and gives it the name of a document next. The other is what was left of another time.
				gone = append(gone, other)
			default:
				gone = append(gone, d)
			}
		}
	}
	for _, d := range gone {
		o.take(d)
		if d.users == 0 {
			o.bury(d)
		}
	}
	return false
}

// sail has the server move it, and writes down before that what is about to happen.
func (o *outbox) sail(ctx context.Context, v *voyage, have Entry) (err error) {
	is, err := o.remover.Facts(ctx, v.From, v.Folder)
	if err != nil {
		return err
	}
	v.ID, v.Tag, v.Label, v.Size, v.At = is.ID, is.Tag, is.Label, is.Size, time.Now()
	if v.Folder && o.drive.isAnother(v.From, is.ID) {
		return errAnother
	}
	if tag := have.ETag; !v.Folder {
		if v.backup != nil {
			tag = v.backup.to.now()
		} else if have.draft != nil {
			tag = have.draft.to.now()
		}
		if tag != "" && tag != outdated && guid(tag) != strings.ToLower(is.ID) {
			// Another file has the name by now.
			return errNewer
		}
	}
	o.mu.Lock()
	o.last++
	v.key = strconv.FormatInt(v.At.UnixNano(), 16) + "-" + strconv.Itoa(o.last) + sails
	out := !Inside(o.deleting, v.To)
	o.mu.Unlock()
	if out {
		// Nobody can move it back from there, and so it counts like something that was deleted.
		if err := o.brake(v.From); err != nil {
			return err
		}
		defer func() { o.spared(err) }()
	}
	data, err := json.Marshal(v.note)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(o.dir, 0o700); err != nil {
		return err
	}
	if err := place.Write(o.file(v.key), data); err != nil {
		return err
	}
	if v.Folder {
		return o.remover.MoveFolder(ctx, v.From, v.To)
	}
	return o.remover.MoveFile(ctx, v.From, v.To)
}

// land notes how a move ended, and lets go of both places.
func (o *outbox) land(ctx context.Context, v *voyage, err error) {
	var drafts []*draft
	if err == nil {
		// Whoever asked may be gone, and what is known here has to be right all the same.
		ctx, stop := context.WithTimeout(context.WithoutCancel(ctx), awaited)
		now, sure := o.landed(ctx, v)
		stop()
		drafts = o.relocate(v, now, sure)
		o.drive.moved(v.From, v.To, now, sure)
		o.looksInto()
		o.tell("%s is now %s%s", v.From, v.To, called(ctx))
	} else if v.key != "" {
		o.drive.forget(v.From)
		o.drive.forget(v.To)
	}
	for _, d := range drafts {
		d.io.Lock()
		if err := d.note(); err != nil {
			o.tell("%s could not be written down again: %v", d.entry().Name, err)
		}
		d.io.Unlock()
	}
	if v.key != "" {
		_ = system.Remove(o.file(v.key))
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	delete(o.voyages, v)
	v.err = err
	close(v.over)
	if v.grip != nil {
		o.letGo(v.grip)
	}
}

// landed asks how the server has a file after it was moved. sure is whether that is the same version as before: another folder gives
// it another tag and another time, and somebody else can have saved it in the same moment.
func (o *outbox) landed(ctx context.Context, v *voyage) (now Entry, sure bool) {
	if v.Folder {
		return Entry{Name: path.Base(v.To), Folder: true, Modified: time.Now().UTC().Truncate(time.Second)}, true
	}
	now, err := o.remote.Stat(ctx, v.To)
	if err != nil {
		return Entry{Name: path.Base(v.To), Size: v.Size, Modified: v.At.UTC().Truncate(time.Second)}, false
	}
	is, err := o.remover.Facts(ctx, v.To, false)
	if err != nil || is.ID != v.ID || is.Tag != now.ETag || is.Size != v.Size || is.Label != v.Label {
		return now, false
	}
	switch turn(is.Tag) - turn(v.Tag) {
	case 0:
		return now, true
	case 1:
		// A library that keeps no versions calls all of them 1.0. A new name in the same folder is no reason for another tag, and so
		// this may be the work of somebody else.
		return now, parent(v.From) != parent(v.To) || v.Label != "1.0"
	}
	return now, false
}

// turn is the count in an ETag, which goes up with each change.
func turn(etag string) int {
	_, n, _ := strings.Cut(strings.Trim(etag, `"`), ",")
	is, err := strconv.Atoi(n)
	if err != nil {
		return -1 << 31
	}
	return is
}

// relocate gives all that is known of something here its new place, in one step. It returns the drafts whose records say another place.
func (o *outbox) relocate(v *voyage, now Entry, sure bool) (drafts []*draft) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.relocates(v, now, sure)
}

// relocates is relocate for somebody who has the lock and has looked whether there is room at the new place. mu is held.
func (o *outbox) relocates(v *voyage, now Entry, sure bool) (drafts []*draft) {
	at := func(p string) string { return v.To + p[len(v.From):] }
	d := o.drive
	if v.Folder {
		// Somebody can give a folder in it another name before anybody has listed it at the new place. Without its number it would look deleted then.
		numbers, has := map[string]string{}, d.numberBefore(v.From)
		// Another one can have the old name already, and then what is known there is about that one.
		other := has != "" && v.ID != "" && !strings.EqualFold(has, v.ID)
		for p := range o.inHands(v.From).folders {
			switch id := d.numberBefore(p); {
			case p == v.From && v.ID != "":
				numbers[v.To] = v.ID
			case id != "" && !other:
				numbers[at(p)] = id
			}
		}
		d.wasAt(numbers)
	}
	var ways []*way
	if v.theirs {
		ways = o.goesOn(v)
	}
	o.endWays(func(w *way) bool {
		if w.to == "" {
			if below(v.To, w.from) {
				return true
			}
			if below(v.From, w.from) {
				// It is still nowhere, and would be there now.
				w.from = at(w.from)
				rekey(w.folders, v.From, at)
			}
			return false
		}
		// What had one of these paths before is not meant any more, except by those who had something of it in hand. Whether what comes there
		// now has other things with such names is not known before somebody lists it.
		over := false
		if w.folder && len(w.others) == 0 && (below(v.To, w.from) || strings.EqualFold(v.From, w.from)) {
			over = o.givesUp(w, w.from)
		} else if !w.folder || len(w.others) > 0 {
			over = o.givesUp(w, v.To)
		}
		if below(v.From, w.to) {
			w.to = at(w.to)
		}
		// One whose folder has its old name again leads nowhere else.
		return over || w.from == w.to
	})
	for _, w := range ways {
		o.addWay(w)
	}
	r := relocation{from: v.From, to: v.To, theirs: v.theirs}
	if sure && !v.Folder {
		r.was, r.now = Entry{Size: v.Size, ETag: v.Tag}, now
	}

	// Files that are open keep their number, by which others find them.
	type opened struct {
		number uint64
		file   *File
	}
	var open []opened
	for number, files := range o.files {
		for f := range files {
			if below(v.From, f.here().path) {
				open = append(open, opened{number, f})
			}
		}
	}
	d.trail.add(r)
	for _, one := range open {
		s := one.file.here()
		d.kept.Store(d.raw(s.path, s.entry), one.number)
	}

	if a := v.backup; a != nil {
		drafts = append(drafts, a.d)
		delete(o.aways, v.From)
		a.d.was = nil
		a.d.savedAt("")
		a.to.moved(v.Tag, now, sure)
		a.d.mu.Lock()
		a.d.to = a.to
		a.d.mu.Unlock()
	}
	for in, some := range o.in {
		for _, d := range some {
			if id := d.insideOf(v.From); v.theirs && v.Folder && below(v.From, in) && id != "" && v.ID != "" && !strings.EqualFold(id, v.ID) {
				// It was saved in another one, which has this name now or had it before.
				continue
			}
			if d.path == v.From || below(v.From, in) {
				drafts = append(drafts, d)
			}
		}
	}
	for _, one := range drafts {
		if v.backup != nil && one == v.backup.d {
			// It has the name already.
			continue
		}
		o.take(one)
		one.mu.Lock()
		one.path = at(one.path)
		for i, n := range one.inside {
			if below(v.From, n.Of) {
				// The folder is the same one.
				one.inside[i].Of = at(n.Of)
			}
		}
		one.mu.Unlock()
		if one.to != nil && !v.Folder {
			one.to.moved(v.Tag, now, sure)
		}
	}
	for _, one := range drafts {
		if one.dead {
			continue
		}
		if sure && !v.Folder {
			// A listing that was asked for before this has nothing under the new name, and says nothing about it.
			one.mu.Lock()
			one.settledAt = time.Now()
			one.mu.Unlock()
		}
		if to := one.to; one.ofServer && one.whose != "" && to != nil && guid(to.base()) != "" && !strings.EqualFold(one.whose, guid(to.base())) {
			// It was begun at a path where another file is now, and has the number of that one. Whoever opens that would get this.
			one.mu.Lock()
			one.number, one.ofServer = o.unused(one.path), false
			one.mu.Unlock()
		}
		o.put(one)
	}
	// All other places that something of this knows by name.
	for _, some := range o.in {
		for _, one := range some {
			if one.home != "" && below(v.From, one.home) {
				one.home = at(one.home)
			}
			if one.origin != "" && below(v.From, one.origin) {
				one.savedAt(at(one.origin))
			}
		}
	}
	for one := range o.loose {
		if below(v.From, one.path) {
			// A program has it open still, and what it writes from now on belongs beside the file.
			one.mu.Lock()
			one.path = at(one.path)
			one.mu.Unlock()
		}
	}
	for p, g := range maps.Clone(o.ghosts) {
		if below(v.From, p) {
			o.wanders(g, at(p))
		}
	}
	if v.theirs {
		o.strangers(drafts, func(p string) string { return v.From + p[len(v.To):] })
	}
	o.takeAlong(v.From, at)
	rekey(o.aways, v.From, at)
	rekey(o.fromUs, v.From, at)
	for _, all := range o.views {
		for _, one := range all {
			if one.beside != "" && below(v.From, one.beside) {
				one.beside = at(one.beside)
			}
		}
	}
	if v.backup != nil {
		// Whoever has read it under its new name goes by the version that was here, also when the server has another one there now.
		v.backup.d.known()
	}
	if sure && !v.Folder {
		if i := slices.IndexFunc(o.views[v.To], func(one *view) bool { return one.ETag == v.Tag }); i >= 0 {
			o.turns(v.To, i, now, o.views[v.To][i].of)
		}
	}
	// All that it is in now is there too, whatever became of a folder with such a name before.
	maps.DeleteFunc(o.tombs, func(p string, _ tomb) bool { return below(v.To, p) || below(p, v.To) })
	maps.DeleteFunc(o.thrown, func(p string, _ thrown) bool { return below(v.To, p) })
	maps.DeleteFunc(o.shut, func(p string, _ map[int]bool) bool { return below(v.To, p) })
	rekey(o.shut, v.From, at)
	rekey(o.tombs, v.From, at)
	for p, t := range o.tombs {
		if t.to != "" && below(v.From, t.to) {
			// What went into this folder before is where that is now.
			t.to = at(t.to)
			o.tombs[p] = t
		}
	}
	// If only the folder above got another name, and the one in it was noticed first, the new path of what went away is the very place where it is.
	maps.DeleteFunc(o.tombs, func(p string, t tomb) bool { return strings.EqualFold(p, t.to) })
	rekey(o.thrown, v.From, at)
	o.tombs[v.From] = tomb{guid: cmp.Or(guid(v.Tag), strings.ToLower(v.ID)), folder: v.Folder, at: time.Now(), to: v.To}
	// What it is in now can have an old name of something too. By that name programs mean it from now on, and only what they have in hand elsewhere is
	// still where the name led.
	o.endWays(func(w *way) bool {
		return w.folder && w.to != "" && len(w.others) == 0 && !strings.EqualFold(w.from, v.To) && under(w.from, v.To) && o.givesUp(w, w.from)
	})
	return drafts
}

// rekey gives all below a folder their new paths.
func rekey[T any](all map[string]T, from string, at func(string) string) {
	some := map[string]T{}
	for p, one := range all {
		if below(from, p) {
			some[at(p)] = one
			delete(all, p)
		}
	}
	maps.Copy(all, some)
}

// moved notes how the version there is called since it is somewhere else, if it is still the same one.
func (t *target) moved(was string, now Entry, sure bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if sure && t.tag == was {
		if t.tag = now.ETag; t.was.ETag != "" {
			t.was = now
		}
	}
}

// watch has somebody find out about a move. mu is held.
func (o *outbox) watch(v *voyage) {
	if !v.watched {
		v.watched = true
		go o.findOut(v)
	}
}

// findOut asks the server again and again where something is, until that says what became of its move.
func (o *outbox) findOut(v *voyage) {
	told := false
	for wait := time.Second; ; wait = min(2*wait, rarely) {
		ctx, stop := context.WithTimeout(context.Background(), awaited)
		moved, known, lost := o.where(ctx, v)
		stop()
		o.mu.Lock()
		waits := slices.ContainsFunc(slices.Collect(maps.Values(o.in)), func(some map[string]*draft) bool {
			for _, d := range some {
				d.mu.Lock()
				unsent := !d.settled && d.to != nil && (below(v.From, d.path) || below(v.To, d.path))
				d.mu.Unlock()
				if unsent {
					return true
				}
			}
			return false
		})
		v.grip.lost = lost
		if lost && !waits {
			// Nothing here depends on it.
			known = true
		}
		closed := len(o.open) == 0
		v.watched = !closed || known
		o.mu.Unlock()
		switch {
		case known && moved:
			o.land(context.Background(), v, nil)
			return
		case known:
			o.land(context.Background(), v, errStayed)
			return
		case closed:
			// Whoever opens the folder again goes on with this.
			return
		case !told && (lost || time.Since(v.At) > puzzled):
			told = true
			why := "SharePoint has not said yet whether it was moved to " + v.To
			if lost {
				why = "it was moved to " + v.To + ", and is not there any more. What was saved in it since then waits on this computer"
			}
			o.trouble(Trouble{Path: v.From, Stays: why, Move: true, Open: true})
		}
		o.mu.Lock()
		for next := time.Now().Add(wait); len(o.open) > 0 && time.Now().Before(next); {
			_ = o.pause(context.Background(), next, o.moved, nil)
		}
		o.mu.Unlock()
	}
}

// where asks in which of the two places something is.
func (o *outbox) where(ctx context.Context, v *voyage) (moved, known, lost bool) {
	there, err := o.remover.Facts(ctx, v.To, v.Folder)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return false, false, false
	}
	isThere := err == nil && there.ID == v.ID
	if isThere && (!v.renames() || there.Name == path.Base(v.To)) {
		return true, true, false
	}
	here, err := o.remover.Facts(ctx, v.From, v.Folder)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return false, false, false
	}
	// The server was at it for as long as the connection was there, and may be still.
	since, long := v.At, arrives
	if v.broke.After(since) {
		since = v.broke
	}
	if v.Folder {
		long = arrivesAll
	}
	early := time.Since(since) < long
	if err == nil && here.ID == v.ID {
		// The request can still be on its way.
		return false, !early, false
	}
	return false, false, !early
}

// resume takes up the moves that the last run did not see the end of. mu is held.
func (o *outbox) resume() error {
	all, err := os.ReadDir(o.dir)
	if errors.Is(err, os.ErrNotExist) || o.remover == nil {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range all {
		if strings.HasSuffix(e.Name(), gone) {
			o.revisit(e.Name())
			continue
		}
		if !strings.HasSuffix(e.Name(), sails) {
			continue
		}
		data, err := system.ReadFile(o.file(e.Name()))
		if err != nil {
			return err
		}
		v := &voyage{key: e.Name(), over: make(chan struct{})}
		if json.Unmarshal(data, &v.note) != nil || v.From == "" || v.To == "" || v.ID == "" {
			return fmt.Errorf("%s, which describes something that was being moved, cannot be read", o.file(e.Name()))
		}
		if v.At.After(time.Now()) {
			v.At = time.Now()
		}
		v.grip = o.hold(true, v.From, v.To)
		o.voyages[v] = true
	}
	return nil
}

// spareName says whether a program or a person gives a file the name of a backup: Plan.docx.bak or Plan.bak.
func backupName(from, to string) bool {
	if parent(from) != parent(to) {
		return false
	}
	name, now := path.Base(from), path.Base(to)
	for _, end := range []string{".bak", ".old", ".orig", ".backup", ".xlk"} {
		if strings.EqualFold(now, name+end) || strings.EqualFold(now, strings.TrimSuffix(name, path.Ext(name))+end) {
			return true
		}
	}
	return false
}

// backs has a file have the name of a backup, at first only here. If a new version takes its place within a minute, the server gets
// this one as a new file. Otherwise it moves there.
func (o *outbox) backs(ctx context.Context, p string, a *absent) {
	have := a.there
	have.draft = nil
	o.mu.Lock()
	for o.aways[p] == a && !a.d.dead && time.Since(a.at) < aside && o.hurry == 0 && len(o.open) > 0 {
		_ = o.pause(ctx, a.at.Add(aside), o.moved, nil)
	}
	d, stays := a.d, o.aways[p] == a
	if stays && d.dead {
		// It was deleted, and the file with it, or its folder was closed. Then the file is there still.
		o.unhide(p, a, nil)
		o.mu.Unlock()
		return
	}
	to := d.path
	o.mu.Unlock()
	if stays {
		err := o.transfer(ctx, time.Now().Add(awaited), p, to, have, a)
		if err == nil {
			return
		}
		o.mu.Lock()
		// Otherwise a new version has taken its place meanwhile, and waits until this one is here.
		if o.aways[p] == a {
			o.unhide(p, a, err)
			d.was = nil
			if d.asThere() {
				if d.here {
					o.drop(d)
				}
				o.mu.Unlock()
				return
			}
			// What was written to it is nowhere else. Whoever closes the folder has to see that before the rest of this is done.
			d.savedAt(p)
		}
		o.mu.Unlock()
	}
	// It becomes a file of its own. What is in it has to be here before the new version is there.
	for wait := time.Second; ; wait = min(2*wait, rarely) {
		o.mu.Lock()
		// The program can have given it its old name again, and then nobody needs what is in it. If it has written to it before that, it is
		// the next version of the file.
		over := !d.here || a.back || len(o.open) == 0
		o.mu.Unlock()
		var err error
		if !over {
			err = d.bring(ctx)
		}
		o.mu.Lock()
		over = !d.here || a.back || len(o.open) == 0
		if err != nil && !over && !refused(err) {
			_ = o.pause(ctx, time.Now().Add(wait), o.moved, nil)
			o.mu.Unlock()
			continue
		}
		if !a.back {
			// Otherwise the program can have put it away once more, and that is noted there now.
			d.was, d.home = nil, ""
		}
		switch {
		case over:
		case err != nil:
			o.trouble(Trouble{Path: d.path, Stays: err.Error(), Move: true})
			o.drop(d)
		default:
			d.savedAt("")
			d.mu.Lock()
			d.to, d.settled, d.ready, d.touched = &target{}, false, true, time.Now()
			d.mu.Unlock()
		}
		if a.grip != nil {
			o.letGo(a.grip)
		}
		o.mu.Unlock()
		if !over && err == nil {
			d.io.Lock()
			_ = d.note()
			d.io.Unlock()
			o.kick()
		}
		return
	}
}

// backupOf finds the file that has the name of a backup here, and is still there on the server under its own. mu is held.
func (o *outbox) backupOf(d *draft) (p string, a *absent) {
	for p, a := range o.aways {
		if a.backup && a.d == d {
			return p, a
		}
	}
	return "", nil
}

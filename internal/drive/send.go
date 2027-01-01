package drive

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/kanggu12/spoondrive/internal/system"
)

// kick has the sender look for what is to be sent. It needs no lock.
func (o *outbox) kick() {
	select {
	case o.wake <- struct{}{}:
	default:
	}
	if o.running.CompareAndSwap(false, true) {
		go o.run()
	}
}

// job is something to be sent, as it was when that was decided.
type job struct {
	d    *draft
	to   *target
	path string
}

// run sends what is due, and ends when nothing is left.
func (o *outbox) run() {
	for {
		o.mu.Lock()
		began := time.Now()
		jobs, next, more := o.choose(began)
		// The look goes over all that is here, and every save asks for one. With thousands of files it takes longer than the save itself.
		pause := min(breather*time.Since(began), time.Second)
		for _, j := range jobs {
			j.to.busy, j.d.going = true, true
			o.busy++
			go o.send(j)
		}
		o.mu.Unlock()
		if !more {
			o.running.Store(false)
			select {
			case <-o.wake:
				// Something came between the look and this. Whoever brought it may have found the sender still there.
				if o.running.CompareAndSwap(false, true) {
					continue
				}
			default:
			}
			return
		}
		var late <-chan time.Time
		var t *time.Timer
		if !next.IsZero() {
			t = time.NewTimer(time.Until(next))
			late = t.C
		}
		select {
		case <-o.wake:
		case <-late:
		}
		if t != nil {
			t.Stop()
		}
		// Whatever else comes meanwhile is seen by the same look.
		time.Sleep(pause)
	}
}

// breather is how many times as long as the last look nobody looks again. Programs wait while it looks, and so that is a tenth of the time
// at the most.
const breather = 10

// choose returns what is to be sent now, when to look again at the latest, and whether anything is left at all. mu is held.
func (o *outbox) choose(now time.Time) (jobs []job, next time.Time, more bool) {
	// What somebody waits for goes first, and otherwise what was there first.
	first := func(d *draft) int {
		if d.rush.Load() || d.urgent.Load() || d.calm.Load() > 0 {
			return 0
		}
		return 1
	}
	var due []*draft
	// ahead is how many of those that somebody waits for are on their way.
	ahead := 0
	for _, all := range o.in {
		for _, d := range all {
			if d.going && first(d) == 0 {
				ahead++
			}
			at, waits := o.due(d, now)
			if !waits {
				continue
			}
			more = true
			switch {
			case at.IsZero():
				// It waits for another one, and is looked at again when that is through.
			case !at.After(now):
				due = append(due, d)
			case next.IsZero() || at.Before(next):
				next = at
			}
		}
	}
	slices.SortFunc(due, func(a, b *draft) int {
		return cmp.Or(first(a)-first(b), a.first().Compare(b.first()), strings.Compare(a.path, b.path))
	})
	// others says whether something is due that nobody waits for. A program that goes on saving and deleting always has something in front
	// of that, and so one place is not for those.
	others := slices.ContainsFunc(due, func(d *draft) bool { return first(d) > 0 })
	full := false
	defer func() { o.full.Store(full) }()
	for _, d := range due {
		if o.busy+len(jobs) >= sendingAtOnce {
			full = first(d) == 0
			break
		}
		if first(d) == 0 && others && ahead >= sendingAtOnce-1 || slices.ContainsFunc(jobs, func(j job) bool { return j.to == d.to }) {
			continue
		}
		if jobs = append(jobs, job{d, d.to, d.path}); first(d) == 0 {
			ahead++
		} else {
			others = false
		}
	}
	return jobs, next, more || o.busy > 0
}

// sends returns the context for the requests that send a draft. They let others go first while nobody waits for it, or for its place.
func (o *outbox) sends(d *draft) context.Context {
	return Yielding(context.Background(), func() bool { return !d.rush.Load() && !d.urgent.Load() && d.calm.Load() == 0 && !o.full.Load() })
}

// due says when a draft is to be sent, and whether it is to be sent at all. The time is zero while it waits for another one.
// mu is held.
func (o *outbox) due(d *draft, now time.Time) (at time.Time, waits bool) {
	d.mu.Lock()
	if d.to == nil && !d.folder && doubtful(path.Base(d.path)) && o.may(d.path) == nil {
		at = d.touched.Add(stays)
		if o.hurry > 0 {
			// Somebody waits for it. No program needs such a file for so long.
			at = d.touched.Add(aside)
		}
		if d.users > 0 {
			at = now.Add(stays)
		}
		if at.After(now) {
			d.mu.Unlock()
			return at, true
		}
		// Excel would have given it another name long ago.
		d.to = &target{}
		// The server can have it under the name from before, and does not have it under this one.
		d.settled = false
	}
	settled, ready, touched, size, over := d.settled, d.ready, d.touched, d.size, d.spare != nil
	d.mu.Unlock()
	if d.to == nil {
		return at, false
	}
	if settled {
		return at, false
	}
	if o.may(d.path) != nil {
		// Somebody closed the folder again. It stays here until it is open.
		d.why, d.refused = ErrClosed, true
		return at, false
	}
	if d.to.busy || d.going || o.waits(d.path) || o.unasked(d.path) {
		return at, true
	}
	if up := o.at(parent(d.path)); up != nil && up.folder && up.to != nil && up.to.now() == "" {
		return at, true
	}
	isNew := d.to.now() == ""
	switch {
	case d.folder && (d.urgent.Load() || d.rush.Load() || o.hurry > 0):
		at = d.made
	case d.folder:
		at = d.made.Add(naming)
	case ready && (d.rush.Load() || o.hurry > 0):
		at = touched
	case ready && size == 0 && isNew:
		at = touched.Add(naming)
	case ready:
		at = touched.Add(quiet)
	case size == 0 && over:
		// A command that has said nothing yet. What was there before is only here, and an empty file is no reason to give that up.
		at = now.Add(held)
	case isNew:
		at = touched.Add(heldNew)
	default:
		at = touched.Add(held)
	}
	if d.next.After(at) {
		at = d.next
	}
	return at, true
}

var (
	// errAgain means that the way is free now and that the next try can follow at once.
	errAgain = errors.New("once more")
	// errHole means that a program could not write all that it wanted to.
	errHole = errors.New("not all of it could be saved on this computer")
	// errContrary means that it was so many times, and that it is not free.
	errContrary = fmt.Errorf("%w: its answers about this file do not fit together", ErrRefused)
)

// send sends one draft and notes what came of it.
func (o *outbox) send(j job) {
	d := j.d
	var e Entry
	var err error
	if o.isBehind(d, j.path) {
		err = errElsewhere
	} else if err = o.isAway(d, j.path); err == nil {
		err = o.fromAnother(d, j.path, j.to.now() == "")
	}
	if err != nil {
		// It waits, and nothing goes out.
	} else if d.folder {
		e, err = o.make(j)
	} else {
		e, err = o.deliver(j)
	}
	if err == nil {
		o.drive.patch(j.path, e, true)
		o.drive.sent(e, j.to.contents())
	}
	if errors.Is(err, ErrLocked) {
		o.mu.Lock()
		was, tries := d.why, d.fails
		o.mu.Unlock()
		err = o.whose(o.sends(d), j.path, was, tries)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	j.to.busy, d.going = false, false
	o.busy--
	if err == nil && d.folder && o.tombs[j.path].folder {
		// There was one with this name, and what a listing has now is the new one.
		delete(o.tombs, j.path)
	}
	if err != nil && d.to != j.to {
		// It has another name by now. That the old place did not take it says nothing about the new one.
		d.fails, d.again, d.why, d.refused, d.next = 0, 0, nil, false, time.Time{}
		o.stir()
		return
	}
	if errors.Is(err, errAgain) {
		if d.again++; d.again > mostAgain {
			err = errContrary
		}
	}
	switch {
	case err == nil:
		d.fails, d.again, d.why, d.refused, d.next = 0, 0, nil, false, time.Time{}
		if d.answered(); !d.folder {
			o.passes()
		}
		o.arrived(j.path)
		// The next version has its turn after what waits already. Otherwise a few files that a program saves all the time, faster than they go
		// out, would always be in front of all others.
		d.since = time.Now()
		if next := o.at(j.path); next != nil && next.to == j.to {
			next.since = d.since
		}
		if of := j.to.contents(); of != "" {
			o.fromUs[j.path] = ours{guid(e.ETag), of, time.Now()}
		}
	case errors.Is(err, errAgain):
		d.fails, d.why, d.refused, d.next = 0, nil, false, time.Now().Add(time.Second)
	case errors.Is(err, errElsewhere):
		// It has its new path in a moment, or somebody works there and it has to wait for that.
		wait := time.Second
		if d.fails++; d.fails > mostAgain {
			wait = occupied
		}
		d.why, d.refused, d.next = nil, false, time.Now().Add(wait)
	default:
		if errors.Is(err, ErrOffline) {
			err = o.unheard(d, err)
			o.suspects(j.path)
		} else {
			d.answered()
		}
		if d.why == nil || d.why.Error() != err.Error() {
			o.tell("%s was not sent: %v", j.path, err)
			// One that was on its way while somebody closed its folder is taken care of by them.
			if gone := (*unreachable)(nil); errors.As(err, &gone) {
				// All in the folder waits for one thing, and that is for a person to do.
				o.isElsewhere(gone.news)
			} else if refused(err) && !errors.Is(err, ErrClosed) {
				for _, p := range o.about(d) {
					o.trouble(Trouble{Path: p, Why: err.Error(), Hole: errors.Is(err, errHole)})
				}
			}
		}
		wait := min(soonest<<min(d.fails, 10), latest)
		d.why, d.refused = err, false
		d.fails++
		switch {
		case errors.Is(err, ErrLocked):
			if wait = occupied; o.overdue(j.path, err) {
				o.trouble(Trouble{Path: j.path, Why: err.Error()})
			}
		case refused(err):
			wait, d.refused, d.turned = stubborn, true, time.Now()
		case d.alone >= lonely:
			wait = d.patience()
		}
		d.next = time.Now().Add(wait)
	}
	o.stir()
}

// about is what a person has to hear of when something does not go out. A folder that is only made again for what belongs into it says nothing to
// them. The files in it do, and new folders without any. mu is held.
func (o *outbox) about(d *draft) (all []string) {
	if !d.remade {
		return []string{d.path}
	}
	for in, some := range o.in {
		for _, one := range some {
			if below(d.path, in) && !one.remade && (one.folder || one.to != nil) && !one.rested() {
				all = append(all, one.path)
			}
		}
	}
	slices.Sort(all)
	return slices.DeleteFunc(slices.Clone(all), func(p string) bool {
		return slices.ContainsFunc(all, func(in string) bool { return in != p && below(p, in) })
	})
}

// refused says whether trying again soon would change nothing.
func refused(err error) bool {
	return !errors.Is(err, ErrLocked) && !errors.Is(err, ErrSignedOut) && !errors.Is(err, ErrOffline) && !errors.Is(err, errElsewhere)
}

// make sends a folder.
func (o *outbox) make(j job) (Entry, error) {
	// When it is there already, somebody else made it, or the answer to the last try got lost. A folder is a folder.
	switch err := o.remote.MakeFolder(o.sends(j.d), j.path); {
	case errors.Is(err, ErrNotFound):
		return Entry{}, o.above(o.sends(j.d), j.d, j.path)
	case err != nil && !errors.Is(err, ErrExists):
		return Entry{}, err
	}
	j.to.set(folderTag, "")
	j.d.io.Lock()
	defer j.d.io.Unlock()
	j.d.settle()
	return Entry{Name: path.Base(j.path), Folder: true, Modified: time.Now().UTC().Truncate(time.Second)}, nil
}

// settle notes that the server has all of it. io is held.
func (d *draft) settle() {
	d.mu.Lock()
	d.settled, d.settledAt = true, time.Now()
	d.mu.Unlock()
	d.erase()
}

// counted reads for an upload, and notes how far that is.
type counted struct {
	io.ReaderAt
	n *atomic.Int64
}

func (c counted) ReadAt(buf []byte, off int64) (int, error) {
	n, err := c.ReaderAt.ReadAt(buf, off)
	c.n.Store(off + int64(n))
	return n, err
}

// deliver sends the contents of a file, and returns how the server has it then.
func (o *outbox) deliver(j job) (e Entry, err error) {
	d := j.d
	// A program that keeps the file open for long never says that it is whole.
	d.io.Lock()
	err = d.opened()
	d.mu.Lock()
	ready, broken, touched := d.ready, d.broken, d.touched
	d.mu.Unlock()
	d.io.Unlock()
	switch {
	case ready:
	case broken != nil:
		// Trying again does not bring it, whatever the reason was. The program has heard of it and can save the file once more.
		err = fmt.Errorf("%w: %v", errHole, broken)
	case err == nil && time.Since(touched) < held:
		// Somebody has begun to write since it was chosen, and what there is of that is not a version yet.
		err = errAgain
	case err == nil:
		err = d.whole()
	}
	defer d.unused()
	if err != nil {
		return e, err
	}
	d.io.Lock()
	d.mu.Lock()
	if !d.ready {
		// Somebody writes again.
		d.mu.Unlock()
		d.io.Unlock()
		return e, errAgain
	}
	d.sealed = true
	writes := d.writes
	e = Entry{Name: path.Base(j.path), Size: d.size, Modified: d.modified}
	d.mu.Unlock()
	if d.partTo != j.to {
		// It was on its way to another place.
		d.part, d.partTo = Part{}, j.to
	}
	id, part, had, base := d.id, d.part, d.part, j.to.now()
	if known := (summed{id, writes, d.summed.of}); d.summed != known {
		d.summed = summed{id: id, writes: writes}
	}
	of := d.summed.of
	d.sends = id
	older := d.spare
	d.io.Unlock()

	tag, err := o.upload(j, id, e.Size, &part, &of, older)

	d.io.Lock()
	defer d.io.Unlock()
	d.sends = ""
	if d.summed.id == id && d.summed.writes == writes {
		d.summed.of = of
	}
	if d.id != id {
		// Somebody wrote to it meanwhile, and that is a file of its own, which follows.
		if d.spare == nil || d.spare.id != id {
			_ = system.Remove(o.file(id))
		}
	} else {
		d.mu.Lock()
		d.sealed = false
		mine, dead := d.to == j.to, d.dead
		if err == nil && mine && !dead {
			// Under the same lock as the look at its place: if it got another name in between, it would never go there.
			d.settled, d.settledAt = true, time.Now()
		}
		d.mu.Unlock()
		switch {
		case dead:
			o.mu.Lock()
			users := d.users
			o.mu.Unlock()
			if users == 0 {
				d.empty()
			}
		case err != nil:
			d.part, d.partTo = part, j.to
		case mine:
			d.part = Part{}
			// Nothing here may come back over what the server has now.
			d.spent()
			d.erase()
			o.mu.Lock()
			// Some may have read it while the last of it was on its way.
			d.known()
			o.mu.Unlock()
			e.ETag = tag
			return e, nil
		default:
			// A program put it out of the way while it was being sent. The server has it now all the same.
			d.part = Part{}
			o.mu.Lock()
			if d.origin == j.path {
				d.savedAt("")
			}
			o.mu.Unlock()
		}
	}
	if err != nil && !errors.Is(err, errAgain) && d.id == id && d.part == had && j.to.now() == base {
		// Nothing came of it. The record still says that this version may have arrived, and that matters only if the server has
		// another one than it should.
		return e, err
	}
	// If this fails, the next run of the program finds out by itself what the server has.
	_ = d.note()
	e.ETag = tag
	return e, err
}

// unused closes the file with the contents when nobody has it open.
func (d *draft) unused() {
	d.io.Lock()
	defer d.io.Unlock()
	d.out.mu.Lock()
	users := d.users
	d.out.mu.Unlock()
	if users > 0 {
		return
	}
	d.shut()
	d.mu.Lock()
	ready := d.ready
	d.mu.Unlock()
	if ready {
		// The disk may have been full when the last program closed it.
		d.outlived()
	}
}

// oneRequest is more than what goes out with one request.
const oneRequest = 64 << 20

// upload sends a file that nobody writes to. part is how far it is, and changes with that. of is the sum of what is in it, and is
// looked up when that is not known. older is the version before it that is kept, or nil.
func (o *outbox) upload(j job, id string, size int64, part *Part, of *string, older *spare) (string, error) {
	d := j.d
	// Its own, since whoever has the draft open can close that at any time.
	data, err := os.Open(o.file(id))
	if err != nil {
		return "", err
	}
	defer data.Close()
	d.gone.Store(part.Sent)
	sent := part.Sent
	keep := func() {
		if part.Sent > sent {
			// The server has taken a piece of it, and that is an answer.
			o.mu.Lock()
			d.answered()
			o.mu.Unlock()
		}
		sent = part.Sent
		d.io.Lock()
		defer d.io.Unlock()
		if d.id == id {
			d.part, d.partTo = *part, j.to
			// If this fails, the next run of the program begins at the start.
			_ = d.note()
		}
	}
	if *of == "" {
		// If this fails, the version is as one that nobody has looked at.
		*of, _ = sum(data, size)
	}
	if err := o.recall(j); err != nil {
		return "", err
	}
	if err := o.goesAfter(o.sends(d), j); err != nil {
		return "", err
	}
	tried := j.to.try(*of)
	d.io.Lock()
	over := older != nil && *of != "" && !slices.Contains(older.over, *of)
	if over {
		older.over = append(older.over, *of)
	}
	if tried || over {
		// The computer can go off while the file arrives. What the server has then came from here, and the next version, which may
		// wait already, has to know that.
		_ = d.note()
	}
	d.io.Unlock()
	o.alike(j.path, j.to)
	base := j.to.now()
	tag, err := "", ErrConflict
	if base != outdated {
		tag, err = o.remote.Put(o.sends(d), j.path, counted{data, &d.gone}, size, base, part, keep)
	}
	if errors.Is(err, ErrConflict) {
		tag, err = o.disputed(j, data, size, base, part)
	}
	if j.to.lost(err) {
		d.io.Lock()
		_ = d.note()
		d.io.Unlock()
	}
	switch {
	case err == nil:
		d.io.Lock()
		j.to.set(tag, *of)
		d.mu.Lock()
		there := d.to == j.to
		d.mu.Unlock()
		if there && d.spare != nil && (d.spare == older || d.spare.id == id) {
			// After a crash it would go out over what the server has now. A version that was saved meanwhile is newer than that, and stays.
			d.spent()
		}
		d.io.Unlock()
		o.mu.Lock()
		o.sent(d, j.path, base, tag, *of)
		copied := j.to.copied
		o.mu.Unlock()
		if base != "" || copied {
			// After a crash, those who had the version before would take this one for that of somebody else.
			o.drive.keepReaders(shortly)
		}
		return tag, nil
	case base == "" && part.Tag != "" && j.to.now() == "":
		// The name is taken, by the empty file that goes before a large one.
		j.to.named(part.Tag)
	}
	if tried && (errors.Is(err, ErrNotOut) || !(errors.Is(err, ErrOffline) && size-part.Sent <= oneRequest)) {
		// It did not arrive. Without an answer, all of it may have.
		j.to.failed(*of)
	}
	return tag, err
}

// disputed is what follows when something else is on the server than what a file here began with.
func (o *outbox) disputed(j job, data *os.File, size int64, base string, part *Part) (tag string, err error) {
	ctx := o.sends(j.d)
	now, err := o.remote.Stat(ctx, j.path)
	o.mu.Lock()
	went := j.d.path != j.path && j.d.to == j.to
	o.mu.Unlock()
	switch {
	case went:
		// It has another path since it went out, and what is under the old one says nothing about it.
		return "", errElsewhere
	case errors.Is(err, ErrNotFound) && base == "" && part.Tag == "":
		return "", o.above(o.sends(j.d), j.d, j.path)
	case errors.Is(err, ErrNotFound):
		// One that goes out in parts has a number from the first of them on.
		if err := o.sought(ctx, j.path, guid(cmp.Or(base, part.Tag)), false); err != nil {
			return "", err
		}
		// Somebody deleted it, and what was written here since then is all there is, so it comes back. Or it is where nothing can be saved from
		// here, and this is the next version once a person opens that.
		*part = Part{}
		was, of := j.to.before(), j.to.contents()
		if was.ETag != base {
			was = Entry{Name: path.Base(j.path), ETag: base}
		}
		o.mu.Lock()
		t, ours := o.tombs[j.path]
		o.mu.Unlock()
		if j.to.set("", ""); guid(base) != "" && !(ours && !t.another(guid(base))) {
			j.to.mu.Lock()
			j.to.after, j.to.afterOf = was, of
			j.to.mu.Unlock()
		}
		return "", errAgain
	case err != nil:
		return "", err
	}
	if id := guid(base); id == "" || !strings.EqualFold(id, guid(now.ETag)) {
		// It is another file, and the whole folder can be another one. So can the one in it that the file is in.
		if err := o.strays(ctx, j.d, j.path); err != nil {
			return "", err
		}
		if err := o.isIn(ctx, j.d, j.path, parent(j.path), 0); err != nil {
			return "", err
		}
	}
	if base == "" && !now.Folder && now.Size == 0 && size > 0 && now.ETag != "" {
		// There is nothing in it that could get lost. Most likely it went before a large file from here, and what followed it
		// already still counts.
		part.Tag = now.ETag
		j.to.named(now.ETag)
		return "", errAgain
	}
	if was := j.to.before(); !now.Folder && was.ETag != "" && alike(was, now) {
		// Nobody has saved it since the listing. The next try takes the place of the version as it is called now.
		part.Tag = now.ETag
		j.to.renamed(now)
		o.mu.Lock()
		o.called(j.path, base, now, "")
		o.mu.Unlock()
		o.drive.keepReaders(shortly)
		return "", errAgain
	}
	if !now.Folder {
		same, err := o.same(ctx, j.path, now, data, size)
		if err != nil {
			return "", err
		}
		if same {
			// The last try did reach the server, and its answer did not come back.
			return now.ETag, nil
		}
		sums := append(j.to.unanswered(), j.to.contents())
		if j.to.blind {
			// Only then. One that has read an older version may not know what somebody else did before the last one went out from here.
			sums = append(sums, o.drive.sentLast(now))
		}
		if was := j.to.before(); was.ETag != "" {
			// A program here has read that version, and all of it may still be on this disk.
			sums = append(sums, o.drive.blocks.held(j.path, was))
		}
		was, err := o.fromHere(ctx, j.path, now, slices.DeleteFunc(sums, func(of string) bool { return of == "" })...)
		if err != nil {
			return "", err
		}
		if was != "" {
			// Nobody else changed what is in it. The next try takes the place of the version as it is called now.
			part.Tag = now.ETag
			j.to.set(now.ETag, was)
			o.mu.Lock()
			o.called(j.path, base, now, was)
			o.mu.Unlock()
			o.drive.keepReaders(shortly)
			return "", errAgain
		}
	}
	*part = Part{}
	was := j.to.contents()
	// So that whoever looks sees what is there now, and not the version that this began with.
	o.drive.beside(j.path, now)
	o.mu.Lock()
	defer o.mu.Unlock()
	if j.d.to != j.to {
		// A program has put it out of the way meanwhile. What takes its place finds out by itself.
		return "", errAgain
	}
	o.apart(j.d, j.path, o.began(j.d, j.path, base, was))
	return "", errAgain
}

// above has a folder be made again that is not there any more, because something from here belongs into it.
func (o *outbox) above(ctx context.Context, d *draft, p string) error {
	up := parent(p)
	switch e, err := o.remote.Stat(ctx, up); {
	case up == "" && errors.Is(err, ErrNotFound):
		return o.drive.adrift()
	case up == "" || err == nil && e.Folder:
		// The folder is there after all, and the server does not say what is in the way.
		return fmt.Errorf("%w: something has this name there that you cannot see", ErrRefused)
	case err != nil && !errors.Is(err, ErrNotFound):
		return err
	}
	// It belongs to the folder in which it was saved. Another one can have had the name after that, and this is the one that a listing knows.
	at, id := up, cmp.Or(d.insideOf(up), o.drive.numberOf(up))
	if id == "" {
		at, id = o.marked(up)
	}
	if below(at, up) {
		// One further up can be where it was. Then nobody knows anything of this one.
		if err := o.sought(ctx, at, id, true); err != nil && !(at != up && errors.Is(err, errAgain)) {
			return err
		}
	}
	o.mu.Lock()
	closed := o.may(up) != nil
	o.mu.Unlock()
	if closed {
		// This is the one that a person has opened for changes. Only that person can open the next one.
		return o.whatOf(ctx, d, up)
	}
	if err := o.strays(ctx, d, p); err != nil {
		// Another folder has the name of the one that a person has opened, and is not the place for it.
		return err
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if d := o.at(up); d != nil {
		switch {
		case !d.folder:
			// A file has its name.
			return unplaced(noFolder)
		case d.to.now() == "":
			// It is on its way.
			return errAgain
		}
		o.drop(d)
	}
	again := o.newDraft(up)
	again.folder, again.to, again.remade = true, &target{}, true
	o.put(again)
	again.urgent.Store(true)
	return errAgain
}

// unplaced is why something has no place on SharePoint. It counts as refused, and nobody has asked SharePoint.
type unplaced string

func (u unplaced) Error() string { return string(u) }

func (u unplaced) Is(target error) bool { return target == ErrRefused }

// underWay is why something is not there yet whose folder can be followed: something else there has to be over first.
type underWay struct{ unplaced }

// unreachable is why something has no place, when the folder that a person has opened for changes is somewhere else now.
type unreachable struct {
	unplaced
	news Trouble
}

// isElsewhere has a person hear that such a folder is somewhere else, once for each place. mu is held.
func (o *outbox) isElsewhere(news Trouble) {
	if o.toldAway[news.Path] == news.To {
		return
	}
	if o.toldAway == nil {
		o.toldAway = map[string]string{}
	}
	o.toldAway[news.Path] = news.To
	o.trouble(news)
}

// movedTo is where an open folder is now, or one above it, while saving is not on there. id is its number.
type movedTo struct {
	id, to, opened string
	at             time.Time
}

// awayFor is how long that counts for all that waits in there. Each of them tries again less often than that.
const awayFor = stubborn / 2

// isAway returns why something has no place in its folder, if somebody has found out a moment ago that the folder is somewhere else. Nobody has to ask
// that once for each of the files.
func (o *outbox) isAway(d *draft, p string) error {
	o.mu.Lock()
	for from, a := range o.movedOff {
		if id := d.insideOf(from); !below(from, p) || id != "" && a.id != "" && !strings.EqualFold(id, a.id) {
			continue
		}
		if o.may(a.to+p[len(from):]) == nil {
			// It was moved together with another one that is not open there yet, and this one is.
			continue
		}
		if time.Since(a.at) < awayFor {
			o.mu.Unlock()
			return o.drive.cannotFollow(parent(p), from, a)
		}
		// This one asks once more, and the others go by what is known until there is an answer.
		a.at = time.Now().Add(awaited - awayFor)
		o.movedOff[from] = a
		o.mu.Unlock()
		return o.strays(o.sends(d), d, p)
	}
	o.mu.Unlock()
	return nil
}

// inLine is for how long it counts where a folder is, for what has waited that long for its turn. When somebody copies a lot at once that is most of it, and
// by then the folder can be another one. What somebody saves by itself goes out before that.
const inLine = 5 * time.Second

// fromAnother is strays for something that was saved in another folder than the one that has the name now, as far as that is known here. isNew says that
// the server does not have it yet. Such a file meets nothing in there that would say so, and what is known has to be new too.
func (o *outbox) fromAnother(d *draft, p string, isNew bool) error {
	o.mu.Lock()
	f := o.openAbove(p)
	// It can be known too that this folder itself is somewhere else now, and that place can be open.
	id, number, there, asked := d.insideOf(f), "", false, time.Time{}
	if g := o.grounds[f]; g != nil {
		number, there, asked = g.number(), g.now == f, g.asked
	}
	d.mu.Lock()
	waited := time.Since(d.touched)
	d.mu.Unlock()
	// A program goes by a listing that can be as old as that. What has waited did so for as long as somebody needs to do something about it.
	most := fresh
	switch {
	case d.fails > 0:
		most = enough
	case waited > inLine:
		most = inLine
	}
	o.mu.Unlock()
	if id != "" && number != "" && !(there && strings.EqualFold(id, number)) {
		return o.strays(o.sends(d), d, p)
	}
	if !isNew {
		return nil
	}
	in := parent(p)
	for in != f && d.insideOf(in) == "" {
		// That one was made here, and nobody has listed it since. It is where the one above it is.
		in = parent(in)
	}
	if in != f || (number != "" || o.drive.Renames != nil) && time.Since(asked) >= most {
		// Nobody may know yet which folder the open one is, and then this finds it out for itself. Without anybody who opens a folder under its new name all
		// goes by the names.
		return o.isIn(o.sends(d), d, p, in, most)
	}
	return nil
}

// question is one that several senders have at the same time. is and err are the answer, once done is closed.
type question struct {
	done chan struct{}
	is   Facts
	err  error
}

// whoHas asks which folder has a path. Many files of one folder go out side by side, and one answer is enough for all of them.
func (o *outbox) whoHas(ctx context.Context, asks facts, in string) (Facts, error) {
	for {
		o.mu.Lock()
		one := o.seeking[in]
		if one == nil {
			one = &question{done: make(chan struct{})}
			if o.seeking == nil {
				o.seeking = map[string]*question{}
			}
			o.seeking[in] = one
			o.mu.Unlock()
			one.is, one.err = asks.Facts(ctx, in, true)
			o.mu.Lock()
			delete(o.seeking, in)
			o.mu.Unlock()
			close(one.done)
			return one.is, one.err
		}
		o.mu.Unlock()
		select {
		case <-one.done:
		case <-ctx.Done():
			return Facts{}, ctx.Err()
		}
		if !errors.Is(one.err, context.Canceled) && !errors.Is(one.err, context.DeadlineExceeded) {
			return one.is, one.err
		}
		// Only the one who asked has given up.
	}
}

// isIn asks which folder has the name of the one above something new, if nobody has done that for so long, and has it go along with the one in which it
// was saved. A folder in the one that is open can have another name too, or be somewhere else.
func (o *outbox) isIn(ctx context.Context, d *draft, p, in string, most time.Duration) error {
	id := d.insideOf(in)
	asks, can := o.remote.(facts)
	if id == "" || !can {
		return nil
	}
	key := in + "\n" + strings.ToLower(id)
	o.mu.Lock()
	known := time.Since(o.found[key]) < most
	o.mu.Unlock()
	if known || o.drive.listsIt(in, id, most) {
		return nil
	}
	is, err := o.whoHas(ctx, asks, in)
	if errors.Is(err, ErrNotFound) {
		// It would be made again for this, and only in the folder that a person has opened.
		return o.strays(ctx, d, p)
	} else if err != nil {
		return err
	}
	if !strings.EqualFold(is.ID, id) {
		if err := o.strays(ctx, d, p); err != nil {
			return err
		}
		if !strings.EqualFold(d.insideOf(in), is.ID) {
			if err := o.sought(ctx, in, id, true); err != nil {
				return err
			}
			// Nobody can follow it, and what is saved goes to the path that it has.
			d.isInside(in, is.ID)
		}
		key = in + "\n" + strings.ToLower(is.ID)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.found == nil || len(o.found) > mostGone {
		o.found = map[string]time.Time{}
	}
	o.found[key] = time.Now()
	if l, was := o.behindOf[in]; was && strings.EqualFold(l.id, is.ID) {
		// It has the name again that it had when this was saved, and has nowhere to follow.
		delete(o.behindOf, in)
	}
	return nil
}

// openAbove returns the nearest folder above a path that a person has opened, or "". mu is held.
func (o *outbox) openAbove(p string) (f string) {
	for _, one := range o.open {
		if below(one, p) && len(one) > len(f) {
			f = one
		}
	}
	return f
}

// suspects has somebody look where the folder is before anything in it is tried again, once there was no answer. Nobody knows how long that lasts, and
// by the end of it another folder can have the name. mu is held.
func (o *outbox) suspects(p string) {
	if g := o.grounds[o.openAbove(p)]; g != nil && !g.unsure && time.Since(g.asked) > latest {
		g.doubt()
		o.surveys()
	}
}

// strays finds out whether the folder that a person has opened is another one by now than the one in which something was saved. Then that does not belong
// there: it goes along, or waits until a person opens the right one.
func (o *outbox) strays(ctx context.Context, d *draft, p string) error {
	finder, can := o.remote.(Finder)
	asks, also := o.remote.(facts)
	o.mu.Lock()
	f := o.openAbove(p)
	o.mu.Unlock()
	id := d.insideOf(f)
	if !can || !also || f == "" || id == "" {
		return nil
	}
	is, err := asks.Facts(ctx, f, true)
	switch {
	case errors.Is(err, ErrNotFound):
		// Whoever sends it finds out more.
		return nil
	case err != nil:
		return err
	case strings.EqualFold(is.ID, id):
		o.mu.Lock()
		delete(o.movedOff, f)
		o.mu.Unlock()
		return nil
	}
	o.mu.Lock()
	if g := o.grounds[f]; g == nil || !strings.EqualFold(g.number(), is.ID) {
		// Otherwise it is known already which folder has the name, and has been said.
		o.isTaken(f)
	}
	o.mu.Unlock()
	if err := o.sought(ctx, f, id, true); err != nil {
		return err
	}
	now, err := o.drive.whereabouts(ctx, finder, id, true)
	if errors.Is(err, ErrNotFound) {
		// It was deleted, and this one is in its place.
		d.isInside(f, is.ID)
		return nil
	} else if err != nil {
		return err
	}
	return o.drive.cannotFollow(parent(p), f, o.isAt(f, id, now, now))
}

// isTaken notes that another folder has the name of an open one. mu is held.
func (o *outbox) isTaken(f string) {
	if o.namesakes == nil {
		o.namesakes = map[string]bool{}
	}
	o.namesakes[f] = true
}

// isAt remembers where a folder is now, for everything that waits in it.
func (o *outbox) isAt(from, id, to, opened string) movedTo {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.movedOff == nil {
		o.movedOff = map[string]movedTo{}
	}
	a := movedTo{id, to, opened, time.Now()}
	o.movedOff[from] = a
	return a
}

// isInside notes that it belongs to another folder from now on, which has the path of the one in which it was saved.
func (d *draft) isInside(f, id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for i := range d.inside {
		if d.inside[i].Of == f {
			d.inside[i].ID = id
		}
	}
}

// insideOf returns the number of a folder in which this was saved, or "".
func (d *draft) insideOf(f string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, n := range d.inside {
		if n.Of == f {
			return n.ID
		}
	}
	return ""
}

// cannotFollow is the reason for one folder in there.
func (d *Drive) cannotFollow(p, from string, a movedTo) error {
	// A person can type this name after write on.
	why := "the folder is " + path.Join(d.Name, a.to+p[len(from):]) + " now, and saving is not on there"
	return &unreachable{unplaced(why), Trouble{Path: from, To: a.to, Opened: a.opened, Closed: true, Stuck: true}}
}

// noFolder is what there is to say when nobody knows more.
const noFolder = "the folder is not there any more"

// whatOf says in words what has become of a folder that is not there any more, for something that was saved in it.
func (o *outbox) whatOf(ctx context.Context, d *draft, p string) error {
	finder, can := o.remote.(Finder)
	if !can {
		return unplaced(noFolder)
	}
	ctx, stop := context.WithTimeout(ctx, awaited)
	defer stop()
	now, err := "", error(nil)
	id := cmp.Or(d.insideOf(p), o.drive.numberBefore(p))
	if id != "" {
		now, err = o.drive.whereabouts(ctx, finder, id, true)
	} else {
		now, err = o.traced(ctx, finder, p)
	}
	switch {
	case errors.Is(err, ErrNotFound):
		if _, err := o.remote.Stat(ctx, ""); errors.Is(err, ErrNotFound) {
			// It is not the only thing that is missing: a single folder can be on by its own address, and that one is somewhere else.
			return o.drive.adrift()
		}
		return unplaced("the folder was deleted, and saving is not on in the one above it")
	case err != nil || now == "" || now == p:
		return unplaced(noFolder)
	}
	// A person can type this name after write on.
	at := "the folder is " + path.Join(o.drive.Name, now) + " now, and "
	if o.drive.May(path.Join(now, "x")) {
		// They have done that, and something there is under way that has to be over first.
		return underWay{unplaced(at + "this goes there soon")}
	}
	from, to, id := o.drive.highest(ctx, p, now, id)
	if opened := o.openedAt(from, to); opened != "" {
		return o.drive.cannotFollow(p, from, o.isAt(from, id, to, opened))
	}
	return unplaced(at + "saving is not on there")
}

// adrift is the reason when even the top is not there any more. What is on is on by its address, and nobody can look for it above that.
func (d *Drive) adrift() error {
	return unplaced("nothing is at the address of " + d.Name + " any more. Somebody has renamed, moved or deleted it")
}

// openedAt returns where a folder is now that a person has opened for changes, when it went from one path to another, or a folder above it did.
func (o *outbox) openedAt(from, to string) string {
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, f := range o.open {
		if below(from, f) {
			return to + f[len(from):]
		}
	}
	return ""
}

// needless takes out the folders that are to be made again, and into which nothing belongs any more. mu is held.
func (o *outbox) needless() {
	for again := true; again; {
		again = false
		for _, some := range o.in {
			for _, d := range some {
				if d.remade && !d.going && d.to != nil && !d.to.busy && d.to.now() == "" && len(o.in[d.path]) == 0 {
					o.drop(d)
					// With it, the one above can be needless too.
					again = true
				}
			}
		}
	}
}

// same says whether a file on the server is the one that went out from here, to the last byte. A document of Office in which
// SharePoint has written something is not: then this one goes out again, and nothing in it depends on what the two are compared by.
func (o *outbox) same(ctx context.Context, p string, e Entry, data *os.File, size int64) (bool, error) {
	f := o.drive.openAt(p, e, new(Seen))
	f.plain = true
	defer f.Done()
	if e.Size != size {
		return false, nil
	}
	theirs := during{ctx, f}
	a, b := make([]byte, blockSize), make([]byte, blockSize)
	for off := int64(0); off < size; off += blockSize {
		n := int(min(blockSize, size-off))
		if _, err := theirs.ReadAt(a[:n], off); err != nil && !errors.Is(err, io.EOF) {
			return false, err
		}
		if _, err := data.ReadAt(b[:n], off); err != nil && !errors.Is(err, io.EOF) {
			return false, err
		}
		if !bytes.Equal(a[:n], b[:n]) {
			return false, nil
		}
	}
	return true, nil
}

// unmade says whether something waits for a folder above it that could not be made at the last try. mu is held.
func (o *outbox) unmade(p string) bool {
	for up := parent(p); up != ""; up = parent(up) {
		if d := o.at(up); d != nil && d.folder && d.to != nil && d.to.now() == "" && d.why != nil {
			return true
		}
	}
	return false
}

// Settle sends what is whole at once, also what failed before, and returns how much the server does not have when ctx ends or
// nothing more can go.
func (d *Drive) Settle(ctx context.Context) int {
	o := d.out.Load()
	if o == nil {
		return 0
	}
	o.mu.Lock()
	o.hurry++
	for _, all := range o.in {
		for _, d := range all {
			// Each gets one more try.
			d.next, d.why, d.refused = time.Time{}, nil, false
		}
	}
	for _, a := range o.aways {
		if a.verdict != nil {
			// So what waits for them begins anew too.
			a.verdict.stuck.Store(false)
		}
	}
	for from, l := range o.behindOf {
		l.next = time.Time{}
		o.behindOf[from] = l
	}
	// It can wait for a folder that has another name.
	o.regains()
	o.stir()
	o.mu.Unlock()
	if d.Others != nil {
		// It can be a file in another library that has failed, and whoever waits for that has to look again too.
		for _, one := range d.Others() {
			if other := one.out.Load(); other != nil && other != o {
				other.mu.Lock()
				other.stir()
				other.mu.Unlock()
			}
		}
	}
	began := time.Now()
	soon := time.NewTimer(awaited)
	defer soon.Stop()
	for {
		o.mu.Lock()
		moved, left, stuck := o.moved, 0, o.stuckBehind()
		for _, a := range o.aways {
			// It is about to move, or to be deleted once the new files of that program are there. If one of those has failed, that takes as
			// long as the next try, and nobody waits for that here.
			if v := a.verdict; a.backup || v != nil && !v.stuck.Load() && (v.next == nil || v.next.why == nil && !o.unmade(v.next.path)) {
				left++
			}
		}
		for _, all := range o.in {
			for _, d := range all {
				if err := o.may(d.path); err != nil && (d.to == nil || !d.to.busy) {
					// It could not be taken out of its folder when that was closed, and does not go anywhere.
					d.why, d.refused = err, true
					continue
				}
				waits := false
				d.mu.Lock()
				// What failed since is not tried again and again, and a file that is being written is not whole.
				switch {
				case d.settled:
				case d.to == nil:
					if d.ready && d.users == 0 && doubtful(path.Base(d.path)) {
						left++
					}
				case d.to.busy, d.going:
					left++
				case d.why == nil && (d.ready || d.folder) && !o.unmade(d.path):
					waits = true
				case errors.As(d.why, new(underWay)):
					// Whoever takes it there needs no longer than that.
					waits = time.Since(began) < awaited
				}
				d.mu.Unlock()
				if waits && o.behindWhat(stuck, d, d.path) == "" {
					left++
				}
			}
		}
		o.mu.Unlock()
		if left == 0 {
			break
		}
		select {
		case <-moved:
			continue
		case <-soon.C:
			continue
		case <-ctx.Done():
		}
		break
	}
	o.mu.Lock()
	o.hurry--
	o.mu.Unlock()
	return len(d.Changes())
}

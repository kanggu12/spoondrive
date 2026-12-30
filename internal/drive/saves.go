package drive

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

// Some programs delete a file to save it. They write the new version under another name first, delete the old one, and give the new
// one its name. Others delete the old one, and write it anew. Taken literally, the file would lose its history, its links and who
// may see it. So the first wait until it is clear what the program is about, and the second get the old one back out of the bin.

// verdict is what a file waits for that a program has deleted here.
type verdict struct {
	// next is what may take its place, or nil if it only waits for other new files of that program. tag is the version that was deleted, and
	// have what the program saw.
	next *draft
	tag  string
	have Entry
	// of says what the program may have made of it.
	of *source
	// files are those that had it open.
	files map[*File]bool
	// stuck is whether something that has to go out before that has failed, and waits for the next try.
	stuck atomic.Bool
	// goes is whether the request that deletes it is on its way. Nobody can take that back.
	goes bool
}

// recall is what is needed to get something back out of the recycle bin, and to know it again.
type recall struct {
	Bin string
	// Tag, Size and Modified are those of the version that was deleted.
	Tag      string
	Size     int64
	Modified time.Time
}

// is says whether this is the version that was deleted, back in its place. That counts as one more change. If there were others, somebody
// has saved it since, unless its size and its time say that nobody did.
func (r *recall) is(e Entry) bool {
	return turn(e.ETag) <= turn(r.Tag)+1 || e.Size == r.Size && e.Modified.Equal(r.Modified)
}

// thrown is a file that a program has just deleted.
type thrown struct {
	recall
	program int
	at      time.Time
}

// lately is how long after it was written a file can be what a delete waits for, when nobody knows which program deletes. A
// program goes on at once, and a person does not.
const lately = 5 * time.Second

// spare finds the new version for whose sake a program may be deleting a file, or nil. Each counts for one file only: a script
// that writes a list and deletes ten files means that. mu is held.
func (o *outbox) spare(p string, program int) (next *draft) {
	var at time.Time
	for name, d := range o.in[parent(p)] {
		d.mu.Lock()
		whole, touched := d.ready && !d.settled && !d.dead, d.touched
		d.mu.Unlock()
		if d.folder || !whole || d.pledged || d.was != nil || d.to != nil && (d.to.now() != "" || d.to.copied) || marks(name) || touched.Before(at) {
			continue
		}
		if program == 0 {
			if !scratch(name) || time.Since(touched) > lately {
				continue
			}
		} else if !d.programs[program] || time.Since(touched) > aside {
			continue
		}
		next, at = d, touched
	}
	return next
}

// marks says whether a file with this name never becomes another one: it says that a program has a file open, or how a folder looks.
func marks(name string) bool {
	low := strings.ToLower(name)
	return strings.HasPrefix(low, "~$") || strings.HasPrefix(low, ".~lock.") || strings.HasPrefix(low, "._") || strings.HasPrefix(low, ".#") ||
		low == ".ds_store" || low == "thumbs.db" || low == "desktop.ini"
}

// waitsFor puts a file out of the way that a program deletes, if that program may be about to save it. It says whether it did.
func (o *outbox) waitsFor(ctx context.Context, until time.Time, p string, have Entry, tag string) (bool, error) {
	of := o.source(ctx, p)
	o.mu.Lock()
	some := o.spare(p, asks(ctx)) != nil
	o.mu.Unlock()
	if !some {
		return false, nil
	}
	// What there is now counts, whatever becomes of it until the new version is through.
	_ = o.copiesOf(ctx, until, of, nil, false)
	o.mu.Lock()
	defer o.mu.Unlock()
	next := o.spare(p, asks(ctx))
	if next == nil {
		return false, nil
	}
	err := o.putsOff(ctx, until, p, have, &verdict{next: next, tag: tag, of: of})
	return err == nil, err
}

// putOff counts what is deleted only after other files have gone out, and how much of that this program has deleted. mu is held.
func (o *outbox) putOff(program int) (all, own int) {
	for _, a := range o.aways {
		if a.verdict == nil || a.verdict.next != nil {
			continue
		}
		all++
		if a.verdict.of.program == program {
			own++
		}
	}
	return all, own
}

// putsOff hides a file that a program deletes, and goes on with that behind the scenes. mu is held, and free meanwhile.
func (o *outbox) putsOff(ctx context.Context, until time.Time, p string, have Entry, v *verdict) error {
	if err := o.rests(ctx, until, p, have); err != nil {
		return err
	}
	v.have = have
	v.have.draft = nil
	if have.draft == nil {
		v.files = o.opened(p, have)
	}
	for f := range v.files {
		f.gone.Store(true)
	}
	if v.next != nil {
		v.next.pledged = true
	}
	// A listing out of an index has no tags.
	have.ETag = cmp.Or(have.ETag, v.tag)
	d := o.putAside(have.draft, p, have, asks(ctx))
	// There is no other name under which anybody finds it. Whoever has it open can write to it, and that counts if the file stays.
	o.take(d)
	a := o.aways[p]
	a.verdict = v
	go o.judge(context.WithoutCancel(ctx), p, a)
	return nil
}

// unsure says at the end of the drive which files a program has deleted, and SharePoint may have still. Nothing is deleted after another
// start because of an order from before it.
func (o *outbox) unsure() {
	if o == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, p := range slices.Sorted(maps.Keys(o.aways)) {
		if o.aways[p].verdict != nil {
			o.tell("%s can still be on SharePoint. The drive went down while it was being deleted", p)
		}
	}
}

// judge waits until it is clear what became of the new version, and deletes the old one only then.
func (o *outbox) judge(ctx context.Context, p string, a *absent) {
	v := a.verdict
	o.mu.Lock()
	defer o.mu.Unlock()
	defer func() {
		if !a.d.here && !a.back {
			// One that is back is what it was before, and can wait here for another deletion by now, or be open without a name.
			o.bury(a.d)
		}
	}()
	for until := a.at.Add(aside); v.next != nil; {
		if o.aways[p] != a {
			// Its place is taken, and what was there is the version before that.
			return
		}
		next := v.next
		next.mu.Lock()
		settled, dead, ready := next.settled, next.dead, next.ready
		next.mu.Unlock()
		if err := o.mayTake(p); err != nil {
			o.unhide(p, a, err)
			return
		}
		if dead || settled && next.to != nil {
			// The new one is a file of its own, or the program has deleted that too.
			break
		}
		if left := time.Until(until); left <= 0 {
			// A program that writes much has others before this one. With one that SharePoint does not take the wait is over.
			queued := next.to != nil && ready && !next.refused && time.Since(a.at) < patient
			if !queued && (next.to == nil || !next.to.busy) {
				o.unhide(p, a, errors.New("the program did not finish saving"))
				return
			}
			if queued && !next.rush.Load() {
				next.rush.Store(true)
				o.kick()
			}
			// A large one takes its time.
			until = time.Now().Add(lately)
		}
		_ = o.pause(ctx, until, o.moved, nil)
	}
	o.mu.Unlock()
	// The program went on long ago, and has heard that the file is deleted. It is better late than there again. But the folder stays where
	// it is until then, and so all of this takes no longer than that.
	until := a.at.Add(patient)
	if least := time.Now().Add(awaited); until.Before(least) {
		until = least
	}
	err := o.copies(ctx, until, v.of, func(failed bool) {
		if v.stuck.Swap(failed) != failed {
			// The locks of two libraries are never held together, and this can be about a file in another one.
			go func() {
				o.mu.Lock()
				defer o.mu.Unlock()
				o.stir()
			}()
		}
	})
	if err == nil {
		until = time.Now().Add(awaited)
		o.mu.Lock()
		// Whatever is being deleted or moved there is through before the look at the place, and not after it.
		err = o.clears(ctx, until, p)
		taken := o.aways[p] != a
		o.mu.Unlock()
		if taken {
			// Somebody has saved a new version meanwhile, and that may be on the server by now.
			o.mu.Lock()
			return
		}
	}
	if err == nil {
		_, err = o.recycle(ctx, until, p, v.have, v.tag, a)
	}
	if errors.Is(err, ErrLocked) {
		err = o.whose(ctx, p, err, 1)
	}
	o.mu.Lock()
	switch {
	case o.aways[p] != a:
	case err == nil || errors.Is(err, ErrNotFound):
		delete(o.aways, p)
		// Whoever deletes the folder waits for this.
		o.stir()
	default:
		o.unhide(p, a, err)
	}
}

// vacates waits until a file is gone that is deleted here and still there on the server, for something else that is to get its name. A program
// has heard that nothing is there. mu is held, and free meanwhile.
func (o *outbox) vacates(ctx context.Context, p string) error {
	for until := time.Now().Add(awaited); ; {
		a := o.aways[p]
		switch {
		case a == nil:
			return nil
		case a.verdict == nil:
			return errMoving
		}
		if err := o.pause(ctx, until, o.moved, errGoing); err != nil {
			return err
		}
	}
}

// unhide shows a file again that was not deleted or moved after all, and has a person hear why, if there is a reason. mu is held.
func (o *outbox) unhide(p string, a *absent, why error) {
	delete(o.aways, p)
	defer o.stir()
	if why != nil && a.verdict != nil && o.at(p) == nil && (a.d.users > 0 || !a.d.rested()) {
		// A program goes on with it, or has written to it meanwhile. It goes where it went before.
		a.d.was = nil
		a.back = true
		if a.there.ETag != "" && a.d.to.now() != a.there.ETag {
			// Whoever has written to it had this version open, whatever the program that deleted it goes by.
			a.d.mu.Lock()
			a.d.to = &target{tag: a.there.ETag, was: a.there}
			a.d.mu.Unlock()
		}
		o.put(a.d)
	}
	if v := a.verdict; v != nil && len(v.files) > 0 {
		number := o.drive.number(p, v.have)
		if o.files[number] == nil {
			o.files[number] = map[*File]bool{}
		}
		for f := range v.files {
			f.gone.Store(false)
			o.files[number][f] = true
		}
	}
	if why == nil {
		return
	}
	if a.verdict != nil && errors.Is(why, ErrStays) {
		// It could be deleted when a program did that, and somebody has turned that off since, or the brake has.
		why = errTurned
	}
	o.tell("%s is there again: %v", p, why)
	o.trouble(Trouble{Path: p, Stays: why.Error(), Move: a.backup})
}

// untaken returns what a program gave another name to instead, when it could not give it the name of a file that waits for that.
func (o *outbox) untaken(from, to string, why error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if a := o.aways[to]; a != nil && a.verdict != nil && a.verdict.next != nil && a.verdict.next == o.at(from) {
		o.unhide(to, a, why)
	}
}

// away finds the name of a file that a program put out of the way, in any case. What it saves there is the next version of that.
func (o *outbox) away(p string) string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.awayAs(p)
}

// awayAs is away for who holds mu.
func (o *outbox) awayAs(p string) string {
	if o.aways[p] == nil && o.at(p) == nil {
		for at := range o.aways {
			if strings.EqualFold(at, p) && parent(at) == parent(p) {
				return at
			}
		}
	}
	return p
}

// place is where a new file goes. If one of its programs has just deleted the one that was there, that is to come back first.
// another is whether it is no next version of one that the program has read. mu is held.
func (o *outbox) place(p string, another bool, programs ...int) *target {
	t := &target{}
	if was, there := o.thrown[p]; there && time.Since(was.at) < aside && slices.Contains(programs, was.program) {
		t.back = &was.recall
	}
	for _, v := range o.views[p] {
		// What has arrived of the last one after all is from here too, and nobody else's.
		t.tried, t.unheard = append(t.tried, v.tried...), append(t.unheard, v.unheard...)
	}
	if g := o.ghosts[p]; g != nil && len(t.tried) == 0 {
		// The same, when nobody knows which program that was.
		t.tried, t.unheard = slices.Clone(g.Tried), slices.Clone(g.Unheard)
	}
	if t.back == nil && !another && !slices.ContainsFunc(programs, func(program int) bool { return o.shut[p][program] }) {
		// What a file manager puts here is what a person has chosen, and no next version.
		programs = slices.DeleteFunc(slices.Clone(programs), func(program int) bool { return program == 0 || o.browses(program) })
		v := o.own(p, programs)
		if v == nil || v.past || guid(v.ETag) == "" {
			return t
		}
		if gone, ours := o.tombs[p]; !ours || gone.another(guid(v.ETag)) {
			t.after, t.afterOf = v.Entry, v.of
		}
	}
	return t
}

func (t *target) recalls() *recall {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.back
}

// recalled notes that there is nothing to get back any more.
func (t *target) recalled() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.back = nil
}

// recall gets back what a program deleted right before it wrote a new file there, so that this is the next version of it. When that
// is not possible, the file goes out as a new one.
func (o *outbox) recall(j job) error {
	back := j.to.recalls()
	if back == nil {
		return nil
	}
	ctx := context.Background()
	is := func(e Entry) bool { return !e.Folder && guid(e.ETag) == guid(back.Tag) }
	now, err := o.remote.Stat(ctx, j.path)
	if errors.Is(err, ErrNotFound) && j.to.now() == "" && o.remover != nil {
		why := o.remover.Restore(ctx, back.Bin)
		if now, err = o.remote.Stat(ctx, j.path); errors.Is(err, ErrNotFound) && why != nil && !refused(why) {
			// It can still work.
			return why
		}
		if err == nil && is(now) && o.drive.Brake != nil {
			o.drive.Brake.Give()
		}
		if errors.Is(err, ErrNotFound) {
			o.tell("%s goes to SharePoint as a new file, since the old one did not come back out of the recycle bin: %v", j.path, why)
		}
	}
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	j.to.recalled()
	if err != nil || !is(now) {
		// What somebody else put there is dealt with like any other.
		return nil
	}
	if j.to.now() == "" && back.is(now) {
		// If somebody else has saved it already, both are kept.
		j.to.set(now.ETag, "")
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	delete(o.tombs, j.path)
	delete(o.thrown, j.path)
	return nil
}

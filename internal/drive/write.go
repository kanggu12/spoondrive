package drive

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/kanggu12/spoondrive/internal/place"
	"github.com/kanggu12/spoondrive/internal/system"
)

// join has an open file be about a draft from now on. The lock of the file and that of the outbox are held.
func (f *File) join(d *draft) {
	f.draft = d
	if d.users++; !d.here {
		d.out.loose[d] = true
	}
	if !f.reads {
		d.hands++
	}
	if f.wrote {
		d.by(f.who, true)
	}
}

// numbered returns the number of the file, by which its draft is found. The lock of the file is held.
func (f *File) numbered() uint64 {
	if f.number == 0 {
		f.number = f.drive.number(f.here().path, f.here().entry)
	}
	return f.number
}

// local returns the draft that an open file is about, or nil while the file is as it is on the server.
func (f *File) local() *draft {
	o := f.drive.out.Load()
	if o == nil {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.draft != nil || f.plain {
		return f.draft
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	d := f.aside.Load()
	if d == nil || d.dead {
		d = o.numbers[f.numbered()]
	}
	if d != nil {
		f.join(d)
	}
	return f.draft
}

// Shared has this file and all others that are open for the same version be one: what is written to one of them is in all of
// them from then on. The system keeps parts of a file for all programs together, and without this one that opened it earlier
// could get these for the start of it and the old version for the rest.
func (f *File) Shared() *File {
	o := f.drive.out.Load()
	if o == nil || f.local() != nil {
		return f
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	o.mu.Lock()
	defer o.mu.Unlock()
	switch d := o.numbers[f.numbered()]; {
	case f.draft != nil:
	case d != nil:
		f.join(d)
	default:
		if o.files[f.number] == nil {
			o.files[f.number] = map[*File]bool{}
		}
		o.files[f.number][f] = true
	}
	return f
}

// gather has everybody who has a file open see what is written to it from now on.
func (o *outbox) gather(number uint64) {
	o.mu.Lock()
	all := o.files[number]
	delete(o.files, number)
	o.mu.Unlock()
	for f := range all {
		f.local()
	}
}

// follow has everybody who has a file open that a program put out of the way stay with it, under its new name.
func (o *outbox) follow(all map[*File]bool, d *draft) {
	for f := range all {
		f.aside.Store(d)
		f.local()
	}
}

// opened takes out who has a version of a file open, and not changed yet. mu is held.
func (o *outbox) opened(p string, e Entry) map[*File]bool {
	number := o.drive.number(p, e)
	all := o.files[number]
	delete(o.files, number)
	return all
}

// inHand says whether a program has a file open in any version, and can write to that. one is what is here of the file, or nil. mu is held.
func (o *outbox) inHand(p string, one *draft) bool {
	if one != nil && one.hands > 0 {
		return true
	}
	for d := range o.loose {
		if d.hands > 0 && !d.dead && strings.EqualFold(d.path, p) {
			return true
		}
	}
	for _, all := range o.files {
		for f := range all {
			if !f.reads && strings.EqualFold(f.here().path, p) {
				return true
			}
		}
	}
	return false
}

// edits is edit for a program that writes. If that fails and the program goes on all the same, its file has a hole.
func (f *File) edits(ctx context.Context, keep bool, from int64) (*draft, error) {
	d, err := f.edit(ctx, keep, from)
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case err != nil:
		if ctx.Err() == nil {
			f.failed = err
		}
		return nil, err
	case f.failed != nil && keep:
		d.mu.Lock()
		d.broken = f.failed
		d.mu.Unlock()
	}
	f.failed = nil
	return d, nil
}

// edit makes the draft of a file that somebody is about to change, and from is where that begins. Without keep, what is in the file
// does not matter.
func (f *File) edit(ctx context.Context, keep bool, from int64) (*draft, error) {
	if d := f.local(); d != nil {
		f.mu.Lock()
		who, wrote, p := f.who, f.wrote, f.here().path
		f.mu.Unlock()
		if wrote || keep && from >= d.entry().Size {
			// All that is in it stays, whoever has seen that.
			return d, nil
		}
		if err := d.out.agree(ctx, p, who); err != nil {
			return nil, err
		}
		n, err := f.apart(ctx, d, keep)
		if n == nil && err == nil {
			return d, nil
		}
		d.unused()
		return n, err
	}
	d, err := f.begin(ctx, keep, from)
	if err == nil {
		d.out.gather(f.number)
	}
	return d, err
}

func (f *File) begin(ctx context.Context, keep bool, from int64) (*draft, error) {
	o := f.drive.out.Load()
	if o == nil {
		return nil, ErrClosed
	}
	f.mu.Lock()
	number, plain, view, who, since := f.numbered(), f.plain, f.view, f.who, f.opened
	f.mu.Unlock()
	if plain {
		return nil, ErrClosed
	}
	o.mu.Lock()
	for {
		if err := o.still(ctx, f.here().path); err != nil {
			o.mu.Unlock()
			return nil, err
		}
		other := o.starting[number]
		if other == nil {
			break
		}
		// Another program is at it.
		o.mu.Unlock()
		select {
		case <-other.done:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		o.mu.Lock()
	}
	if o.numbers[number] != nil {
		o.mu.Unlock()
		return f.edit(ctx, keep, from)
	}
	if err := o.may(f.here().path); err != nil {
		o.mu.Unlock()
		return nil, err
	}
	done := make(chan struct{})
	o.starting[number] = &starting{f.here().path, done}
	d := o.newDraft(f.here().path)
	d.number, d.ofServer, d.whose = number, true, guid(f.here().entry.ETag)
	_, unseen := f.drive.unseen(f.here().path, f.here().entry, since)
	switch {
	case view != nil:
		d.to = &target{tag: f.here().entry.ETag, was: f.here().entry}
		if v := view.last(); v.is(f.here().entry) {
			// Otherwise something from here has taken its place since then, and this does not go on from that.
			d.to.of = v.of
		}
	case keep && (from >= f.here().entry.Size || o.own(f.here().path, []int{who}) == nil && !unseen):
		// What is there now stays in it, whoever has seen that.
		d.to = &target{tag: f.here().entry.ETag, was: f.here().entry}
	default:
		// Some programs write all of a file before they cut off the rest of the old one.
		d.to = o.takes(f.here().path, f.here().entry, since, who)
	}
	fits := d.to.tag == f.here().entry.ETag
	o.mu.Unlock()
	defer func() {
		o.mu.Lock()
		delete(o.starting, number)
		o.mu.Unlock()
		close(done)
	}()

	if d.to.tag == "" {
		tag, err := o.named(ctx, f.here().path, f.here().entry)
		if err != nil {
			return nil, err
		}
		if tag == outdated && keep {
			f.drive.forget(f.here().path)
			return nil, ErrChanged
		}
		d.to.tag = tag
	}
	d.io.Lock()
	defer d.io.Unlock()
	data, id, err := o.fresh()
	if err != nil {
		return nil, err
	}
	d.data, d.id = data, id
	if keep {
		var name string
		tag := f.here().entry.ETag
		if fits {
			tag = d.to.tag
		}
		if name, err = o.fetch(ctx, data, f.here().path, f.here().entry); err == nil && name != "" && name != tag {
			// What came is another version than the one that was opened. It can have the same size.
			if tag, err = o.named(ctx, f.here().path, f.here().entry); err == nil && tag == outdated {
				f.drive.forget(f.here().path)
				err = ErrChanged
			}
		}
		if err == nil {
			d.size = f.here().entry.Size
			if fits {
				of, _ := sum(data, d.size)
				d.to.set(tag, of)
			}
		}
	}
	if err == nil {
		err = d.begin()
	}
	if err != nil {
		d.erase()
		d.empty()
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	o.mu.Lock()
	defer o.mu.Unlock()
	a := o.aways[f.here().path]
	// The listing that the file was opened from need not have had a tag.
	same := a != nil && (a.verdict != nil && a.verdict.files[f] || a.there.ETag != "" && alike(f.here().entry, a.there))
	if same && !a.d.dead {
		// A program put it out of the way in the meantime, and what is written now goes with it.
		f.aside.Store(a.d)
	}
	if one := f.aside.Load(); f.draft != nil || one != nil && !one.dead {
		if f.draft == nil {
			f.join(one)
		}
		d.erase()
		d.empty()
		return f.draft, nil
	}
	switch {
	case f.gone.Load() || a != nil && (same || f.aside.Load() != nil):
		// A program here has deleted it or put another file in its place, and this one is only there for whoever has it open. If that was
		// another version, somebody else has saved it since it was opened here, and this is like any other work of two.
		d.to, d.dead = nil, true
		d.erase()
	case a == nil && o.at(f.here().path) == nil:
		o.put(d)
	default:
		// Somebody else changed it after it was opened here, and another program here goes on from that. Nothing will ever come
		// back to this version, so the number stays.
		d.ofServer = false
		if d.by(who, true); view != nil {
			o.apart(d, f.here().path, view.last())
		} else {
			o.differs(d, f.here().path)
		}
	}
	f.join(d)
	return d, nil
}

// named asks for the tag of a file that a listing had without one. It is outdated when the server has another version now.
func (o *outbox) named(ctx context.Context, p string, e Entry) (string, error) {
	now, err := o.remote.Stat(ctx, p)
	if err != nil {
		return "", err
	}
	if now.Size != e.Size || !now.Modified.Equal(e.Modified) {
		return outdated, nil
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.tagged(p, now)
	return now.ETag, nil
}

// differs gives a draft a name of its own next to a file, because somebody else has changed that too. mu is held.
func (o *outbox) differs(d *draft, p string) {
	name := o.free(p, "conflict", time.Now())
	o.tell("%s was changed on SharePoint meanwhile. What was saved here is now %s", p, path.Base(name))
	o.trouble(Trouble{Path: p, Kept: path.Base(name)})
	o.move(d, name, &target{})
}

// fetch writes a version of a file on the server into a file here, and returns what the server calls it.
func (o *outbox) fetch(ctx context.Context, to io.Writer, p string, e Entry) (string, error) {
	from := o.drive.openAt(p, e, new(Seen))
	from.plain = true
	defer from.Done()
	n, err := io.CopyBuffer(struct{ io.Writer }{to}, struct{ io.Reader }{io.NewSectionReader(during{ctx, from}, 0, e.Size)}, make([]byte, blockSize))
	if err == nil && n != e.Size {
		err = ErrChanged
	}
	return from.seen.name(), err
}

// during reads a file for as long as somebody wants it.
type during struct {
	ctx context.Context
	f   *File
}

func (r during) ReadAt(buf []byte, off int64) (int, error) { return r.f.ReadAt(r.ctx, buf, off) }

// readAt reads what a draft has in it.
func (d *draft) readAt(ctx context.Context, buf []byte, off int64) (int, error) {
	d.io.RLock()
	if d.from == nil && d.data == nil {
		// Nobody had it open for a while.
		d.io.RUnlock()
		d.io.Lock()
		if d.from == nil {
			if err := d.opened(); err != nil {
				d.io.Unlock()
				return 0, err
			}
		}
		d.io.Unlock()
		d.io.RLock()
	}
	if from := d.from; from != nil {
		// This takes as long as the network does, and nobody else waits for that.
		d.io.RUnlock()
		return from.ReadAt(ctx, buf, off)
	}
	defer d.io.RUnlock()
	if d.data == nil {
		return 0, ErrChanged
	}
	d.mu.Lock()
	size := d.size
	d.mu.Unlock()
	if off >= size {
		return 0, io.EOF
	}
	n, err := d.data.ReadAt(buf[:min(int64(len(buf)), size-off)], off)
	if err == nil && n < len(buf) {
		err = io.EOF
	}
	return n, err
}

// aside has what a program writes now go into another file. The one from before stays, because it is being sent, or because it is all that
// there is of a version that was saved. Unless anew, the new one begins with the same in it. io is held.
func (d *draft) aside(anew bool) error {
	data, id, err := d.out.fresh()
	if err != nil {
		return err
	}
	if !anew {
		if _, err = d.data.Seek(0, io.SeekStart); err == nil {
			_, err = io.Copy(data, d.data)
		}
		if err != nil {
			data.Close()
			_ = system.Remove(d.out.file(id))
			return err
		}
	}
	d.shut()
	d.mu.Lock()
	ready := d.ready
	d.mu.Unlock()
	if anew && ready {
		// Whoever wrote this one was done with it, and somebody else begins. Nobody needs the one before it then.
		d.spent()
	}
	if d.spare == nil {
		d.mu.Lock()
		d.spare = &spare{id: d.id, size: d.size, modified: d.modified, touched: d.touched}
		d.mu.Unlock()
	} else if d.id != d.sends {
		// The disk never took the record about this one, and still has that of the one before it.
		_ = system.Remove(d.out.file(d.id))
	}
	d.data, d.id = data, id
	return nil
}

// change does something to what a draft has in it. anew is whether nothing of that stays.
func (d *draft) change(ctx context.Context, anew bool, do func() error) (err error) {
	defer func() {
		if err != nil && ctx.Err() == nil {
			// The program can go on after that, and something of what it wrote is missing then.
			d.mu.Lock()
			d.broken = err
			d.mu.Unlock()
		}
	}()
	if err := d.bring(ctx); err != nil {
		return err
	}
	d.io.Lock()
	defer d.io.Unlock()
	if err := d.out.stillOpen(d); err != nil {
		return err
	}
	if err := d.opened(); err != nil {
		return err
	}
	d.mu.Lock()
	sealed, ready, settled := d.sealed, d.ready, d.settled
	d.mu.Unlock()
	had := d.id
	if sealed || anew && ready && !settled {
		if err := d.aside(anew); err != nil {
			return err
		}
	}
	if sealed || ready || settled {
		d.mu.Lock()
		d.sealed, d.ready, d.settled = false, false, false
		d.mu.Unlock()
		d.untold = true
	}
	if d.untold {
		// If everything ends now, the next run has to know that this is half a file.
		if err := d.note(); err != nil {
			if ready || settled {
				// Nothing has changed yet, and it is as whole as before.
				switch {
				case d.id == had:
				case d.spare != nil && d.spare.id == had:
					d.shut()
					_ = system.Remove(d.out.file(d.id))
					d.mu.Lock()
					d.id, d.spare = had, nil
					d.mu.Unlock()
				case anew:
					// Not this one: the disk has only the version before it, and did not take this one either.
					return err
				default:
					sealed = false
				}
				d.mu.Lock()
				d.sealed, d.ready, d.settled = sealed, ready, settled
				d.mu.Unlock()
				d.untold = false
			}
			return err
		}
		d.untold = false
		d.out.returns(d)
	}
	// An upload that broke off had other contents.
	d.part = Part{}
	err = do()
	now := time.Now()
	d.mu.Lock()
	d.modified, d.touched = now, now
	d.writes++
	d.mu.Unlock()
	return err
}

// stillOpen says whether a program may go on writing to a draft. Its folder can have been closed since it was opened, and what
// was in it is somewhere else then, also when the folder is open again.
func (o *outbox) stillOpen(d *draft) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if d.closed {
		return ErrClosed
	}
	return o.may(d.path)
}

// returns has a draft be found again that gave way to a newer version on the server, as somebody goes on writing to it.
func (o *outbox) returns(d *draft) {
	o.mu.Lock()
	defer o.mu.Unlock()
	switch {
	case d.dead:
	case d.here:
		o.kick()
	case o.aways[d.path] != nil && o.aways[d.path].d == d:
		// It is deleted as far as anybody here knows. What is written to it counts only if it stays.
	case o.at(d.path) == nil && o.aways[d.path] == nil:
		// It takes the way of every file that somebody else changed meanwhile, and gets a name of its own there.
		o.put(d)
	case d.to != nil && d.to.now() != "":
		o.apart(d, d.path, o.began(d, d.path, d.to.now(), d.to.contents()))
	default:
		o.differs(d, d.path)
	}
}

// bring makes sure that the contents are here.
func (d *draft) bring(ctx context.Context) error {
	d.io.RLock()
	from := d.from
	d.io.RUnlock()
	if from == nil {
		return nil
	}
	data, id, err := d.out.fresh()
	if err != nil {
		return err
	}
	_, err = d.out.fetch(ctx, data, from.here().path, from.here().entry)
	d.io.Lock()
	defer d.io.Unlock()
	d.out.mu.Lock()
	unused := d.users == 0
	over := d.dead && unused
	d.out.mu.Unlock()
	if err != nil || d.from == nil || over {
		// Without it, or somebody else was faster, or it has ended meanwhile and nobody would ever delete this.
		data.Close()
		_ = system.Remove(d.out.file(id))
		return err
	}
	d.data, d.id = data, id
	d.mu.Lock()
	d.from = nil
	d.mu.Unlock()
	if unused {
		// Without a network it can wait here for days. Whoever wants something of it opens it again.
		defer d.shut()
	}
	return d.note()
}

// whole notes that nobody is in the middle of writing, and has it all on the disk before it returns.
func (d *draft) whole() error {
	d.io.RLock()
	d.mu.Lock()
	done, writes, broken := d.ready || d.settled || d.sealed || d.dead, d.writes, d.broken
	d.mu.Unlock()
	if done || broken != nil || d.data == nil {
		d.io.RUnlock()
		return broken
	}
	// A power cut would otherwise leave a file of the right length with nothing in it. The disk takes the record in the same
	// moment, and that gets its name after both are there.
	r, _ := d.recordAs(true)
	r.Touched = time.Now()
	touched := r.Touched
	first, err := json.Marshal(r)
	if err != nil {
		d.io.RUnlock()
		return err
	}
	synced := make(chan error, 1)
	go func() { synced <- d.out.sync(d.data) }()
	p, err := place.Prepare(d.out.file(d.key), first)
	err = errors.Join(err, <-synced)
	d.io.RUnlock()
	if err != nil {
		if p != nil {
			p.Drop()
		}
		return err
	}
	d.io.Lock()
	defer d.io.Unlock()
	d.mu.Lock()
	if d.writes != writes || d.sealed || d.settled {
		// Another program wrote meanwhile, and it says when it is done.
		d.mu.Unlock()
		p.Drop()
		return nil
	}
	// The disk can take long. Only now the program goes on, and it may be about to give the file another name.
	d.ready, d.touched = true, time.Now()
	d.mu.Unlock()
	// It can have got another name meanwhile.
	r, needed := d.record()
	r.Touched = touched
	last, err := json.Marshal(r)
	if err == nil && needed && bytes.Equal(last, first) {
		err = d.noted(p, last)
	} else {
		p.Drop()
		err = d.note()
	}
	if err != nil {
		return err
	}
	d.untold = false
	d.mu.Lock()
	d.touched = time.Now()
	d.mu.Unlock()
	o := d.out
	o.mu.Lock()
	defer o.mu.Unlock()
	// What went wrong before was about the version before.
	d.anew()
	o.kick()
	return nil
}

// WriteAt writes into the file, here and not on the server. The first time it takes as long as it takes to read all of it.
func (f *File) WriteAt(ctx context.Context, buf []byte, off int64) (n int, err error) {
	d, err := f.edits(ctx, true, off)
	if err != nil {
		return 0, err
	}
	who := f.changes()
	err = d.change(ctx, false, func() (err error) {
		n, err = d.data.WriteAt(buf, off)
		d.has(who, false)
		d.mu.Lock()
		d.size = max(d.size, off+int64(n))
		d.mu.Unlock()
		return err
	})
	return n, err
}

// Truncate makes the file so long.
func (f *File) Truncate(ctx context.Context, size int64) error {
	d, err := f.edits(ctx, size > 0, 0)
	if err != nil {
		return err
	}
	who := f.changes()
	return d.change(ctx, size == 0, func() error {
		if err := d.data.Truncate(size); err != nil {
			return err
		}
		d.mu.Lock()
		if d.size = size; size == 0 {
			// The program begins anew.
			d.broken = nil
		}
		d.mu.Unlock()
		d.has(who, size == 0)
		return nil
	})
}

// has notes that something of a program is in the file now, and nothing of others if that program has cut it off at the start. Another
// one can do that between two writes, and so each write says it. io is held, so that this is in the order of what is in the file.
func (d *draft) has(program int, alone bool) {
	d.out.mu.Lock()
	defer d.out.mu.Unlock()
	if alone {
		d.empties(program)
	}
	d.by(program, true)
}

// changes notes that a program writes through this file, and not only reads. It returns which one.
func (f *File) changes() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	if d := f.draft; !f.wrote && d != nil {
		d.out.mu.Lock()
		d.by(f.who, true)
		if d.to != nil && d.to.copied && f.here().path == d.path {
			// The program has opened the copy, and not the file that this was to be. Perhaps somebody brings the two together there.
			d.to.mixed = true
		}
		d.out.mu.Unlock()
	}
	f.wrote = true
	return f.who
}

// Sync is called when a program wants to be sure that a file is saved, whoever wrote it.
func (f *File) Sync() error {
	if d := f.local(); d != nil {
		return d.whole()
	}
	return nil
}

// Flush is called when a program closes the file. What was written through it is on the disk after that, and goes to the server
// soon.
func (f *File) Flush() error {
	f.mu.Lock()
	d, wrote := f.draft, f.wrote
	f.mu.Unlock()
	if d == nil || !wrote {
		return nil
	}
	return d.whole()
}

// Closes is Flush on a system on which a program can close the file and still have it open another way. A shell that writes the output of
// a command into a file does that before the command has written anything. If a version before this one is only here, an empty file does
// not take its place yet. It does when the last of them has closed it, and leave sees to that.
func (f *File) Closes() error {
	f.mu.Lock()
	d, wrote := f.draft, f.wrote
	f.mu.Unlock()
	if d == nil || !wrote {
		return nil
	}
	if is, err := d.blank(); is {
		return err
	}
	return d.whole()
}

// blank says whether there is nothing yet in a file that takes the place of a version which only this computer has.
func (d *draft) blank() (is bool, err error) {
	d.io.RLock()
	defer d.io.RUnlock()
	d.mu.Lock()
	defer d.mu.Unlock()
	done := d.ready || d.settled || d.sealed || d.dead
	return d.spare != nil && d.data != nil && d.size == 0 && !done, d.broken
}

// replaced deletes the version before this one once a program is done with the new one, and not only one of the commands in a shell.
func (d *draft) replaced() {
	d.io.Lock()
	defer d.io.Unlock()
	d.mu.Lock()
	ready := d.ready
	d.mu.Unlock()
	if ready {
		d.outlived()
	}
}

// outlived lets go of the version before this one, which is whole. io is held.
func (d *draft) outlived() {
	d.mu.Lock()
	leaving := d.spare != nil && d.spare.id == d.sends
	d.mu.Unlock()
	d.spent()
	if leaving {
		// It is on its way still, and goes from the disk after that. If the drive ends sooner, the next start must not take it for one that
		// somebody wants. In all other cases the record still names it, and nobody minds that it is not there.
		_ = d.note()
	}
}

// lets notes that f, one of the files which are about a draft, is not open any more. mu is held.
func (o *outbox) lets(d *draft, f *File) {
	d.left = time.Now()
	if !f.reads {
		d.hands--
	}
	if d.users--; d.users > 0 {
		return
	}
	delete(o.loose, d)
	d.mu.Lock()
	if d.ready || d.settled {
		// Nothing came after what could not be written, and the version before that is whole.
		d.broken = nil
	}
	d.mu.Unlock()
	if a := o.aways[d.path]; !d.here && (a == nil || a.d != d || a.verdict == nil) {
		// One whose deletion waits can be there again, with all that was written to it. Whoever decides that buries it.
		o.bury(d)
	}
}

// leave notes that a file which is about a draft is not open any more.
func (f *File) leave() {
	// What a program wrote through its memory can come after it closed the file.
	err := f.Flush()
	f.mu.Lock()
	d, number, wrote := f.draft, f.number, f.wrote
	f.draft, f.plain = nil, true
	f.mu.Unlock()
	if d != nil && wrote {
		d.replaced()
	}
	o := f.drive.out.Load()
	if o != nil {
		o.mu.Lock()
		o.overlooked(f)
		if number != 0 {
			if delete(o.files[number], f); len(o.files[number]) == 0 {
				delete(o.files, number)
			}
		}
		if a := o.aways[f.here().path]; a != nil && a.verdict != nil {
			// It is hidden. If it is there again later, this one does not have it open any more, whether it has written to it or not.
			delete(a.verdict.files, f)
		}
		o.mu.Unlock()
	}
	if d == nil {
		return
	}
	if err != nil {
		o.tell("%s was not saved on this disk: %v", d.entry().Name, err)
	}
	o.mu.Lock()
	o.lets(d, f)
	o.mu.Unlock()
	d.unused()
}

// Spelled returns a path as it is written here, for a system on which programs write names in any case. What is not there stays
// as it is, and so does all that is not in a folder that is open for changes: the server takes it in any case too, and only
// what is kept here goes by the exact name. An old path stays the old path: what it leads to is found out with every request, and only once.
func (d *Drive) Spelled(ctx context.Context, p string) string {
	led := d.leads(ctx, p)
	right := d.spelt(ctx, led)
	if led == p {
		return right
	}
	// What both have at the end is below the folder that has another name now.
	old, now, names := strings.Split(p, "/"), strings.Split(led, "/"), strings.Split(right, "/")
	for i := 1; i <= min(len(old), len(now)) && old[len(old)-i] == now[len(now)-i]; i++ {
		old[len(old)-i] = names[len(names)-i]
	}
	return strings.Join(old, "/")
}

// spelt is Spelled for a path on the server.
func (d *Drive) spelt(ctx context.Context, p string) string {
	o := d.out.Load()
	if o == nil {
		return p
	}
	o.mu.Lock()
	open := o.open
	o.mu.Unlock()
	names := strings.Split(p, "/")
	for _, f := range open {
		var at []string
		if f != "" {
			at = strings.Split(f, "/")
		}
		if len(names) < len(at) || !slices.EqualFunc(names[:len(at)], at, strings.EqualFold) {
			continue
		}
		for i, name := range names[len(at):] {
			right, found := d.spelled(ctx, f, name)
			if f = path.Join(f, right); !found {
				return path.Join(append([]string{f}, names[len(at)+i+1:]...)...)
			}
		}
		return f
	}
	return p
}

// spelled finds one name in a folder.
func (d *Drive) spelled(ctx context.Context, folder, name string) (string, bool) {
	// Nearly all programs write a name as a listing had it.
	if _, err := d.entry(ctx, path.Join(folder, name), recent); err == nil {
		return name, true
	}
	all, _, err := d.shown(ctx, folder, recent)
	if err != nil {
		return name, false
	}
	i := slices.IndexFunc(all, func(e Entry) bool { return strings.EqualFold(e.Name, name) })
	if i < 0 {
		return name, false
	}
	return all[i].Name, true
}

// Now returns what a file is at this moment for whoever has it open, and whether a program here has changed it. By its path it can
// be another one by now, or none.
func (f *File) Now() (e Entry, changed bool) {
	if d := f.local(); d != nil {
		return d.entry(), true
	}
	return f.here().entry, false
}

// Now returns an entry as it is at this moment. Programs write to the file that it is about.
func (d *Drive) Now(p string, e Entry) Entry {
	if e.draft == nil {
		p = d.leadsFor(0, p)
		o := d.out.Load()
		if o == nil || e.Folder {
			return e
		}
		number := d.number(p, e)
		o.mu.Lock()
		e.draft = o.numbers[number]
		o.mu.Unlock()
		if e.draft == nil {
			return e
		}
	}
	return e.draft.entry()
}

// SetTime notes when a program says that a file was changed. The server has a time of its own.
func (d *Drive) SetTime(p string, e Entry, at time.Time) {
	if e = d.Now(p, e); e.draft != nil {
		e.draft.mu.Lock()
		defer e.draft.mu.Unlock()
		e.draft.modified = at
	}
}

// taken looks for a name in a folder as SharePoint does, for which Plan.txt and plan.TXT are one file. With ErrNotFound somebody else can have
// moved the folder a moment ago.
func (o *outbox) taken(ctx context.Context, p string) error {
	f, err := o.drive.folder(ctx, parent(p), recent)
	if err != nil {
		return err
	}
	name := path.Base(p)
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, e := range f.entries {
		// What was deleted has no name any more, and what is saved in the place of one that is out of the way is its next version.
		if at := path.Join(parent(p), e.Name); e.Name != name && strings.EqualFold(e.Name, name) && o.aways[at] == nil && !o.hidden(at, e, f.asked) {
			return ErrExists
		}
	}
	for other := range o.in[parent(p)] {
		if other != name && strings.EqualFold(other, name) {
			return ErrExists
		}
	}
	return nil
}

// allowed says whether something can be made at a path, and why not.
func (d *Drive) allowed(p string) (*outbox, error) {
	o := d.out.Load()
	if o == nil {
		return nil, ErrClosed
	}
	o.mu.Lock()
	err := o.may(p)
	o.mu.Unlock()
	if err == nil && !scratch(path.Base(p)) {
		err = o.remote.Fits(p)
	}
	return o, err
}

// Create opens a file for writing that is not there yet, or that may be there when only is not set.
func (d *Drive) Create(ctx context.Context, p string, only bool) (*File, error) {
	asked := p
	o, err := d.allowed(d.leads(ctx, asked))
	if err != nil {
		return nil, err
	}
	for {
		moves := d.trail.length()
		at := d.leads(ctx, asked)
		p = at
		e, err := d.lookup(ctx, p)
		if as := o.away(p); errors.Is(err, ErrNotFound) && as != p {
			p = as
			e, err = d.lookup(ctx, p)
		}
		switch {
		case err == nil && only:
			return nil, ErrExists
		case err == nil && e.Folder:
			return nil, ErrNotFile
		case err == nil:
			return d.openAt(p, e, new(Seen)).By(asks(ctx)), nil
		case !errors.Is(err, ErrNotFound):
			return nil, err
		case (!only || d.Vague) && d.anew(ctx, asked, at):
			// Somebody else has moved it, and that has just come out.
			continue
		}
		if err := o.taken(ctx, p); errors.Is(err, ErrNotFound) && d.leads(ctx, asked) != at {
			// The same with its folder.
			continue
		} else if err != nil {
			return nil, err
		}
		// The program may have put the old one out of the way a moment ago.
		if err := o.agree(ctx, p, asks(ctx)); err != nil {
			return nil, err
		}
		o.mu.Lock()
		err = o.still(ctx, p)
		o.mu.Unlock()
		if err != nil {
			return nil, err
		}
		// A program that takes only a name which nothing has makes something new, whatever it has read there before.
		if f, err := o.create(p, asks(ctx), moves, only && !d.Vague); f != nil || err != nil {
			if err == nil && besides(path.Base(p)) {
				// The program does not wait for it.
				go o.beside(p)
			}
			return f, err
		}
		// Somebody was faster.
	}
}

// create makes an empty file, unless there is something at its path by now, or the path may be another one: moves is how many there
// were when somebody looked. another is whether it is no next version of one that was there before.
func (o *outbox) create(p string, program, moves int, another bool) (*File, error) {
	o.mu.Lock()
	n := o.newDraft(p)
	o.mu.Unlock()
	n.io.Lock()
	defer n.io.Unlock()
	data, id, err := o.fresh()
	if err != nil {
		return nil, err
	}
	n.data, n.id = data, id
	f := o.drive.file(p, n.entry(), new(Seen))
	f.number, f.wrote = n.number, true
	o.mu.Lock()
	if o.at(p) != nil || o.drive.trail.length() != moves || o.movingAt(p) != nil {
		o.mu.Unlock()
		n.empty()
		return nil, nil
	}
	if !scratch(path.Base(p)) {
		n.to = o.place(p, another, program)
	}
	var older *draft
	if a := o.aways[p]; a != nil {
		if a.d.origin != "" {
			older = a.d
		}
		// The new version of the file that the program just put out of the way.
		if n.to = o.instead(p, a, program); n.to == a.to {
			n.follows(a.d)
		}
	}
	o.put(n)
	f.who = program
	f.join(n)
	o.mu.Unlock()
	if err := n.begin(); err != nil {
		o.mu.Lock()
		defer o.mu.Unlock()
		n.users, n.hands = 0, 0
		o.drop(n)
		return nil, err
	}
	if older != nil {
		// If this fails, there is a backup too many after a restart.
		_ = o.noteAll(older, "")
	}
	return f, nil
}

// Mkdir makes a folder. It goes to the server as soon as something is in it, or after a moment.
func (d *Drive) Mkdir(ctx context.Context, p string) (Entry, error) {
	for {
		at := d.leads(ctx, p)
		e, err := d.mkdir(ctx, at)
		if errors.Is(err, errAgain) || errors.Is(err, ErrNotFound) && d.leads(ctx, p) != at {
			continue
		}
		return e, err
	}
}

func (d *Drive) mkdir(ctx context.Context, p string) (Entry, error) {
	o, err := d.allowed(p)
	if err != nil {
		return Entry{}, err
	}
	if name := path.Base(p); scratch(name) && !doubtful(name) {
		// File managers want a place for what they delete, and there is none.
		return Entry{}, ErrClosed
	}
	moves := d.trail.length()
	// One that is there only for a program that works in it is no reason not to make it.
	if _, kept := o.kept(ctx, p); kept {
	} else if _, err := d.lookup(ctx, p); err == nil {
		return Entry{}, ErrExists
	} else if !errors.Is(err, ErrNotFound) {
		return Entry{}, err
	}
	if err := o.taken(ctx, p); err != nil {
		return Entry{}, err
	}
	o.mu.Lock()
	if at := o.awayAs(p); o.aways[at] != nil {
		// The file is still there on the server.
		err := o.vacates(ctx, at)
		o.mu.Unlock()
		return Entry{}, cmp.Or(err, errAgain)
	}
	n := o.newDraft(p)
	n.folder, n.to = true, &target{}
	o.mu.Unlock()
	n.io.Lock()
	defer n.io.Unlock()
	if err := n.note(); err != nil {
		return Entry{}, err
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.at(p) != nil {
		o.bury(n)
		return Entry{}, ErrExists
	}
	if d.trail.length() != moves {
		// What it was to go into may be somewhere else.
		o.bury(n)
		return Entry{}, errAgain
	}
	if o.movingAt(p) != nil {
		o.bury(n)
		return Entry{}, errMoving
	}
	o.put(n)
	return n.entry(), nil
}

// onServer says whether the server has something in the place that a draft goes to, or is about to. mu is held.
func (d *draft) onServer() bool { return d.to != nil && (d.to.now() != "" || d.to.busy) }

// calm waits while something new is on its way to the server, since it is not clear yet whether it is there. mu is held, and
// free meanwhile.
func (o *outbox) calm(ctx context.Context, p string) error {
	late := time.NewTimer(longestCalm)
	defer late.Stop()
	// on is the draft that this waits for.
	var on *draft
	for {
		d := o.at(p)
		if d == nil || d.to == nil || !d.to.busy || d.to.now() != "" {
			return nil
		}
		if d != on {
			// It goes out as something that a program waits for, until this one does not any more.
			on = d
			d.calm.Add(1)
			defer d.calm.Add(-1)
		}
		moved := o.moved
		o.mu.Unlock()
		var err error
		select {
		case <-moved:
		case <-late.C:
			err = ErrStays
		case <-ctx.Done():
			err = ctx.Err()
		}
		o.mu.Lock()
		if err != nil {
			return err
		}
	}
}

const longestCalm = 20 * time.Second

// Rename gives a file or a folder that is only here another name. Programs save like this: they write a file with a name of
// its own, and give it the name of the old one. That makes it the next version of the old one, on the server too. Some put the
// old one out of the way first. It gets that other name only here.
func (d *Drive) Rename(ctx context.Context, from, to string, replace bool) error {
	for {
		goal := d.leads(ctx, to)
		at, next, beside := d.bothLead(ctx, from, to)
		err := d.rename(ctx, at, next, replace)
		if errors.Is(err, errAgain) {
			continue
		}
		if errors.Is(err, ErrNotFound) && (d.anew(ctx, from, at) || d.leads(ctx, to) != goal) {
			continue
		}
		if err == nil && beside {
			d.goesBeside(ctx, from, to, next)
		}
		if o := d.out.Load(); err != nil && o != nil {
			o.off(from, err)
			o.untaken(from, to, err)
		}
		return err
	}
}

func (d *Drive) rename(ctx context.Context, from, to string, replace bool) error {
	o, err := d.allowed(to)
	if err != nil {
		return err
	}
	if from == to {
		return nil
	}
	moves := d.trail.length()
	have, err := d.lookup(ctx, from)
	if err != nil {
		return err
	}
	to = o.away(to)
	there, err := d.lookup(ctx, to)
	exists := err == nil
	if !exists && !errors.Is(err, ErrNotFound) {
		return err
	}
	if !exists && !strings.EqualFold(from, to) {
		if err := o.taken(ctx, to); err != nil {
			return err
		}
	}
	if exists && (!replace || there.Folder || have.Folder) {
		return ErrExists
	}
	// Files that are open are found by what the listing says.
	had, was := there, have
	if exists && there.draft == nil && there.ETag == "" {
		if there.ETag, err = o.named(ctx, to, there); err != nil {
			return err
		}
	}
	if have.draft == nil && !have.Folder && have.ETag == "" && (scratch(path.Base(to)) || backupName(from, to)) {
		if have.ETag, err = o.named(ctx, from, have); err != nil {
			return err
		}
	}
	if one := have.draft; one != nil && !scratch(path.Base(to)) {
		// It has to be all here before it can go to the server under this name.
		if !o.putsBack(one, to) {
			if err := one.bring(ctx); err != nil {
				return err
			}
		}
		o.mu.Lock()
		all := append(one.writers(), asks(ctx))
		o.mu.Unlock()
		if err := o.agree(ctx, to, all...); err != nil {
			return err
		}
	}

	o.mu.Lock()
	if err = o.may(from); err == nil {
		err = o.calm(ctx, from)
	}
	if err == nil {
		err = o.still(ctx, from, to)
	}
	if err != nil {
		o.mu.Unlock()
		return err
	}
	one, program := o.at(from), asks(ctx)
	// makesRoom is whether it only goes out of the way for a new version of itself.
	makesRoom := scratch(path.Base(to)) && parent(from) == parent(to)
	if at, a := o.backupOf(one); a != nil && one.asThere() && !makesRoom {
		// The file still has its own name on the server, and that is where it goes from.
		o.unhide(at, a, nil)
		o.drop(one)
		o.mu.Unlock()
		return d.rename(ctx, at, to, replace)
	}
	named := o.at(to)
	if makesRoom {
		named = one
	}
	if at, a := o.backupOf(named); a != nil {
		// A program saves the file under the name that it has got now, and so that was no backup. The server gives it that name first.
		a.at = time.Time{}
		o.stir()
		for until := time.Now().Add(awaited); err == nil && o.aways[at] == a; {
			err = o.pause(ctx, until, o.moved, errMoving)
		}
		stays := err == nil && makesRoom && one.dead
		o.mu.Unlock()
		if stays {
			// The server did not do that, and the file has its own name again. It goes out of the way from there.
			return d.rename(ctx, at, to, replace)
		}
		return cmp.Or(err, errAgain)
	}
	// away is whether this puts a file out of the way for a new one. What has that name already must be only here. The file itself can
	// be only here too. Somebody else may have made one with its name meanwhile, and the new one does not go by that.
	var with map[*File]bool
	// older is what had this name before, and is only a backup from now on. kept had the name of the backup, and is more than that.
	var older, kept *draft
	var backup *absent
	if a := o.aways[to]; a != nil && a.d != one && a.d.origin != "" {
		older = a.d
	}
	spare := !exists && !have.Folder && (have.draft == nil || have.draft.onServer()) && backupName(from, to) && o.mayTake(from) == nil
	away := !have.Folder && (makesRoom || spare) && (!exists || there.draft != nil && !there.draft.onServer())
	switch {
	case one != have.draft || o.at(to) != there.draft || d.trail.length() != moves:
		// Something happened since the look above.
		err = errAgain
	case one != nil && !one.onServer() && one.folder && o.aways[to] != nil:
		err = cmp.Or(o.vacates(ctx, to), errAgain)
	case one != nil && !one.onServer() && one.folder && !strings.EqualFold(from, to) && o.waitIn(to, from):
		err = errUnsent
	case one != nil && !one.onServer() && one.folder:
		o.moveFolder(one, to)
	case one != nil && !one.onServer() && !(away && one.to != nil):
		if exists && there.draft == nil {
			for f := range o.opened(to, had) {
				f.gone.Store(true)
			}
		}
		all, before := maps.Clone(one.programs), one.to
		one.by(program, true)
		kept = o.keeps(there.draft)
		if err = o.replace(one, to, there, exists && kept == nil); err == nil {
			o.leaves(from, all, before)
			o.haunts(from, before)
		}
	case away && spare && one != nil && !one.rested():
		// What was saved last goes into the history first.
		o.mu.Unlock()
		if err := o.push(ctx, time.Now().Add(awaited), func(d *draft) bool { return d == one && d.to != nil }, nil); err != nil {
			return err
		}
		return errAgain
	case away:
		if one == nil {
			with = o.opened(from, was)
		}
		// Whoever moves it need not have read it.
		one = o.putAside(one, from, have, program)
		if kept = o.keeps(there.draft); exists && kept == nil {
			// An older backup, or the empty file with which Windows takes the name first. It is only here.
			o.gives(there.draft, one)
		}
		o.move(one, to, nil)
		if spare {
			a := o.aways[from]
			a.backup = true
			backup = a
		}
	default:
		if err = o.mayTake(from); err != nil {
			break
		}
		switch {
		case exists:
			err = ErrExists
		case scratch(path.Base(to)):
			// The server never hears of such a name.
			err = ErrStays
		case o.aways[to] != nil:
			err = cmp.Or(o.vacates(ctx, to), errAgain)
		default:
			o.mu.Unlock()
			return o.transfer(ctx, time.Now().Add(awaited), from, to, have, nil)
		}
	}
	o.mu.Unlock()
	if err != nil || one == nil {
		return err
	}
	o.follow(with, one)
	if backup != nil {
		go o.backs(context.WithoutCancel(ctx), from, backup)
		return nil
	}
	if kept != nil {
		// Before the other one takes the name on the disk too.
		if err := o.noteAll(kept, ""); err != nil {
			return err
		}
	}
	// It is where it was before if the program ends here, and nothing is lost.
	if err := o.noteAll(one, to); err != nil || older == nil {
		return err
	}
	return o.noteAll(older, "")
}

// keeps gives a draft a name beside its file, before another one takes the name that a program gave it, and returns it. It does that
// only for what somebody saved and the server does not have: the new version of that program went elsewhere, and so this is not
// an older one of that. mu is held.
func (o *outbox) keeps(d *draft) *draft {
	if d == nil || d.to != nil || d.origin == "" {
		return nil
	}
	p := d.origin
	if a := o.aways[p]; a != nil && a.d == d {
		delete(o.aways, p)
	}
	d.was, d.home = nil, ""
	d.savedAt("")
	o.differs(d, p)
	return d
}

// putsBack says whether a program gives a file its old name again that it had put out of the way.
func (o *outbox) putsBack(d *draft, p string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	a := o.aways[p]
	return a != nil && a.to == d.was
}

// noteAll writes down a draft under its new path, and all that is in it when it is a folder.
func (o *outbox) noteAll(d *draft, p string) error {
	all := []*draft{d}
	if d.folder {
		o.mu.Lock()
		for in, some := range o.in {
			if in == p || strings.HasPrefix(in, p+"/") {
				for _, d := range some {
					all = append(all, d)
				}
			}
		}
		o.mu.Unlock()
	}
	var errs []error
	for _, d := range all {
		d.io.Lock()
		errs = append(errs, d.note())
		d.io.Unlock()
	}
	return errors.Join(errs...)
}

// moveFolder gives a folder that is only here another name, with all that is in it. mu is held.
func (o *outbox) moveFolder(d *draft, to string) {
	from := d.path
	var in []*draft
	for at, some := range o.in {
		if at == from || strings.HasPrefix(at, from+"/") {
			for _, d := range some {
				in = append(in, d)
			}
		}
	}
	o.move(d, to, d.to)
	d.mu.Lock()
	// Somebody chose the name now, and may do so once more.
	d.made = time.Now()
	d.mu.Unlock()
	for _, one := range in {
		o.move(one, to+strings.TrimPrefix(one.path, from), one.to)
	}
}

// replace gives a draft that is only here another name. If a file has that name, the draft becomes its next version. mu is held.
func (o *outbox) replace(d *draft, p string, there Entry, exists bool) error {
	to := o.place(p, false, d.writers()...)
	d.mu.Lock()
	from := ""
	if scratch(path.Base(p)) {
		to = nil
		switch {
		case d.to == nil:
			from = d.origin
		case !d.settled:
			from = d.path
		}
	}
	d.mu.Unlock()
	old := o.at(p)
	switch a := o.aways[p]; {
	case a != nil:
		d.mu.Lock()
		asItWas := d.was == a.to && d.from != nil
		d.mu.Unlock()
		a.back = a.d == d
		to = o.instead(p, a, d.writers()...)
		if to == a.to {
			d.follows(a.d)
		}
		switch {
		case !asItWas:
		case d.users == 0:
			o.drop(d)
			return nil
		default:
			// Somebody has it open and may write to it.
			to = a.to
		}
	case old != nil:
		if v := o.another(p, old.to, old.programs, d.writers()); v != nil {
			d.mu.Lock()
			d.settled, d.ready = false, d.ready || d.settled
			d.mu.Unlock()
			d.was = nil
			d.savedAt("")
			o.apart(d, p, v)
			return nil
		}
		if to = old.to; to != nil && to.copied {
			to.mixed = true
		}
		d.follows(old)
		o.gives(old, d)
		// The server may have got the other one, and so this one goes out again, also if it was there before that.
		d.was = nil
	case exists && to == nil:
		return ErrStays
	case exists:
		to = o.takes(p, there, time.Now(), d.writers()...)
	}
	d.mu.Lock()
	// It is as the server has it only in its own place.
	if d.settled && (to == nil || to != d.was) {
		d.settled, d.ready = false, true
	}
	d.mu.Unlock()
	d.was = nil
	d.savedAt(from)
	o.move(d, p, to)
	return nil
}

// putAside makes room for a new version of a file on the server, and returns the old one, which gets another name here. mu is held.
func (o *outbox) putAside(d *draft, from string, e Entry, program int) *draft {
	a := &absent{at: time.Now()}
	if d != nil {
		d.mu.Lock()
		if !d.settled {
			// Until something takes its place, this is what somebody saved last.
			d.origin = from
		}
		d.mu.Unlock()
	} else {
		a.there = e
		d = o.newDraft(from)
		d.to = o.takes(from, e, time.Now(), program)
		d.from = o.drive.openAt(from, e, new(Seen))
		d.from.plain = true
		d.size, d.modified, d.ready, d.settled, d.settledAt = e.Size, e.Modified, true, true, time.Now()
	}
	d.was = d.to
	a.to, a.d = d.to, d
	o.aways[from] = a
	return d
}

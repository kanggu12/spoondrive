package drive

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"
)

// Remover is a remote in which something can be deleted and moved as well. All that it deletes can be brought back by a person.
type Remover interface {
	Taker
	// AllowDeleting says in which folders something may be deleted, moved and renamed. It counts only where Allow does.
	AllowDeleting(folders []string)
	// Ahead is how far the clock of the server is ahead of the one here, and whether that is known.
	Ahead() (by time.Duration, known bool)
	// Facts says what is there at this moment, or ErrNotFound.
	Facts(ctx context.Context, p string, folder bool) (Facts, error)
	// ItemCount says how much is in a folder, with what this person cannot see, and which folder that is.
	ItemCount(ctx context.Context, p string) (n int, id string, err error)
	// Recycle deletes a file that is still in the version etag, and returns the number that it has in the recycle bin, if that is
	// known. With another version there it fails with ErrConflict.
	Recycle(ctx context.Context, p, etag string) (bin string, err error)
	// RecycleFolder fails with ErrNotEmpty when something is in it.
	RecycleFolder(ctx context.Context, p string) (bin string, err error)
	// MoveFile and MoveFolder fail with ErrExists when something has that name.
	MoveFile(ctx context.Context, from, to string) error
	MoveFolder(ctx context.Context, from, to string) error
	// Threw names something that an earlier run of the program put into the recycle bin, and Restore takes out only what was put there
	// from here.
	Threw(bin, p string)
	Restore(ctx context.Context, bin string) error
}

// Facts are what the server says of one file or folder.
type Facts struct {
	// ID is its number, which it keeps wherever it goes, and Name how it is written there.
	ID, Name string
	// Tag is the ETag of a file, and Label its version as people see it: 3.0. The first also changes when nobody has saved it.
	Tag, Label string
	Size       int64
}

// ErrBusy means that something cannot be deleted or moved at this moment. Nothing has happened, and it can be tried again.
var ErrBusy = errors.New("it is in use")

// Brake counts what is deleted.
type Brake interface {
	// Take is asked before each request that deletes something, which is at p, and an error means that it must not go out.
	Take(p string) error
	// Give takes one back that is there again, or that did not go after all.
	Give()
}

// The reasons for which something is in use.
var (
	errNewer = fmt.Errorf("%w: somebody else has just saved it", ErrBusy)
	// errAnother is said of a folder that is not the one which whoever asks has seen under that name.
	errAnother = fmt.Errorf("%w: another folder has this name now", ErrBusy)
	errUnsent  = fmt.Errorf("%w: what was saved here is not on SharePoint yet", ErrBusy)
	// errLate is errUnsent for what is only behind other files, and errSlow for what has failed before and is on its way once more.
	errLate    = fmt.Errorf("%w", errUnsent)
	errSlow    = fmt.Errorf("%w", errUnsent)
	errWriting = fmt.Errorf("%w: a program is writing to it", ErrBusy)
	// errUnread is said of a large one whose contents say whether somebody has saved it.
	errUnread = fmt.Errorf("%w: it takes long to find out whether somebody else has just saved it", ErrBusy)
	// errOff is said of a folder in which files can be saved only, and errTurned of a file that waited for its deletion until that was so.
	errOff    = fmt.Errorf("%w: deleting is not on for this folder", ErrStays)
	errTurned = errors.New("deleting was turned off meanwhile")
	errMoving = fmt.Errorf("%w: it is being moved or deleted", ErrBusy)
	// errJudged is said of a folder with a file in it that a program has deleted, while new files of that program go out first.
	errJudged = fmt.Errorf("%w: a file in it is deleted as soon as what the same program has saved is on SharePoint", ErrBusy)
	// errGoing is said of the name of such a file, when something else is to get it.
	errGoing = fmt.Errorf("%w: what had that name is deleted as soon as what the same program has saved is on SharePoint", ErrBusy)
)

const (
	// awaited is how long a program waits for something to be deleted or moved, with all that has to come before.
	awaited = 20 * time.Second
	// brief is how long a program waits for its other files to go out before one that it deletes. After that it goes on without that.
	brief = 3 * time.Second
	// mostPutOff is how many files are hidden at a time that are deleted only after that. Of much more than that, the brake would bring
	// most back later. A program that deletes more waits for each.
	mostPutOff = 50
	// patient is how long that may take behind the scenes, where no program waits for it.
	patient = 10 * time.Minute
	// justNow is how long a version is new after a program has got to know it. A person needs a moment to see it too.
	justNow = 5 * time.Second
	// buried is how long something that was deleted stays hidden, whatever a listing says.
	buried = 30 * time.Second
	// entombed is how long it stays hidden from listings that were asked for before.
	entombed = 12 * time.Hour
)

// AllowDeleting says in which of the folders that are open for changes something can also be deleted, moved and renamed.
func (d *Drive) AllowDeleting(folders []string) {
	o := d.out.Load()
	if o == nil || o.remover == nil {
		return
	}
	o.remover.AllowDeleting(folders)
	o.mu.Lock()
	defer o.mu.Unlock()
	o.deleting = slices.Clone(folders)
	o.forgets()
	o.surveys()
	o.calledOff()
	// Whoever waits looks at this again.
	o.stir()
	if len(o.open) > 0 {
		o.followAll()
	}
}

// mayTake says whether something on the server may be deleted or moved away, and why not. mu is held.
func (o *outbox) mayTake(p string) error {
	if err := o.may(p); err != nil {
		return err
	}
	if o.remover == nil || !Inside(o.deleting, p) {
		return errOff
	}
	for _, f := range slices.Concat(o.open, o.deleting) {
		if below(p, f) {
			return fmt.Errorf("%w: %s is open for changes", ErrStays, f)
		}
	}
	if d := o.drive; d.Elsewhere != nil {
		if at := d.Elsewhere(p); at != "" {
			return fmt.Errorf("%w: it is on this drive as %s too", ErrStays, at)
		}
	}
	return nil
}

// stir calls all who wait for something to change here. mu is held.
func (o *outbox) stir() {
	close(o.moved)
	o.moved = make(chan struct{})
	o.kick()
}

// grip is on places to which nothing goes for now, because something is being deleted or moved there. What programs save meanwhile
// waits here.
type grip struct {
	paths []string
	// moves is whether it can be somewhere else afterwards. Nobody begins to change a file there then.
	moves bool
	over  chan struct{}
	since time.Time
	// lost is whether nobody knows any more where that is. Then it holds back only what would go to the server.
	lost bool
}

func (h *grip) covers(p string) bool {
	return slices.ContainsFunc(h.paths, func(at string) bool { return below(at, p) })
}

// hold begins to hold places. mu is held.
func (o *outbox) hold(moves bool, paths ...string) *grip {
	h := &grip{paths: paths, moves: moves, over: make(chan struct{}), since: time.Now()}
	o.holds = append(o.holds, h)
	return h
}

// letGo ends that. mu is held.
func (o *outbox) letGo(h *grip) {
	if i := slices.Index(o.holds, h); i >= 0 {
		o.holds = slices.Delete(o.holds, i, i+1)
		close(h.over)
		o.stir()
	}
}

// waits says whether nothing may go to a path now. mu is held.
func (o *outbox) waits(p string) bool {
	return slices.ContainsFunc(o.holds, func(h *grip) bool { return h.covers(p) })
}

// movingAt returns what may be moving a path away, or nil. mu is held.
func (o *outbox) movingAt(p string) *grip {
	if i := slices.IndexFunc(o.holds, func(h *grip) bool { return h.moves && !h.lost && h.covers(p) }); i >= 0 {
		return o.holds[i]
	}
	return nil
}

// clears waits until nothing at these paths, below or above them is being deleted or moved. mu is held, and free meanwhile.
func (o *outbox) clears(ctx context.Context, until time.Time, paths ...string) error {
	for {
		i := slices.IndexFunc(o.holds, func(h *grip) bool {
			return !h.lost && slices.ContainsFunc(paths, func(p string) bool {
				return h.covers(p) || slices.ContainsFunc(h.paths, func(at string) bool { return below(p, at) })
			})
		})
		if i < 0 {
			return nil
		}
		if err := o.released(ctx, until, o.holds[i]); err != nil {
			return err
		}
	}
}

// released waits for the end of a hold. One that is there for long already takes longer still. mu is held, and free meanwhile.
func (o *outbox) released(ctx context.Context, until time.Time, h *grip) error {
	if by := h.since.Add(awaited); by.Before(until) {
		until = by
	}
	if !time.Now().Before(until) {
		return errMoving
	}
	return o.pause(ctx, until, h.over, errMoving)
}

// still waits until none of these paths is on its way to another place. mu is held, and free meanwhile.
func (o *outbox) still(ctx context.Context, paths ...string) error {
	until := time.Now().Add(awaited)
	for _, p := range paths {
		for h := o.movingAt(p); h != nil; h = o.movingAt(p) {
			if err := o.released(ctx, until, h); err != nil {
				return err
			}
		}
	}
	return nil
}

// pause waits for a channel to be closed, and fails with late when that takes too long. mu is held, and free meanwhile.
func (o *outbox) pause(ctx context.Context, until time.Time, over <-chan struct{}, late error) error {
	o.mu.Unlock()
	defer o.mu.Lock()
	t := time.NewTimer(time.Until(until))
	defer t.Stop()
	select {
	case <-over:
		return nil
	case <-t.C:
		return late
	case <-ctx.Done():
		return ctx.Err()
	}
}

// push sends what is wanted at once, and returns when the server has it. It fails when a program still writes to some of that, or
// when it cannot go out. If nobody waits for that, failed is not nil. Then a failure that time can mend ends nothing, and failed hears
// whether there is one.
func (o *outbox) push(ctx context.Context, until time.Time, wanted func(*draft) bool, failed func(bool)) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	// before is how often each had failed when this began.
	before := map[*draft]int{}
	defer func() {
		for d := range before {
			d.rush.Store(false)
		}
	}()
	for {
		left, fail, late := false, false, errLate
		for _, some := range o.in {
			for _, d := range some {
				if !wanted(d) {
					continue
				}
				d.mu.Lock()
				settled, ready := d.settled, d.ready || d.folder
				d.mu.Unlock()
				if settled {
					continue
				}
				if d.to == nil {
					// It counted, and has a name now with which it does not go out. Nobody knows whether it gets another one.
					left, fail, late = true, true, errSlow
					continue
				}
				left = true
				if d.why != nil {
					late = errSlow
				}
				if o.unmade(d.path) {
					// It waits for its folder, and that has failed.
					fail, late = true, errSlow
				}
				fails, asked := before[d]
				switch {
				case !ready && failed != nil:
					// It counted, and somebody goes on writing to it.
					fail = true
					continue
				case !ready:
					return errWriting
				case o.may(d.path) != nil:
					return errUnsent
				case asked && d.why != nil && d.fails != fails:
					if failed == nil || d.refused {
						return fmt.Errorf("%w (%v)", errUnsent, d.why)
					}
					// It goes out again by itself, after a while that gets longer each time.
					fail = true
					continue
				case asked:
					continue
				}
				before[d], d.next = d.fails, time.Time{}
				d.rush.Store(true)
				for up := o.at(parent(d.path)); up != nil; up = o.at(parent(up.path)) {
					if up.to != nil && up.to.now() == "" {
						up.next = time.Time{}
						up.urgent.Store(true)
					}
				}
				o.kick()
			}
		}
		if failed != nil {
			failed(fail)
		}
		if !left {
			return nil
		}
		if err := o.pause(ctx, until, o.moved, late); err != nil {
			return err
		}
	}
}

// tomb is what was deleted or moved away.
type tomb struct {
	// guid is its number, or "" for a folder of which nobody knows it.
	guid   string
	folder bool
	at     time.Time
	// to is where it is now, if it was only moved.
	to string
}

// ours is what went to the server from here: the number of the file, the sum of what was in it, and when.
type ours struct {
	guid, of string
	at       time.Time
}

// hidden says whether something in a listing is not there any more. asked is when somebody asked the server for that. mu is held.
func (o *outbox) hidden(p string, e Entry, asked time.Time) bool {
	if o.ghosts[p] != nil && !e.Folder && o.mayTake(p) == nil {
		// Somebody finds out at this moment whether that is what went away here.
		return true
	}
	t, there := o.tombs[p]
	if !there || t.folder != e.Folder || !e.Folder && e.ETag != "" && guid(e.ETag) != t.guid || t.another(guid(e.ETag)) {
		// Another one has the name.
		return false
	}
	return asked.Before(t.at) || time.Since(t.at) < buried
}

// Remove deletes a file or an empty folder. What is only here goes for good, as on any disk, and what the server has goes into its
// recycle bin. shown is what the program had before it when it asked, or nil for what is there now.
func (d *Drive) Remove(ctx context.Context, p string, shown *Entry) error {
	_, err := d.remove(ctx, p, shown, true)
	return err
}

// MayRemove says what Remove would say as far as that can be known before, and changes nothing. What it returns is for Remove, when
// a system asks twice.
func (d *Drive) MayRemove(ctx context.Context, p string) (Entry, error) {
	return d.remove(ctx, p, nil, false)
}

// MayLeave says whether something may go to another library. A program makes a copy there and deletes this one after that, a folder with
// one thing in it after the other.
func (d *Drive) MayLeave(ctx context.Context, p string) error {
	if _, err := d.MayRemove(ctx, p); !errors.Is(err, ErrNotEmpty) {
		return err
	}
	return nil
}

func (d *Drive) remove(ctx context.Context, p string, shown *Entry, really bool) (have Entry, err error) {
	o := d.out.Load()
	if o == nil {
		return have, ErrClosed
	}
	until := time.Now().Add(awaited)
	for {
		at := d.leads(ctx, p)
		if have, err = o.remove(ctx, until, at, shown, really); !errors.Is(err, errAgain) {
			if errors.Is(err, ErrNotFound) && d.anew(ctx, p, at) {
				continue
			}
			if really && !have.Folder && errors.Is(err, ErrLocked) {
				// Mostly it is open in another window of the same person, and only they can close that.
				err = o.whose(ctx, at, err, 1)
			}
			o.off(at, err)
			return have, err
		}
	}
}

// off has a person hear that nothing can be deleted in a folder, when a program just tried. Once an hour is enough.
func (o *outbox) off(p string, err error) {
	if !errors.Is(err, errOff) {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, f := range o.open {
		if Inside([]string{f}, p) {
			if at, told := o.offs[f]; !told || time.Since(at) > time.Hour {
				o.offs[f] = time.Now()
				o.trouble(Trouble{Path: f, Off: true})
			}
			return
		}
	}
}

// Off says whether an error means that deleting is not on in a folder.
func Off(err error) bool { return errors.Is(err, errOff) }

// Refused has a person hear that something was not deleted, on a system where the program does not.
func (d *Drive) Refused(p string, err error) {
	// Of these two, a person hears in other words.
	if o := d.out.Load(); o != nil && !errors.Is(err, errOff) && !errors.Is(err, ErrBraked) {
		o.trouble(Trouble{Path: p, Stays: err.Error(), Unsure: errors.Is(err, ErrUnsure)})
	}
}

func (o *outbox) remove(ctx context.Context, until time.Time, p string, shown *Entry, really bool) (have Entry, err error) {
	moves := o.drive.trail.length()
	if have, err = o.drive.lookup(ctx, p); err != nil {
		return have, err
	}
	if shown != nil && shown.Folder != have.Folder {
		return have, errNewer
	}
	o.mu.Lock()
	one := o.at(p)
	if err = o.may(p); err == nil {
		err = o.clears(ctx, until, p)
	}
	if err == nil {
		err = o.calm(ctx, p)
	}
	switch {
	case err != nil:
	case o.at(p) != one || one != have.draft || o.drive.trail.length() != moves:
		// Something happened since the look above.
		err = errAgain
	case one != nil && !one.onServer() && len(o.in[p]) > 0:
		err = ErrNotEmpty
	case one != nil && !one.onServer():
		if at, a := o.backupOf(one); a != nil {
			// It is still the only version of a file that has another name on the server, and that is what goes.
			o.mu.Unlock()
			return have, o.removeBackup(ctx, until, at, a, really)
		}
		if really && !o.goesHome(one) {
			o.leaves(p, one.programs, one.to)
			o.haunts(p, one.to)
			if besides(path.Base(p)) {
				o.closes(p, one.programs)
			}
			o.drop(one)
		}
		o.mu.Unlock()
		return have, nil
	default:
		err = o.mayTake(p)
	}
	o.mu.Unlock()
	switch {
	case err != nil:
		return have, err
	case have.Folder:
		return have, o.removeFolder(ctx, until, p, one, really)
	case really:
		return have, o.removeFile(ctx, until, p, have, shown)
	}
	return have, nil
}

func (o *outbox) removeFile(ctx context.Context, until time.Time, p string, have Entry, shown *Entry) error {
	one, tag := have.draft, ""
	if one != nil {
		// What was saved here is a version of the file too, and a person may want it back.
		if err := o.push(ctx, until, func(d *draft) bool { return d == one && d.to != nil }, nil); err != nil {
			return err
		}
		o.mu.Lock()
		if one.here && one.path == p && one.to != nil {
			tag = one.to.now()
		}
		o.mu.Unlock()
		if tag == "" || tag == outdated {
			// It has got a name of its own, because of what somebody else saved.
			return errNewer
		}
	} else {
		var err error
		if tag, err = o.meant(ctx, until, p, have, shown); err != nil {
			return err
		}
	}
	if waits, err := o.waitsFor(ctx, until, p, have, tag); waits || err != nil {
		return err
	}
	of := o.source(ctx, p)
	soon := of.since.Add(brief)
	o.mu.Lock()
	switch all, own := o.putOff(asks(ctx)); {
	case all >= mostPutOff || o.inHand(p, one):
		// What somebody saves in a file that is hidden would have to be brought back with it. So one that a program may write to stays where
		// it is, until it goes.
		soon = until
	case own > 0:
		// The one before had to wait already. Someone who deletes many files does not wait for each of them.
		soon = of.since
	}
	o.mu.Unlock()
	err := o.copies(ctx, soon, of, nil)
	if errors.Is(err, errSlow) && soon.Before(until) {
		// Nobody knows whether these arrive at all, and the program hears of it if they do not.
		soon = until
		err = o.copies(ctx, soon, of, nil)
	}
	if errors.Is(err, errLate) && soon.Before(until) {
		o.mu.Lock()
		if all, _ := o.putOff(asks(ctx)); all < mostPutOff && !o.inHand(p, one) {
			// They are behind many others, as when a file manager copies a folder. The file is hidden until they are there, and then it goes.
			defer o.mu.Unlock()
			return o.putsOff(ctx, until, p, have, &verdict{tag: tag, of: of})
		}
		o.mu.Unlock()
		// Others were put off in the meantime, or somebody has opened it.
		err = o.copies(ctx, until, of, nil)
	}
	if err != nil {
		return err
	}
	_, err = o.recycle(ctx, until, p, have, tag, nil)
	return err
}

// removeBackup deletes a file that has the name of a backup here, and its own on the server.
func (o *outbox) removeBackup(ctx context.Context, until time.Time, p string, a *absent, really bool) error {
	o.mu.Lock()
	err := o.mayTake(p)
	o.mu.Unlock()
	if err != nil || !really {
		return err
	}
	have := a.there
	have.draft = nil
	if have.Name != "" {
		// Whoever gave it that name may have meant the version of before.
		if _, err := o.meant(ctx, until, p, have, nil); err != nil {
			return err
		}
	}
	if _, err := o.recycle(ctx, until, p, have, a.to.now(), nil); err != nil {
		if errors.Is(err, ErrLocked) {
			// Whoever asked knows it under the other name, and the server under this one.
			err = o.whose(ctx, p, err, 1)
		}
		return err
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.aways[p] == a {
		delete(o.aways, p)
	}
	if a.d.here && a.d.to == nil {
		o.drop(a.d)
	}
	return nil
}

// meant returns the tag of the version that a program wants to delete. It fails if that is one which nobody can have seen.
func (o *outbox) meant(ctx context.Context, until time.Time, p string, have Entry, shown *Entry) (string, error) {
	was, newer := have, false
	if n, there := o.drive.latest(p); there {
		was, newer = n.was, true
	}
	if shown != nil && (shown.draft != nil || !alike(*shown, have)) {
		was, newer = *shown, true
	}
	if newer {
		if same, err := o.untouched(ctx, until, p, have, was); err != nil {
			return "", err
		} else if !same {
			// The program hears of that version now, and means it when it tries again.
			o.drive.sawOne(p, have)
			return "", errNewer
		}
	}
	if have.ETag != "" {
		return have.ETag, nil
	}
	tag, err := o.named(ctx, p, have)
	if err == nil && tag == outdated {
		o.drive.forget(p)
		err = errNewer
	}
	return tag, err
}

// latest says what a file was before somebody else saved it, if a program here has seen the new version only a moment ago, or not yet.
func (d *Drive) latest(p string) (n news, there bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	f := d.last(parent(p))
	if f == nil {
		return n, false
	}
	n, there = f.news[path.Base(p)]
	if n.was.Name == "" && !n.at.IsZero() {
		// A new file. Whoever lists a folder and deletes what is in there means that one too.
		return n, false
	}
	return n, there && (n.at.IsZero() || time.Since(n.at) < justNow)
}

// untouched says whether a version is the same as an older one but for its tag: nobody has saved it since, or it is what went there
// from here. The server gives files other tags by itself, and those from here another time. A large one may have to be read for that,
// and then it can take longer than anybody waits.
func (o *outbox) untouched(ctx context.Context, until time.Time, p string, now, was Entry) (bool, error) {
	if was.draft == nil {
		if alike(now, was) {
			return true, nil
		}
		if was.ETag != "" && now.ETag != "" && guid(was.ETag) != guid(now.ETag) {
			return false, nil
		}
	}
	var sums []string
	o.mu.Lock()
	if v, there := o.fromUs[p]; there && (now.ETag == "" || v.guid == guid(now.ETag)) {
		sums = append(sums, v.of)
	}
	for _, v := range o.views[p] {
		if v.of != "" && (v.ETag == "" || now.ETag == "" || guid(v.ETag) == guid(now.ETag)) {
			sums = append(sums, v.of)
		}
	}
	o.mu.Unlock()
	if last := o.drive.sentLast(now); last != "" {
		sums = append(sums, last)
	}
	in, stop := context.WithDeadline(ctx, until)
	defer stop()
	of, err := o.fromHere(in, p, now, sums...)
	if err != nil && in.Err() != nil && ctx.Err() == nil {
		err = errUnread
	}
	return of != "", err
}

// source is a file that a program deletes, for the sake of what may have been made of it.
type source struct {
	path    string
	program int
	// since is when it was deleted.
	since time.Time
	// drafts and places are the new files that this has waited for, by themselves and by where they are in which library. What becomes of
	// them there still counts: somebody can write to one, or save it with a backup. They have true for what may be made of the file.
	drafts map[*draft]noted
	places map[*outbox]map[string]noted
}

// noted is what is known of such a file: made is whether it may be made of the one that is deleted, and since is when its first version was here.
type noted struct {
	made  bool
	since time.Time
}

func (o *outbox) source(ctx context.Context, p string) *source {
	return &source{path: p, program: asks(ctx), since: time.Now(), drafts: map[*draft]noted{}, places: map[*outbox]map[string]noted{}}
}

// readers returns the programs that have read a file, with 0 for those that nobody knows. mu is held.
func (o *outbox) readers(p string) map[int]bool {
	all := map[int]bool{}
	for _, v := range o.views[p] {
		if !v.read {
			continue
		}
		if v.unknown {
			all[0] = true
		}
		for program := range v.by {
			all[program] = true
		}
	}
	return all
}

// madeBy says whether one of these programs has written a draft. The lock of its outbox is held.
func (d *draft) madeBy(programs map[int]bool) bool {
	known := false
	for program, wrote := range d.programs {
		if wrote && programs[program] {
			return true
		}
		known = known || wrote
	}
	return !known && programs[0]
}

// copies sends new files that may be what a program has made of the one that it deletes now: it moves something to another library,
// or packs it. If one of them could not be sent after all, the last one would be gone. Those that are still open do not count, unless this
// has waited for them before. failed is as for push.
func (o *outbox) copies(ctx context.Context, until time.Time, of *source, failed func(bool)) error {
	return o.copiesOf(ctx, until, of, failed, true)
}

// copiesOf is copies, and without wait it only notes which files there are.
func (o *outbox) copiesOf(ctx context.Context, until time.Time, of *source, failed func(bool), wait bool) error {
	name := path.Base(of.path)
	o.mu.Lock()
	// from is whether the program has read what it deletes, and so may have made the new file of it. Windows does not say which program
	// deletes. Then those count that have read it, whoever they are.
	from, readers := of.program != 0 && o.own(of.path, []int{of.program}) != nil, map[int]bool{}
	if of.program == 0 {
		readers = o.readers(of.path)
	}
	o.mu.Unlock()
	all := []*Drive{o.drive}
	if o.drive.Others != nil {
		all = o.drive.Others()
	}
	// What the program begins from now on is no copy that it has made before. One that goes on with file after file would hold this up until
	// it fails, and what it has deleted would be back.
	began := time.Now()
	wanted := map[*outbox]func(*draft) bool{}
	for _, d := range all {
		other := d.out.Load()
		if other == nil {
			continue
		}
		places := of.places[other]
		if places == nil {
			places = map[string]noted{}
			of.places[other] = places
		}
		wanted[other] = func(d *draft) bool {
			one, was := of.drafts[d]
			if !was {
				one, was = places[d.path]
			}
			made, there := one.made, d.to != nil && d.to.arrived()
			if there && was {
				// It counted, and can have got the name of a file that was there before. Only what came from here since then is a version of it.
				v, some := other.fromUs[d.path]
				there = some && !v.at.Before(one.since)
			}
			if d.folder || there || !was && (d.to == nil || d.first().After(began)) {
				return false
			}
			d.mu.Lock()
			closed, lately := d.ready, time.Since(d.touched) < aside
			d.mu.Unlock()
			_, by := d.programs[of.program]
			same := strings.EqualFold(path.Base(d.path), name)
			made = made || same || from && by || d.madeBy(readers)
			// A large one takes longer than that to arrive. One that SharePoint did not take before that is not in the way for ever. If it
			// says so only now, the program has deleted the file in the belief that the other one is safe.
			made = made && (same || !d.refused || d.turned.After(of.since))
			if !made && !(closed && lately && (was || by || of.program == 0)) || !closed && !was {
				return false
			}
			if one.made = made; !was {
				one.since = d.first()
			}
			of.drafts[d], places[d.path] = one, one
			return true
		}
		// All libraries are looked at before anybody waits for one of them. What is in the others can change meanwhile.
		other.mu.Lock()
		for _, some := range other.in {
			for _, d := range some {
				wanted[other](d)
			}
		}
		other.mu.Unlock()
	}
	if !wait {
		return nil
	}
	for _, d := range all {
		other := d.out.Load()
		if wanted[other] == nil {
			continue
		}
		if err := other.push(ctx, until, wanted[other], failed); err != nil {
			return err
		}
	}
	for d := range of.drafts {
		d.out.mu.Lock()
		kept := d.closed && !d.rested()
		d.out.mu.Unlock()
		if kept {
			// Its folder was closed meanwhile, and it is on this computer only.
			return errUnsent
		}
	}
	return nil
}

// rests waits until nothing else happens to a file, and says whether it is still as it was. mu is held, and free meanwhile.
func (o *outbox) rests(ctx context.Context, until time.Time, p string, have Entry) error {
	if err := o.clears(ctx, until, p); err != nil {
		return err
	}
	if err := o.mayTake(p); err != nil {
		return err
	}
	one := have.draft
	if o.at(p) != one {
		return errAgain
	}
	if one == nil {
		if o.starting[o.drive.number(p, have)] != nil {
			return errWriting
		}
		return nil
	}
	one.mu.Lock()
	defer one.mu.Unlock()
	if !one.settled {
		// Somebody has saved it once more.
		return errAgain
	}
	return nil
}

// recycle deletes a version of a file. If it was there as have, all that programs save there from now on is a new file. a is not nil when the
// file is hidden here because of that, and then it goes only if that is still so.
func (o *outbox) recycle(ctx context.Context, until time.Time, p string, have Entry, tag string, a *absent) (bin string, err error) {
	one, writes := have.draft, 0
	o.mu.Lock()
	if err = o.rests(ctx, until, p, have); err != nil {
		o.mu.Unlock()
		return "", err
	}
	if one != nil {
		one.mu.Lock()
		writes = one.writes
		one.mu.Unlock()
	}
	if a != nil {
		if o.aways[p] != a {
			// Somebody turned deleting off while this waited for the place, or saved a new version.
			o.mu.Unlock()
			return "", errTurned
		}
		a.verdict.goes = true
	}
	h := o.hold(false, p)
	o.mu.Unlock()
	defer func() {
		o.mu.Lock()
		o.letGo(h)
		o.mu.Unlock()
	}()

	if err := o.brake(p); err != nil {
		return "", err
	}
	bin, err = o.remover.Recycle(ctx, p, tag)
	if errors.Is(err, ErrConflict) {
		// Once more only if nothing but the tag is new.
		now, e := o.remote.Stat(ctx, p)
		same := false
		if e == nil && !now.Folder && now.ETag != tag && guid(now.ETag) == guid(tag) {
			if same, e = o.untouched(ctx, until, p, now, have); errors.Is(e, errUnread) {
				o.spared(errUnread)
				return "", errUnread
			}
		}
		if same {
			tag = now.ETag
			bin, err = o.remover.Recycle(ctx, p, tag)
		}
		if errors.Is(err, ErrConflict) {
			if e == nil && !now.Folder && !same {
				// Whoever is told of it now and tries again a moment later means this one.
				o.drive.patch(p, now, false)
				// The program hears of that one now, and means it when it tries again.
				o.drive.sawOne(p, now)
			} else {
				o.drive.forget(p)
			}
			err = errNewer
		}
	}
	if errors.Is(err, ErrUnsure) {
		err = o.wentAway(ctx, p, tag, err)
	}
	if errors.Is(err, ErrNotFound) {
		// Somebody else was faster.
		o.drive.forget(p)
	}
	o.spared(err)
	if err != nil {
		return "", err
	}

	o.mu.Lock()
	o.tombs[p] = tomb{guid: guid(tag), at: time.Now()}
	if program := asks(ctx); program != 0 && bin != "" {
		o.thrown[p] = thrown{recall{bin, tag, have.Size, have.Modified}, program, time.Now()}
	}
	switch d := o.at(p); {
	case d == nil:
		if o.starting[o.drive.number(p, have)] == nil {
			// Whoever has it open keeps it, and nobody else sees what is written there.
			for f := range o.opened(p, have) {
				f.gone.Store(true)
			}
		}
	default:
		d.mu.Lock()
		saved := d != one || !d.settled || d.writes != writes
		if saved {
			// Somebody saved it since the request went out, and this is all there is of that.
			d.to = &target{}
		}
		d.mu.Unlock()
		if !saved {
			o.drop(d)
		}
	}
	o.mu.Unlock()
	o.drive.unlist(p, false)
	// Nobody asks for that any more.
	o.drive.blocks.copies.Drop(o.drive.sentAs(Entry{ETag: tag}))
	o.tell("%s was deleted%s", p, called(ctx))
	return bin, nil
}

// calledOff shows what waits for its deletion again where nothing may be deleted any more. Nobody deletes that because of an order from
// before, also when it is allowed again. What comes of a request that is on its way turns out by itself. mu is held.
func (o *outbox) calledOff() {
	for p, a := range o.aways {
		if a.verdict == nil || a.verdict.goes {
			continue
		}
		if err := o.mayTake(p); err != nil {
			o.unhide(p, a, err)
		}
	}
}

// brake counts one more, and says whether that is too many.
func (o *outbox) brake(p string) error {
	if o.drive.Brake == nil {
		return ErrBraked
	}
	return o.drive.Brake.Take(p)
}

// spared takes back what brake has counted, when nothing went away after all. Without an answer nobody knows that, and then it counts.
func (o *outbox) spared(err error) {
	if err != nil && !errors.Is(err, ErrUnsure) && o.drive.Brake != nil {
		o.drive.Brake.Give()
	}
}

// wentAway finds out what became of a request to delete a version when nobody has said so. why is what is known until then.
func (o *outbox) wentAway(ctx context.Context, p, tag string, why error) error {
	// The program may be gone, and what is known here has to be right all the same.
	ctx, stop := context.WithTimeout(context.WithoutCancel(ctx), awaited)
	defer stop()
	now, err := o.remote.Stat(ctx, p)
	switch {
	case errors.Is(err, ErrNotFound), err == nil && guid(now.ETag) != guid(tag):
		return nil
	case err == nil && now.ETag != tag:
		o.drive.forget(p)
		return errNewer
	}
	// It is there, or nobody knows. The request can still arrive, and then a listing tells.
	o.drive.forget(p)
	return why
}

func (o *outbox) removeFolder(ctx context.Context, until time.Time, p string, one *draft, really bool) error {
	all, _, err := o.drive.shown(ctx, p, fresh)
	if err != nil {
		return err
	}
	if len(all) > 0 {
		return ErrNotEmpty
	}
	if !really {
		return nil
	}
	o.mu.Lock()
	for err = o.clears(ctx, until, p); err == nil && o.judged(p); err = o.clears(ctx, until, p) {
		// Something in it was deleted a moment ago, and is still there on the server.
		if err = o.pause(ctx, until, o.moved, errJudged); err != nil {
			break
		}
	}
	if err == nil {
		err = o.mayTake(p)
	}
	switch {
	case err != nil:
	case o.at(p) != one:
		err = errAgain
	case len(o.in[p]) > 0:
		err = ErrNotEmpty
	}
	if err != nil {
		o.mu.Unlock()
		return err
	}
	h := o.hold(false, p)
	o.mu.Unlock()
	defer func() {
		o.mu.Lock()
		o.letGo(h)
		o.mu.Unlock()
	}()

	n, id, err := o.itemCount(ctx, p)
	if err != nil {
		return err
	}
	if o.drive.isAnother(p, id) {
		return errAnother
	}
	if n > 0 {
		o.tell("%s was not deleted: there is something in it that you cannot see", p)
		o.drive.forget(path.Join(p, "x"))
		return ErrNotEmpty
	}
	if err := o.brake(p); err != nil {
		return err
	}
	_, err = o.remover.RecycleFolder(ctx, p)
	if errors.Is(err, ErrUnsure) {
		late, stop := context.WithTimeout(context.WithoutCancel(ctx), awaited)
		defer stop()
		if _, e := o.remover.Facts(late, p, true); errors.Is(e, ErrNotFound) {
			err = nil
		}
	}
	o.spared(err)
	if err != nil {
		// What is in it, and whether it is there, has to be asked again.
		o.drive.forget(path.Join(p, "x"))
		o.drive.forget(p)
		return err
	}
	o.mu.Lock()
	o.tombs[p] = tomb{folder: true, at: time.Now()}
	if d := o.at(p); d != nil && d == one {
		// What came into it meanwhile has it made again.
		o.drop(d)
	}
	o.mu.Unlock()
	o.drive.unlist(p, true)
	o.tell("%s was deleted%s", p, called(ctx))
	return nil
}

// judged says whether something in a folder was deleted here and waits for what becomes of a new version. mu is held.
func (o *outbox) judged(folder string) bool {
	for p, a := range o.aways {
		if a.verdict != nil && parent(p) == folder {
			return true
		}
	}
	return false
}

// itemCount asks how much is in a folder. What was just deleted there may still be counted for a moment.
func (o *outbox) itemCount(ctx context.Context, p string) (n int, id string, err error) {
	o.mu.Lock()
	lately := false
	for at, t := range o.tombs {
		lately = lately || parent(at) == p && time.Since(t.at) < buried
	}
	o.mu.Unlock()
	for range 3 {
		if n, id, err = o.remover.ItemCount(ctx, p); err != nil || n == 0 || !lately {
			break
		}
		select {
		case <-time.After(time.Second):
		case <-ctx.Done():
			return n, id, ctx.Err()
		}
	}
	return n, id, err
}

// isAnother says whether a folder on the server is not the one that a listing has under this name. Somebody can have given that one another name since, and
// have made a new one. Whoever looks again sees that one.
func (d *Drive) isAnother(p, id string) bool {
	was := ""
	d.mu.Lock()
	if f := d.folders[parent(p)]; f != nil {
		// One that was made from here has no number yet.
		was = guid(f.byName[path.Base(p)].ETag)
	}
	d.mu.Unlock()
	if was == "" || id == "" || strings.EqualFold(was, id) {
		return false
	}
	d.forget(path.Join(p, "x"))
	d.forget(p)
	return true
}

// name is where a context has the name of the program that asks for something.
type name struct{}

// Called says how the program is called that asks for something. The log has it.
func Called(ctx context.Context, program string) context.Context {
	return context.WithValue(ctx, name{}, program)
}

func called(ctx context.Context) string {
	if program, _ := ctx.Value(name{}).(string); program != "" {
		return " (" + program + ")"
	}
	return ""
}

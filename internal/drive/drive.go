// Package drive turns a remote library into folders and files that can be read at any place. It
// knows neither SharePoint nor the system it is mounted on, so that each can be replaced.
package drive

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"path"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kanggu12/spoondrive/internal/system"
)

// What can go wrong in a way that a program on the drive should be told apart.
var (
	ErrNotFound = errors.New("not found")
	ErrDenied   = errors.New("this account has no access")
	// ErrSignedOut and ErrOffline pass: what is on the drive is still there.
	ErrSignedOut = errors.New("signed out")
	ErrOffline   = errors.New("no answer from the server")
	ErrChanged   = errors.New("the file changed on the server while it was read")
	ErrNotFile   = errors.New("not a file")
	ErrNotFolder = errors.New("not a folder")
)

// Entry is a file or a folder as its listing describes it.
type Entry struct {
	Name     string
	Folder   bool
	Size     int64
	Modified time.Time
	// ETag names the version. The server gives a file a new one with every change.
	ETag string
	// draft is what is here in the place of what the server has, or nil.
	draft *draft
}

// Draft says whether there is something here that a program wrote, in the place of what the server has.
func (e Entry) Draft() bool { return e.draft != nil }

// InHand says whether a program has it open now that something was written to here.
func (e Entry) InHand() bool {
	if e.draft == nil {
		return false
	}
	e.draft.out.mu.Lock()
	defer e.draft.out.mu.Unlock()
	return e.draft.users > 0
}

// Version is what the server said about a file when it sent a part of it.
type Version struct {
	ETag string
	// Size is of the whole file, or -1 when the server did not say.
	Size int64
}

// Remote is where the files are. Paths have no slash at either end, and "" is the root.
type Remote interface {
	// List returns what is in a folder, and can have one entry more with the name ".", which has the number of the folder itself in its tag.
	List(ctx context.Context, folder string) ([]Entry, error)
	Read(ctx context.Context, file string, off, n int64) ([]byte, Version, error)
}

const (
	// fresh is how long a listing is used again. It is also how late a change made by someone
	// else can show up.
	fresh = 30 * time.Second
	// recent is how old a listing may be to be shown at once while a new one is on its way.
	recent = 10 * time.Minute
	// enough is how long all looks at an older listing together wait for the new one. After that the
	// old one has to do, so that a folder that was seen before opens also without a network.
	enough = 2 * time.Second
	// lone is how long after another folder a program lists one for its own sake, and not on its way through many.
	lone = time.Second
	// mostWait is how many programs can wait for the newest listing within the time of waits. More are a script that starts one after
	// the other.
	mostWait, waits = 4, 10 * time.Second
	// again is how long nothing newer is asked for after the server gave no answer.
	again = 15 * time.Second
	// manyFolders is how many listings are kept before the old ones are thrown out, and manyEntries how
	// many files and folders all of them may have together. An entry takes about half a kilobyte.
	manyFolders = 2000
	manyEntries = 100_000
)

// Drive is a library with the listings and the parts of files that were read last.
type Drive struct {
	remote Remote
	blocks *blocks
	// Activity is what is being read.
	*Activity
	// Name is what a person calls the library. It goes before a path that they are to type.
	Name string
	// Trouble hears of changes that a person should know about, and may be nil. It is set before Allow, and must not wait.
	Trouble func(Trouble)
	// These are set before Allow too, where something may be deleted. The brake is asked before each time, and without one nothing is.
	// Others are all drives of this computer, with this one. Elsewhere returns where a place is on another drive, or "".
	Brake     Brake
	Others    func() []*Drive
	Elsewhere func(p string) string
	// Browses says whether the process with a number is a file manager, and may be nil.
	Browses func(program int) bool
	// Vague is whether the system says of every new file that nothing may be there yet, whatever the program has said. Windows does.
	Vague bool
	// Stands returns the folders at a path and below it that a program is in, as a shell is after cd. It may be nil, and is only asked when a
	// folder is not where it was.
	Stands func(p string) []string
	// Went is told both paths of a folder that somebody else has moved, when somebody here works in it or has it in view. It may be nil, and may
	// take its time.
	Went func(from, to string)
	// Renames is told where a folder is now that is open for changes and that somebody else has only given another name, or a folder above it. was has
	// the paths under which it is open, also those of names that it had in between. It opens the new one too and then returns. With open, that one is
	// open already. Without Renames nobody looks for such folders.
	Renames func(was []string, now string, open bool)
	// Another is told of a folder that is open and has another name now, when another folder has got the old one. It closes that, unless a person has
	// opened it by this name, or the other one is open too: ours are the paths of that one. Traded is told of two that have got the names of each
	// other. Unused is told of one that has nothing from here under its old name any more. These may be nil.
	Another func(p string, ours []string)
	Traded  func(one, other string)
	Unused  func(p string)

	// keepers is held by whoever changes whether folders are kept on this computer, and guards halted: the last one that did this and was told to end.
	keepers sync.Mutex
	halted  *stock
	// mu guards what is known of the folders.
	mu      sync.Mutex
	folders map[string]*folder
	// rushes says until when a program that lists a folder gets an old listing at once, because it is probably on its way through many.
	// slow is until when all of them do, and waited is when some did not.
	rushes map[int]time.Time
	slow   time.Time
	waited []time.Time
	// coming are the requests for listings that are under way.
	coming map[string]*folder
	// goneNumbers are those of folders that were here for the programs in them only, because the server did not have them any more.
	goneNumbers map[string]string
	// forgotten are listings that count no more. The next one is held against them, to find what is new in it.
	forgotten map[string]*folder
	// unread are the news of folders without a listing here, by the paths of the files.
	unread map[string]unread
	// barred is whether the server gave no listing of the library itself the last time, because this account may not see it, or
	// because it is not there any more.
	barred bool
	// missing is whether that was because nothing is there.
	missing bool
	// knocked is when somebody looked last whether that is still so.
	knocked time.Time
	// absent are the folders of which the server has said once that they are not there.
	absent map[string]bool
	// keeping guards noted, which is what the disk has of all that is unread, and unkept, which are the listings that the disk did not
	// have at the last look. It is taken before mu.
	keeping sync.Mutex
	noted   map[string]unread
	unkept  map[string]*folder
	// readersNoted is what the disk has of the programs that have read something here. readersAt is when somebody looked last whether it still is
	// so, readersTook how long that took, and readersDue whether something has gone out since then. began says when a program began, or "" when there
	// is none with that number.
	readersNoted []byte
	readersAt    time.Time
	readersTook  time.Duration
	readersDue   bool
	began        func(program int) string
	// runs says whether a program has not ended yet.
	runs func(program int) bool
	// rests is whether that is under way.
	rests atomic.Bool
	// walk follows programs that go through many files. Its lock is taken before mu.
	walk walk
	// index names everything there is, or is nil where the remote cannot say that.
	index *indexer
	// out has what the server does not have yet, or is nil for a library that is there for reading only.
	out atomic.Pointer[outbox]
	// trail are the moves that were made from here, and kept the numbers of files that were open then.
	trail trail
	kept  sync.Map
	// lookout asks the server about the folders that somebody has in view.
	lookout lookout
}

// folder is one listing, or the request for it that is under way.
type folder struct {
	// done is closed when the fields below are set.
	done    chan struct{}
	entries []Entry
	byName  map[string]Entry
	// self is the number of the folder itself, if the server has said it.
	self string
	err  error
	at   time.Time
	// asked is when the server was asked for it. What changed there after that is not in it.
	asked time.Time
	// began is when the request went out.
	began time.Time
	// direct is whether the server itself has to say what is in the folder, because the index is behind. It is asked for because of a
	// window, and so nobody is asked for a new sign-in.
	direct bool
	// wanted is whether a program waits for it by now, whoever has asked for it.
	wanted atomic.Bool
	// kept is how old the listing on the disk is that says the same, or zero.
	kept time.Time
	// missed is when a newer listing was wanted last and the server did not give one, and why it did not.
	missed time.Time
	why    error
	// rows is the listing in the orders of the walk, which guards them.
	rows [orders]*row
	// news are the files that somebody else has saved, as far as the listing before this one says that, until a while after a program
	// here has seen the new version. One that is gone is among them until somebody has seen that.
	news map[string]news
	// later is what came to be in the folder from here while this listing was on its way. It was asked for before that.
	later []Entry
}

// news is what a file was before somebody saved it. at is when the drive showed the new version to a program first, or zero as long
// as it has shown it to none.
type news struct {
	was Entry
	at  time.Time
	// told is the version because of which something from here went beside the file. A person has heard of that one.
	told Entry
}

// counts says whether that is still worth to know.
func (n news) counts() bool { return n.at.IsZero() || time.Since(n.at) < justNow }

// age is how old a listing is by the clock on the wall, which goes on while the computer sleeps.
func (f *folder) age() time.Duration {
	if age := time.Since(f.at); age >= 0 {
		return age
	}
	// The clock was set back, and nothing is known.
	return recent
}

// began says when a program began. The tests have made-up programs, and say that themselves.
var began = system.Began

// New makes a drive that keeps what was read last in memory. The copies keep the rest on the disk; nil
// keeps none. id tells this library from the others in the same memory and copies.
func New(r Remote, memory *Memory, copies *Copies, id string) *Drive {
	a, news := newActivity(), unreadBefore(copies, id)
	b := newBlocks(r, memory, copies, id, a)
	return &Drive{began: began, runs: system.Runs, unread: news, noted: maps.Clone(news), absent: map[string]bool{}, remote: r, blocks: b, Activity: a, folders: map[string]*folder{}, coming: map[string]*folder{}, forgotten: map[string]*folder{}, index: newIndexer(r, copies, id, b.closed.Load)}
}

// Rest lets go of what was fetched ahead for a program that is gone. It is called now and then.
func (d *Drive) Rest() {
	// Whoever looks after the service finds out by this whether a lock is never given back. All of them have to be among those taken here.
	d.Barred()
	d.index.rest()
	d.out.Load().rest()
	if d.rests.CompareAndSwap(false, true) {
		// The disk can be slow, and whoever calls this has more to do.
		go func() {
			defer d.rests.Store(false)
			d.keep(false)
		}()
	}
	d.walk.mu.Lock()
	defer d.walk.mu.Unlock()
	// What was fetched ahead for a program that went on elsewhere. The walk would hold on to it.
	if d.walk.last != nil && time.Since(d.walk.at) > apart {
		d.begin()
	}
}

// Close forgets what is known of this library, and keeps no more copies. Files that are open can
// still be read, and Reopen takes it into use again. What is kept of folders stays on the disk, and Keeps goes on with it.
func (d *Drive) Close() {
	if o := d.out.Load(); o != nil {
		o.mu.Lock()
		o.restMinds(true)
		o.mu.Unlock()
	}
	d.blocks.closed.Store(true)
	d.keepsNothing()
	d.walk.mu.Lock()
	d.begin()
	d.walk.mu.Unlock()
	d.blocks.forget()
	d.index.forget()
	d.mu.Lock()
	defer d.mu.Unlock()
	d.left(d.unread)
	clear(d.forgotten)
	clear(d.folders)
	// A listing on its way was asked for by somebody who may have signed out by now.
	clear(d.coming)
}

// Barred says whether nothing in this library can be opened by this account.
func (d *Drive) Barred() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.barred
}

// Missing says whether nothing is at the address of this library, as far as this account can see.
func (d *Drive) Missing() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.barred && d.missing
}

// Knock finds out whether a library that is barred can be opened again. No program may look into it any more, and once can be a mistake
// of the server.
func (d *Drive) Knock(ctx context.Context) {
	d.mu.Lock()
	early := !d.barred || time.Since(d.knocked) < again
	if !early {
		d.knocked = time.Now()
	}
	d.mu.Unlock()
	if !early {
		_, _ = d.List(ctx, "")
	}
}

// Check finds out whether the folder of the library is still there, although no program looks into it. For one that was turned on by its own address
// nothing else says so. Whoever asks often gets the answer of the last minute.
func (d *Drive) Check(ctx context.Context) {
	d.mu.Lock()
	early := time.Since(d.knocked) < latest
	if !early {
		d.knocked = time.Now()
	}
	d.mu.Unlock()
	if !early {
		d.newest(ctx, "")
	}
}

// letsIn notes that the server gave an answer about something in the library.
func (d *Drive) letsIn() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.barred = false
}

// Reopen takes a library that was closed into use. The system can still have files and folders of
// it that lead here, so it has to be the same one.
func (d *Drive) Reopen() { d.blocks.closed.Store(false) }

// List returns what is in a folder. A listing that is some minutes old comes at once, and Watch tells of the news in the one after it.
func (d *Drive) List(ctx context.Context, p string) ([]Entry, error) { return d.list(ctx, p, recent) }

// Look is List for a program that hears no news later. It waits a moment for the server when nothing newer is known, as the old
// listing would be all that a person gets to see. A program that goes through many folders waits like that only for the first one.
func (d *Drive) Look(ctx context.Context, p string) ([]Entry, error) {
	old, began, who := recent, time.Now(), asks(ctx)
	d.mu.Lock()
	maps.DeleteFunc(d.rushes, func(_ int, until time.Time) bool { return began.After(until) })
	// A script that runs ls for one folder after the other is another program each time.
	d.waited = slices.DeleteFunc(d.waited, func(at time.Time) bool { return began.Sub(at) > waits })
	if _, rushes := d.rushes[who]; !rushes && len(d.waited) < mostWait && began.After(d.slow) {
		old, d.waited = fresh, append(d.waited, began)
	}
	d.mu.Unlock()
	all, err := d.list(ctx, p, old)
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.rushes == nil {
		d.rushes = map[int]time.Time{}
	}
	d.rushes[who] = time.Now().Add(lone)
	if time.Since(began) >= enough {
		// The server takes its time, and nobody should wait like that for one folder after the other.
		d.slow = time.Now().Add(fresh)
	}
	return all, err
}

// Names returns what is in a folder for the system, which looks for a name there. That shows nothing to anybody.
func (d *Drive) Names(ctx context.Context, p string) (names []string, err error) {
	all, err := led(ctx, d, p, func(p string) ([]Entry, error) {
		all, _, err := d.shown(ctx, p, recent)
		return all, err
	})
	for _, e := range all {
		names = append(names, e.Name)
	}
	return names, err
}

func (d *Drive) list(ctx context.Context, p string, old time.Duration) ([]Entry, error) {
	return led(ctx, d, p, func(p string) ([]Entry, error) {
		all, _, err := d.shown(ctx, p, old)
		if err == nil {
			d.saw(p, all)
			d.step(p, true)
		}
		return all, err
	})
}

// saw notes that a program has got a listing, with all that is new in it.
func (d *Drive) saw(p string, all []Entry) {
	d.mu.Lock()
	defer d.mu.Unlock()
	f := d.folders[p]
	if f == nil || len(f.news) == 0 {
		return
	}
	byName := make(map[string]Entry, len(all))
	for _, e := range all {
		byName[e.Name] = e
	}
	for name, n := range f.news {
		if !n.at.IsZero() {
			continue
		}
		is, there := f.byName[name]
		switch e, shown := byName[name]; {
		case !there && !shown:
			// It is gone, and whatever comes with this name is another file.
			delete(f.news, name)
		case there && shown && alike(e, is):
			f.news[name] = news{was: n.was, at: time.Now()}
		}
	}
}

// last returns the last listing of a folder, also one that counts no more. What nobody has seen is noted in that too. mu is held.
func (d *Drive) last(p string) *folder { return cmp.Or(d.folders[p], d.forgotten[p]) }

// sawOne notes that a program has got to know a file as it is now: it has read it, or could not delete it because of that version. A
// program that only asks for a name is not one of them. The system asks before everything that a program does with a file.
func (d *Drive) sawOne(p string, e Entry) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if f := d.last(parent(p)); f != nil {
		if n, there := f.news[e.Name]; there && n.at.IsZero() && alike(e, f.byName[e.Name]) {
			f.news[e.Name] = news{was: n.was, at: time.Now()}
		}
	}
}

// unseen says that no program here had got this version of a file by since, and what the file was before that. A file that is new was
// nothing. What a listing had is for a program to write over, as rsync does it at once.
func (d *Drive) unseen(p string, now Entry, since time.Time) (was Entry, is bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	f := d.last(parent(p))
	if f == nil {
		return was, false
	}
	n, there := f.news[path.Base(p)]
	if !there || !n.at.IsZero() && !n.at.After(since) || !alike(now, f.byName[path.Base(p)]) || n.told.Name != "" && alike(now, n.told) {
		return was, false
	}
	return n.was, true
}

// beside notes that something from here went beside a file because of a version that somebody else has saved. There is one copy for each
// of those, and not one more each time that a program saves without a look at the file. To delete it, somebody still has to see it.
func (d *Drive) beside(p string, now Entry) {
	d.patch(p, now, false)
	d.mu.Lock()
	defer d.mu.Unlock()
	if f := d.last(parent(p)); f != nil {
		if n, there := f.news[path.Base(p)]; there {
			n.told = now
			n.told.Name = path.Base(p)
			f.news[path.Base(p)] = n
		}
	}
}

// shown returns what is in a folder for whoever looks at it: what the server has, and over that what is only here.
func (d *Drive) shown(ctx context.Context, p string, old time.Duration) ([]Entry, *folder, error) {
	f, err := d.folder(ctx, p, old)
	if err != nil {
		return nil, nil, err
	}
	if o := d.out.Load(); o != nil {
		return o.over(p, f), f, nil
	}
	return f.entries, f, nil
}

// Latest returns what is in a folder now, as far as can be found out: for somebody who asks once and does not come
// back a moment later for what is newer. If it is from before, old says why, and at when it was so.
func (d *Drive) Latest(ctx context.Context, p string) (all []Entry, at time.Time, old, err error) {
	var f *folder
	all, err = led(ctx, d, p, func(p string) (all []Entry, err error) {
		all, f, err = d.shown(ctx, p, fresh)
		return all, err
	})
	if err != nil {
		return nil, at, nil, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if f.age() > fresh {
		if old = f.why; old == nil {
			old = ErrNoAnswer
		}
	}
	return all, f.at, old, nil
}

// Lookup returns one entry. It comes out of the listing of its folder, so that a program that
// asks about every file of a folder, as ls -l does, costs one request and not one for each.
func (d *Drive) Lookup(ctx context.Context, p string) (Entry, error) {
	return led(ctx, d, p, func(p string) (Entry, error) { return d.lookup(ctx, p) })
}

func (d *Drive) lookup(ctx context.Context, p string) (Entry, error) {
	if p == "" {
		return Entry{Folder: true}, nil
	}
	if e, is := d.out.Load().kept(ctx, p); is {
		return e, nil
	}
	if d.maybeNew(p) {
		d.newest(ctx, parent(p))
	}
	e, err := d.entry(ctx, p, recent)
	if errors.Is(err, ErrNotFound) && d.maybeNew(p) {
		// The listing has just come out of the index, and that is from a while ago too.
		d.newest(ctx, parent(p))
		return d.entry(ctx, p, recent)
	}
	return e, err
}

// maybeNew says whether somebody may have made a file or a folder since its folder was listed. What a listing does have can be shown at
// once, and a newer one comes behind the scenes. That something is not there is an answer that a program does not ask for again.
func (d *Drive) maybeNew(p string) bool {
	name := path.Base(p)
	if habitual(name) {
		return false
	}
	if o := d.out.Load(); o != nil {
		if _, _, known := o.quick(p); known || o.unborn(parent(p)) {
			return false
		}
	}
	now := time.Now()
	d.mu.Lock()
	defer d.mu.Unlock()
	f := d.remembered(parent(p))
	if f == nil || f.age() < fresh || time.Since(f.missed) < again || now.Before(d.slow) {
		// It is asked for anyway, or there is nothing newer to be had.
		return false
	}
	if _, there := f.byName[name]; there {
		return false
	}
	if slices.ContainsFunc(f.entries, func(e Entry) bool { return strings.EqualFold(e.Name, name) }) {
		// Windows takes this name for that one, and SharePoint does too.
		return false
	}
	// A program that asks for a name in one folder after the other does not wait in all of them.
	d.waited = slices.DeleteFunc(d.waited, func(at time.Time) bool { return now.Sub(at) > waits })
	if len(d.waited) >= mostWait {
		return false
	}
	d.waited = append(d.waited, now)
	return true
}

// MakeSure has the server say what is in the folder of something now, unless it has just done so. It is for one answer to a person, and not for
// all that programs ask.
func (d *Drive) MakeSure(ctx context.Context, p string) {
	d.mu.Lock()
	have := d.folders[parent(p)]
	d.mu.Unlock()
	if have == nil || have.age() > 5*time.Second {
		d.newest(ctx, parent(p))
	}
}

// newest has the server list a folder, and waits a moment for that.
func (d *Drive) newest(ctx context.Context, p string) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		// Whether that worked is seen in the listing.
		_, _ = d.renew(p)
	}()
	t := time.NewTimer(enough)
	defer t.Stop()
	select {
	case <-done:
	case <-ctx.Done():
	case <-t.C:
		// The server takes its time, and nobody should wait like that for one name after the other.
		d.mu.Lock()
		defer d.mu.Unlock()
		d.slow = time.Now().Add(fresh)
	}
}

// habitual says whether programs ask for a name in every folder they come to. It is hardly ever there, and nobody has just made it for them.
func habitual(whole string) bool {
	name := strings.ToLower(whole)
	switch name {
	case "desktop.ini", "thumbs.db", "ehthumbs.db", "ehthumbs_vista.db", "folder.jpg", "folder.gif", "autorun.inf", "system volume information", "$recycle.bin":
		return true
	}
	// Those of Unix, as .git and .hidden, and what programs make for themselves while they save. That never goes to the server.
	return strings.HasPrefix(name, ".") || scratch(whole)
}

// Here returns what is known of something in a library, without a question to the server.
func (d *Drive) Here(p string) (Entry, bool) {
	o := d.out.Load()
	if o != nil {
		if e, err, known := o.quick(p); known {
			return e, err == nil
		}
	}
	d.mu.Lock()
	f := d.folders[parent(p)]
	d.mu.Unlock()
	if f == nil {
		return Entry{}, false
	}
	if o != nil {
		return o.find(p, f)
	}
	e, there := f.byName[path.Base(p)]
	return e, there
}

// Current says whether an entry is still what the server has, as far as can be found out. Somebody
// may have saved the file since its folder was listed, and what is known of it leads nowhere then.
func (d *Drive) Current(ctx context.Context, p string, e Entry) bool {
	p = d.leads(ctx, p)
	now, err := d.entry(ctx, p, fresh)
	if errors.Is(err, ErrNotFound) {
		return false
	}
	if err != nil {
		return true
	}
	if now.draft != nil || e.draft != nil {
		// The file goes on under its number while somebody writes to it.
		return now.draft == e.draft || now.draft != nil && d.number(p, now) == d.number(p, e)
	}
	return now.ETag == e.ETag && now.Size == e.Size && now.Modified.Equal(e.Modified)
}

func (d *Drive) entry(ctx context.Context, p string, shown time.Duration) (Entry, error) {
	o := d.out.Load()
	if o != nil {
		if e, err, known := o.quick(p); known {
			return e, err
		}
		if e, is := o.kept(ctx, p); is {
			return e, nil
		}
	}
	f, err := d.folder(ctx, parent(p), shown)
	if err != nil {
		return Entry{}, err
	}
	e, found := f.byName[path.Base(p)]
	if o != nil {
		e, found = o.find(p, f)
	}
	if !found {
		return Entry{}, ErrNotFound
	}
	return e, nil
}

// folder returns a listing, from memory while it is fresh. One that is not older than shown is
// good enough too, and asked for again behind the scenes. Callers that want the same one at the
// same time share a request.
func (d *Drive) folder(ctx context.Context, p string, shown time.Duration) (*folder, error) {
	o := d.out.Load()
	if _, kept := o.kept(ctx, p); kept || o != nil && o.unborn(p) {
		// Made here, and the server knows nothing of it yet, or not any more.
		now := time.Now()
		return &folder{at: now, asked: now, byName: map[string]Entry{}}, nil
	}
	d.mu.Lock()
	have := d.remembered(p)
	var age time.Duration
	if have != nil {
		// While the server is away there is no use in asking for each file again.
		if age = have.age(); age < fresh || time.Since(have.missed) < again {
			d.mu.Unlock()
			return have, nil
		}
	}
	next := d.coming[p]
	if next == nil {
		next = d.start(p)
	}
	d.mu.Unlock()

	// With nothing to show, the only way is to wait.
	var tooLong <-chan time.Time
	if have != nil {
		if age < shown {
			return have, nil
		}
		// Whoever comes later waits only for what is left of the time.
		t := time.NewTimer(enough - time.Since(next.began))
		defer t.Stop()
		tooLong = t.C
	}
	next.wanted.Store(true)
	select {
	case <-next.done:
		if next.direct && errors.Is(next.err, ErrSignedOut) {
			// Nobody was asked for a new sign-in when it went out. Now somebody waits.
			return d.folder(ctx, p, shown)
		}
		// Signed out or offline: what was there is still there. Any other failure is about the
		// folder itself and has to be told.
		if have != nil && (errors.Is(next.err, ErrSignedOut) || errors.Is(next.err, ErrOffline)) {
			d.mu.Lock()
			defer d.mu.Unlock()
			// It can have other versions now: those that are on this computer.
			return cmp.Or(d.folders[p], have), nil
		}
		if _, kept := o.kept(ctx, p); kept {
			// Somebody else has deleted it, and that has just come out.
			return d.folder(ctx, p, shown)
		}
		return next, next.err
	case <-tooLong:
		return have, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// remembered returns the listing that is here, or nil: the one in memory, or else the one on the disk from before the last
// start. mu is held, but not while the disk is asked.
func (d *Drive) remembered(p string) *folder {
	if have := d.folders[p]; have != nil {
		return have
	}
	d.mu.Unlock()
	old := d.copied(p)
	d.mu.Lock()
	if old != nil && d.another(p, old) {
		// The one on the disk is of a folder that had this name before the last start.
		old = nil
	}
	if d.folders[p] == nil && old != nil && !d.blocks.closed.Load() {
		d.makeRoom()
		d.recalls(p, old)
		d.folders[p] = old
	}
	return d.folders[p]
}

// another says whether the listing above has another folder at a path than the one that an old listing is of. mu is held.
func (d *Drive) another(p string, old *folder) bool {
	above := d.last(parent(p))
	if p == "" || old.self == "" || above == nil || above.at.Before(old.at) {
		// Nobody has looked at the one above since, and then it says nothing about this one.
		return false
	}
	is := guid(above.byName[path.Base(p)].ETag)
	return is != "" && !strings.EqualFold(is, old.self)
}

// start sends the request for a listing. mu is held.
func (d *Drive) start(p string) *folder {
	f := d.expect(p)
	go d.fetch(p, f)
	return f
}

// expect has everybody who wants a listing wait for the same one. mu is held.
func (d *Drive) expect(p string) *folder {
	f := &folder{done: make(chan struct{}), began: time.Now()}
	d.coming[p] = f
	return f
}

// fetch fills a listing. It does not end with the caller that started it, because others may
// have joined.
func (d *Drive) fetch(p string, f *folder) {
	ctx := context.Background()
	var entries []Entry
	var at time.Time
	indexed, onDisk := false, false
	if f.direct {
		// The library has just changed, and the index does not know that yet.
		ctx = Yielding(Unattended(ctx), func() bool { return !f.wanted.Load() })
	} else {
		entries, at, onDisk, indexed = d.index.listing(p)
	}
	asked := at
	var err error
	if !indexed {
		asked = time.Now()
		if entries, err = d.remote.List(ctx, p); err == nil {
			d.index.listed(p, slices.DeleteFunc(slices.Clone(entries), func(e Entry) bool { return e.Name == itself }), asked)
		}
		at = time.Now().Round(0)
	}
	switch {
	case err == nil:
		// What is open for changes comes first, because it says where the rest can go.
		d.astray(ctx, p, entries, false)
		entries = d.missed(ctx, p, entries, asked)
	case errors.Is(err, ErrNotFound):
		d.astray(ctx, p, nil, true)
		err = d.lostFolder(ctx, p)
	}
	// What was there when the server was asked last is there still, as far as anybody knows.
	var old []Entry
	var since time.Time
	known := false
	// here is what this computer has of a folder that is kept on it.
	var here ledger
	if errors.Is(err, ErrSignedOut) || errors.Is(err, ErrOffline) {
		old, since, onDisk, known = d.index.before(p)
		is, at, kept := d.blocks.stock.Load().known(p)
		if here = is; kept && (!known || !at.Before(since)) {
			old, since, onDisk, known = slices.Clone(is.All), at, false, true
		}
	}
	f.fill(entries)
	d.mu.Lock()
	if have := d.last(p); have != nil && indexed {
		// The index says no numbers of folders, and those from before are still right.
		f.numbers(have)
	}
	away := err
	if known = known && d.coming[p] == f && (d.folders[p] == nil || since.After(d.folders[p].at)); known {
		if have := d.folders[p]; have != nil {
			for i, e := range old {
				// The tags of an index come later than the rest, and the copies of a file are found by its tag.
				if o, there := have.byName[e.Name]; there && e.ETag == "" && o.Folder == e.Folder && o.Size == e.Size && o.Modified.Equal(e.Modified) {
					old[i] = o
				}
			}
		}
		if now := d.blocks.instead(p, old, here); now != nil {
			old = now
		}
		f.fill(old)
		err, at, asked = nil, since, since
	}
	if answers := err == nil && !indexed && !known; answers || p == "" && (errors.Is(err, ErrDenied) || errors.Is(err, ErrNotFound)) {
		d.barred, d.missing = !answers, errors.Is(err, ErrNotFound)
	}
	f.asked = asked
	f.err, f.at = err, at
	if err == nil {
		f.amend()
	}
	if d.coming[p] != f {
		// The library was closed meanwhile. Whoever waits gets the answer, and nobody else.
		d.mu.Unlock()
		close(f.done)
		return
	}
	delete(d.coming, p)
	gone := false
	switch {
	case errors.Is(err, ErrSignedOut) || errors.Is(err, ErrOffline):
		if have := d.folders[p]; have != nil && !(f.direct && errors.Is(err, ErrSignedOut)) {
			have.missed, have.why = time.Now(), err
			if now := d.blocks.instead(p, have.entries, here); now != nil {
				// Others may be reading the one before.
				next := &folder{done: have.done, at: have.at, asked: have.asked, began: have.began, kept: have.kept, missed: have.missed, why: have.why, self: have.self, news: maps.Clone(have.news)}
				next.fill(now)
				d.folders[p] = next
			}
		}
	case err == nil:
		d.recalls(p, f)
		f.compare(d.last(p))
		delete(d.forgotten, p)
		delete(d.absent, p)
		have := d.folders[p]
		if have != nil && f.at.Sub(have.kept) < recent/2 && d.shelf(p).Has(d.listing(p)) && slices.EqualFunc(have.entries, f.entries, same) {
			// What is on the disk says the same.
			f.kept = have.kept
		}
		if (indexed || known) && onDisk && (have == nil || slices.EqualFunc(have.entries, f.entries, same)) {
			// The index is on the disk, and has this in it. Where the disk has an older listing too, that has to go: after a restart it
			// would look as if nobody had seen what is new in this one.
			f.kept = at
		}
		if known {
			f.missed, f.why = time.Now(), away
		}
		d.makeRoom()
		d.folders[p] = f
		d.isThere(p, f)
	case errors.Is(err, ErrNotFound) || errors.Is(err, ErrDenied):
		// Once can be a mistake of the server. The next listing is held against the one before all the same.
		if have := d.folders[p]; have != nil {
			d.aside(p, have)
			delete(d.folders, p)
		}
		if errors.Is(err, ErrNotFound) {
			if d.absent[p] {
				// The folder is gone, and what was known about it with it.
				delete(d.forgotten, p)
				d.drops(p)
			}
			if len(d.absent) >= manyFolders {
				clear(d.absent)
			}
			d.absent[p] = true
		}
		gone = true
	}
	unseen := len(f.news) > 0
	d.mu.Unlock()
	close(f.done)
	// After the answer is out: a slow disk then costs nobody any time.
	if gone {
		// The folder above has it still, by what the index says.
		d.index.doubt(p)
		d.index.doubt(parent(p))
		d.erase(p)
	} else if err == nil && f.kept.IsZero() {
		// What nobody has seen goes first. With the new listing alone on the disk, all in it would look seen after a restart.
		if !unseen || d.keepUnread() {
			d.copy(p, f)
		}
	}
	if err == nil {
		d.out.Load().listedAgain(p, f.byName, asked)
		d.out.Load().looksInto()
		// Somebody may have the one before on the screen.
		d.tell(p, false)
	}
}

// itself is the name of the entry in a listing that is about the folder itself. It says its number.
const itself = "."

// numbers takes the numbers of folders from an older listing where this one has none.
func (f *folder) numbers(have *folder) {
	f.self = cmp.Or(f.self, have.self)
	for i, e := range f.entries {
		if was := have.byName[e.Name]; e.Folder && e.ETag == "" && was.Folder {
			f.entries[i].ETag = was.ETag
			f.byName[e.Name] = f.entries[i]
		}
	}
}

// same says whether two entries tell the same.
func same(a, b Entry) bool {
	return a.Name == b.Name && a.Folder == b.Folder && a.Size == b.Size && a.ETag == b.ETag && a.Modified.Equal(b.Modified)
}

// listing is the name of a listing among the copies. Those of files go on after the path, so the two never meet.
func (d *Drive) listing(p string) string { return d.blocks.id + "\x00" + p + "\x00/" }

// sent keeps the sum of what went to the server from here, by the number that the file has there. What SharePoint does to a file
// afterwards is then no change of somebody else, also when the drive has started again meanwhile.
func (d *Drive) sent(e Entry, of string) {
	if of != "" {
		d.blocks.copies.Replace(d.sentAs(e), "", []byte(of), func() bool { return !d.blocks.closed.Load() })
	}
}

// sentLast returns the sum of what went into a file from here last, if that is still known.
func (d *Drive) sentLast(e Entry) string {
	of, _, _ := d.blocks.copies.Get(d.sentAs(e))
	return string(of)
}

// sentAs is the name of such a sum among the copies.
func (d *Drive) sentAs(e Entry) string {
	if guid(e.ETag) == "" {
		return ""
	}
	return d.blocks.id + "\x00" + guid(e.ETag) + "\x00sent"
}

// copy puts a listing on the disk, and says whether the disk has taken it.
func (d *Drive) copy(p string, f *folder) bool {
	if d.blocks.copies == nil {
		return false
	}
	all, err := json.Marshal(append(slices.Clip(f.entries), Entry{Name: itself, Folder: true, ETag: "{" + f.self + "}"}))
	if err != nil {
		return false
	}
	d.mu.Lock()
	at := f.at
	d.mu.Unlock()
	// Without a connection this is the way to what is kept on this computer.
	to := d.shelf(p)
	current := func() bool {
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.folders[p] == f
	}
	if !to.Replace(d.listing(p), at.Format(time.RFC3339Nano), all, func() bool {
		// Somebody can have given up the folders meanwhile, and nobody would delete it there any more.
		return current() && d.shelf(p) == to
	}) {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	f.kept = at
	return true
}

// shelf is where the listing of a folder is on the disk: beside what is kept of the folders on this computer, or among the other copies.
func (d *Drive) shelf(p string) *Copies {
	if s := d.blocks.stock.Load(); s.leads(p) {
		return s.copies
	}
	return d.blocks.copies
}

// erase deletes the listing of a folder from the disk.
func (d *Drive) erase(p string) {
	d.blocks.copies.Drop(d.listing(p))
	if to := d.shelf(p); to != d.blocks.copies {
		to.Drop(d.listing(p))
	}
}

// copied returns a listing from the disk, or nil.
func (d *Drive) copied(p string) *folder {
	data, at, found := d.shelf(p).Get(d.listing(p))
	if !found {
		// It can be from before somebody chose the folder, or from before they gave it up.
		data, at, found = d.blocks.copies.Get(d.listing(p))
	}
	if !found {
		return nil
	}
	f := &folder{done: make(chan struct{})}
	var entries []Entry
	var err error
	if f.at, err = time.Parse(time.RFC3339Nano, at); err != nil || json.Unmarshal(data, &entries) != nil {
		return nil
	}
	f.fill(entries)
	f.kept = f.at
	close(f.done)
	return f
}

// fill takes the entries of an answer.
func (f *folder) fill(entries []Entry) {
	f.byName = make(map[string]Entry, len(entries))
	for _, e := range entries {
		if e.Name == itself {
			f.self = cmp.Or(guid(e.ETag), f.self)
		}
		// A name is one step down and nothing else, whatever the server sends.
		if e.Name == "" || e.Name == "." || e.Name == ".." || strings.ContainsAny(e.Name, "/\x00") {
			continue
		}
		// The same name twice would be one file for the system. The first one stays.
		if _, twice := f.byName[e.Name]; twice {
			continue
		}
		f.byName[e.Name] = e
		f.entries = append(f.entries, e)
	}
}

// makeRoom throws out the older half of the listings when there are many. What the server says later about a folder is held against the
// listing before that, so one that would be missed then stays. mu is held.
func (d *Drive) makeRoom() {
	entries := 0
	for _, f := range d.folders {
		entries += len(f.entries)
	}
	many := func() bool { return len(d.folders) >= manyFolders || entries >= manyEntries }
	if !many() {
		return
	}
	// Those that the disk does not have come last. After a save that takes a moment.
	alone := func(p string) int {
		if d.blocks.copies != nil && d.folders[p].kept.IsZero() {
			return 1
		}
		return 0
	}
	older := func(a, b string) int { return d.folders[a].at.Compare(d.folders[b].at) }
	old := slices.SortedFunc(maps.Keys(d.folders), func(a, b string) int { return cmp.Or(alone(a)-alone(b), older(a, b)) })
	// The newest one stays, however long it is: somebody looks at it now.
	newest := slices.MaxFunc(old, older)
	for _, p := range old {
		if len(d.folders) <= manyFolders/2 && entries <= manyEntries/2 || alone(p) == 1 && !many() {
			return
		}
		if p == newest || d.coming[p] != nil {
			// The answer that is on its way is held against this one.
			continue
		}
		entries -= len(d.folders[p].entries)
		d.folders[p].leaves(p, d.unread)
		delete(d.folders, p)
	}
}

// forget drops the listing that a path is in, so that the next look at it asks the server.
func (d *Drive) forget(p string) {
	p = parent(p)
	d.mu.Lock()
	if have := d.folders[p]; have != nil {
		d.aside(p, have)
		delete(d.folders, p)
	}
	d.mu.Unlock()
	d.index.doubt(p)
	d.erase(p)
}

// aside keeps a listing that counts no more, so that the next one is held against it. mu is held.
func (d *Drive) aside(p string, f *folder) {
	if len(d.forgotten) >= manyFolders/10 {
		// Nobody has looked at most of these since.
		for at, f := range d.forgotten {
			if d.coming[at] == nil {
				f.leaves(at, d.unread)
				delete(d.forgotten, at)
			}
		}
	}
	d.forgotten[p] = f
}

// amend puts what came into the folder from here after a listing was asked for into it, unless it has something newer there already.
func (f *folder) amend() {
	for _, e := range f.later {
		is, there := f.byName[e.Name]
		if there && (is.Folder || guid(is.ETag) != "" && (guid(is.ETag) != guid(e.ETag) || turn(is.ETag) >= turn(e.ETag))) {
			continue
		}
		f.entries = append(slices.DeleteFunc(f.entries, func(o Entry) bool { return o.Name == e.Name }), e)
		f.byName[e.Name] = e
	}
	f.later = nil
}

// patch puts what the server has at a path now into what is known of its folder, so that it need not be asked for that. ours is whether
// it went there from here, and otherwise nobody here has seen it yet.
func (d *Drive) patch(p string, e Entry, ours bool) {
	above := parent(p)
	d.index.doubt(above)
	d.mu.Lock()
	if coming := d.coming[above]; coming != nil {
		coming.later = append(coming.later, e)
	}
	if have := d.folders[above]; have != nil {
		next := &folder{done: have.done, at: have.at, asked: have.asked, began: have.began, missed: have.missed, why: have.why, self: have.self, byName: maps.Clone(have.byName), news: maps.Clone(have.news)}
		if ours {
			delete(next.news, e.Name)
		} else if was, there := have.byName[e.Name]; !there || !alike(was, e) {
			// Otherwise a listing with it has come meanwhile, and that has noted what was there before.
			if n, unseen := have.news[e.Name]; !unseen || !n.at.IsZero() {
				next.note(e.Name, news{was: was})
			}
		}
		next.entries = slices.DeleteFunc(slices.Clone(have.entries), func(o Entry) bool { return o.Name == e.Name })
		next.entries = append(next.entries, e)
		next.byName[e.Name] = e
		d.folders[above] = next
	}
	d.mu.Unlock()
	// The one on the disk has the version before, and would show that after a restart.
	d.erase(above)
	d.tell(above, false)
	if ours {
		// What was saved here shall open without a connection too.
		d.blocks.stock.Load().saved(p, e)
	}
}

// moved notes that something has another place on the server now. sure is whether nobody else has saved it meanwhile. What nobody here
// has seen before is as new in the other place.
func (d *Drive) moved(from, to string, now Entry, sure bool) {
	d.mu.Lock()
	var n news
	noted := false
	if f := d.last(parent(from)); f != nil {
		n, noted = f.news[path.Base(from)]
	}
	inside, apart := map[string]*folder{}, map[string]unread{}
	if now.Folder {
		id := guid(now.ETag)
		for at, u := range d.unread {
			if below(from, at) && d.belongs(from, id, parent(at)) {
				apart[to+at[len(from):]] = u
			}
		}
		for _, all := range []map[string]*folder{d.forgotten, d.folders} {
			for at, f := range all {
				if below(from, at) && slices.ContainsFunc(slices.Collect(maps.Values(f.news)), news.counts) && d.belongs(from, id, at) {
					inside[to+at[len(from):]] = f
				}
			}
		}
	}
	d.mu.Unlock()
	d.unlist(from, now.Folder)
	if now.Folder {
		d.unlist(to, true)
		d.mu.Lock()
		// The next listing is held against them.
		maps.Copy(d.forgotten, inside)
		maps.Copy(d.unread, apart)
		d.mu.Unlock()
	}
	if now.Folder {
		// What is kept of it opens without a connection from now on too.
		d.blocks.stock.Load().moves(from, to)
	}
	d.patch(to, now, sure)
	if now.Folder {
		// What is in it has no listing under the new path, and without a connection nobody gets to the files then, although they are here.
		d.blocks.stock.Load().renamed(from, to)
	}
	if now.Folder || !sure || !noted || !n.counts() {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if f, name := d.folders[parent(to)], path.Base(to); f != nil && alike(now, f.byName[name]) {
		f.note(name, n)
	}
}

// belongs says whether what is listed at a path is in the folder with a number that is or was at top. Somebody can have made another folder with
// the name of that one since, or of one in it. The listing of a folder then has another number than the listing above it has for that name. mu is held.
func (d *Drive) belongs(top, id, p string) bool {
	for {
		is := ""
		if f := d.last(p); f != nil {
			is = f.self
		}
		if p == top {
			return is == "" || id == "" || strings.EqualFold(is, id)
		}
		if above := d.last(parent(p)); above != nil && is != "" {
			// One that was made from here has no number there before that is listed again.
			if e, there := above.byName[path.Base(p)]; there && guid(e.ETag) != "" && !strings.EqualFold(guid(e.ETag), is) {
				return false
			}
		}
		if p == "" {
			return true
		}
		p = parent(p)
	}
}

// compare notes what is new in a listing after the one before.
func (f *folder) compare(before *folder) {
	if before == nil {
		return
	}
	for name, n := range before.news {
		// Of several versions that nobody here has seen, the one before the first counts.
		if n.counts() {
			f.note(name, n)
		}
	}
	for _, was := range before.entries {
		if was.Folder {
			continue
		}
		e, there := f.byName[was.Name]
		if n, noted := f.news[was.Name]; noted && n.at.IsZero() || there && (e.Folder || alike(was, e)) {
			continue
		}
		// Another version, or none any more.
		f.note(was.Name, news{was: was})
	}
	for _, e := range f.entries {
		if _, there := before.byName[e.Name]; there || e.Folder {
			continue
		}
		if n, noted := f.news[e.Name]; !noted || !n.at.IsZero() {
			// It is new, and was nothing before.
			f.note(e.Name, news{})
		}
	}
	if len(f.news) > len(f.byName)+manyGone {
		maps.DeleteFunc(f.news, func(name string, _ news) bool { _, there := f.byName[name]; return !there })
	}
}

// note adds something to the news.
func (f *folder) note(name string, n news) {
	if f.news == nil {
		f.news = map[string]news{}
	}
	f.news[name] = n
}

// alike says whether nobody has saved a file between two listings. The server gives it another tag by itself now and then, and keeps
// its time and its size then.
func alike(a, b Entry) bool {
	if a.ETag != "" && a.ETag == b.ETag {
		// What went out from here had the time of this computer until the first listing with it.
		return true
	}
	return a.Size == b.Size && a.Modified.Equal(b.Modified) && (a.ETag == "" || b.ETag == "" || guid(a.ETag) == guid(b.ETag))
}

// without returns a listing that does not have a name. Others may be reading the one before.
func (f *folder) without(name string) *folder {
	next := &folder{done: f.done, at: f.at, asked: f.asked, began: f.began, missed: f.missed, why: f.why, self: f.self, byName: maps.Clone(f.byName), news: maps.Clone(f.news)}
	next.entries = slices.DeleteFunc(slices.Clone(f.entries), func(o Entry) bool { return o.Name == name })
	delete(next.byName, name)
	delete(next.news, name)
	return next
}

// unlist takes something out of all that is known of its folder, because it is not there any more. What is on its way was asked for
// before that, and whoever waits for it gets it alone.
func (d *Drive) unlist(p string, isFolder bool) {
	above := parent(p)
	d.index.doubt(above)
	d.mu.Lock()
	delete(d.coming, above)
	d.drops(p)
	if have := d.folders[above]; have != nil {
		d.folders[above] = have.without(path.Base(p))
	}
	var gone []string
	if isFolder {
		// Its own listing can be on the disk and not in memory.
		gone = append(gone, p)
		if have := d.forgotten[above]; have != nil {
			// The next listing is held against this one, and what it has with that name is another folder.
			d.forgotten[above] = have.without(path.Base(p))
		}
		for _, all := range []map[string]*folder{d.folders, d.coming, d.forgotten} {
			for at := range all {
				if below(p, at) {
					gone = append(gone, at)
					delete(all, at)
				}
			}
		}
	}
	d.mu.Unlock()
	d.tell(above, false)
	d.erase(above)
	if isFolder {
		d.index.doubtBelow(p)
	}
	for _, at := range gone {
		d.erase(at)
	}
	// Nor is it there without a connection.
	d.blocks.stock.Load().turns(p, nil)
}

// below says whether a path is a folder or something below it.
func below(folder, p string) bool {
	return p == folder || folder == "" || strings.HasPrefix(p, folder) && p[len(folder)] == '/'
}

// guid is the number in an ETag, which a file keeps as long as it is there, wherever it goes.
func guid(etag string) string {
	_, rest, _ := strings.Cut(etag, "{")
	id, _, _ := strings.Cut(rest, "}")
	return strings.ToLower(id)
}

// parent returns the folder that a path is in, with "" for the root.
func parent(p string) string {
	if at := strings.LastIndexByte(p, '/'); at >= 0 {
		return p[:at]
	}
	return ""
}

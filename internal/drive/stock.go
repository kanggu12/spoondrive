package drive

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kanggu12/spoondrive/internal/system"
)

const (
	// rounds is how often somebody looks whether anything is new in the folders that are kept on this computer. What a person sees in
	// between comes sooner.
	rounds = 10 * time.Minute
	// pause is the least time between two rounds, and after one that could not end.
	pause = 30 * time.Second
	// sure is how long nobody goes through the folders again while the server says that nothing has changed. Not everything may show in that.
	sure = time.Hour
	// afterSaves is how long after the last save here somebody looks for what is new. Until then that version does not open without a connection.
	// Whoever saves a large file every minute does not download each version, so after one of those it is afterLarge.
	afterSaves, afterLarge = 20 * time.Second, 2 * time.Minute
	heavy                  = 10 << 20
	// vast is how large a library is in which it is afterLarge for each file: all names of it can be asked for after a save, and that takes a request for
	// every 5,000.
	vast = 20_000
	// few is how many folders are listed one by one. With more of them the names of the whole library take fewer requests.
	few = 10
	// reserve is what stays free on the disk.
	reserve = 1 << 30
	// closedFor is how long the server has to refuse a folder before what is here of it goes. A site that somebody works on is closed to all for a while.
	closedFor = time.Hour
	// unsureFor is how long nothing is deleted while something in the folders cannot be listed. After that only what is here of that stays.
	unsureFor = 3 * time.Hour
	// yieldsFor is how long a request waits at the most for people who read at this moment. One that plays a film would hold it up for hours.
	yieldsFor = 10 * time.Second
)

// space says how much fits on a disk. The tests have disks of their own.
var space = system.Space

// Stocked is a folder that a person wants to have on this computer with all that is in it, so that it opens without a connection too. ID is its
// number on SharePoint, by which it is found again when somebody else gives it another name. It is "" as long as nobody knows it, and for a library.
// By is the name after --offline of the command that started the drive, if that has asked for it.
type Stocked struct {
	Path string `json:"path"`
	ID   string `json:"id,omitempty"`
	By   string `json:"by,omitempty"`
}

// Stage is how far one of them is.
type Stage string

const (
	// Counting is before anybody knows how much is in it, and Coming while something is still missing here.
	Counting Stage = "counting"
	Coming   Stage = "coming"
	// Here means that all of it is on this computer.
	Here Stage = "here"
	// Waits is for a server that does not answer or wants a sign-in, Full for a disk without the room, and Lost for a folder that is not there.
	Waits Stage = "waiting"
	Full  Stage = "full"
	Lost  Stage = "gone"
)

// Stock is what there is to tell of one of them.
type Stock struct {
	Path  string `json:"path"`
	Stage Stage  `json:"state"`
	// Why says what it waits for, or which file does not come.
	Why string `json:"why,omitempty"`
	// Files and Bytes are all that is in it, and the others are what of that is on this computer.
	Files     int   `json:"files"`
	Bytes     int64 `json:"bytes"`
	FilesHere int   `json:"files_here"`
	BytesHere int64 `json:"bytes_here"`
	// Checked is when that was so on the server.
	Checked time.Time `json:"checked,omitzero"`
}

// stock fetches those folders, and keeps what is in them in copies of its own: these have no limit, and nothing in them leaves for anything else.
type stock struct {
	d      *Drive
	copies *Copies
	// moved is told where one is now that somebody else has moved or renamed, and may be nil.
	moved func(id, now string)
	// numbered is told the number of one that had none.
	numbered func(p, id string)
	stop     context.CancelFunc
	over     chan struct{}
	// wake ends a pause.
	wake chan struct{}
	// quiet wakes it some time after the last save here, and is nil before the first one.
	quiet *time.Timer
	// due is when quiet ends.
	due time.Time

	// notes is held from reading a record on the disk until it is written. It comes before mu, and no lock of the drive is taken while it is held.
	notes sync.Mutex

	// mu guards what is below. No other lock is taken while it is held.
	mu      sync.Mutex
	folders []Stocked
	// items is how many files and folders the library has, as of the last round that went through the folders.
	items int
	state map[Stocked]*Stock
	// missing is since when the server has said of a folder that it is not there, or that it is closed.
	missing map[Stocked]time.Time
	// went is where a folder with some number is by now, as long as the settings do not have that yet.
	went map[string]string
	// swept is when all was deleted last that nobody wants.
	swept time.Time
	// late are the names of what came during a round. They belong to what is newer than the listings of that round.
	late map[string]bool
	// mark is how the library stood when somebody went through all of it last, at walked. whole is whether nothing was missing after that.
	mark   Mark
	walked time.Time
	whole  bool
	// futile is how many rounds in a row have brought nothing, although something is missing.
	futile int
}

// OpenStock takes up the copies of the folders that are kept on this computer. They have no limit.
func OpenStock(dir string) (*Copies, error) {
	c, err := OpenCopies(dir, 1<<62)
	if err == nil {
		c.firm = true
	}
	return c, err
}

// EmptyStock deletes what is in such a folder, and returns how many bytes that were. No drive may have it open.
func EmptyStock(dir string) (int64, error) {
	if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	c, err := OpenStock(dir)
	if err != nil {
		return 0, err
	}
	had := c.Clear()
	// Only what is empty goes with it: nothing in there is from anybody else, and if it is, it stays.
	parts, _ := filepath.Glob(filepath.Join(c.dir, "[0-9a-f][0-9a-f]"))
	for _, p := range append(parts, dir) {
		_ = os.Remove(p)
	}
	return had, nil
}

// Keeps has these folders on this computer as a whole from now on, and no others. They are in dir, which is only for this library. moved is told
// where one of them is after somebody else has moved it, and numbered its number when it is known. Without folders it is KeepsNoMore.
// There is one call at a time, and whoever makes it holds no lock that a listing could need.
func (d *Drive) Keeps(dir string, folders []Stocked, moved func(id, now string), numbered func(p, id string)) error {
	if len(folders) == 0 {
		_, err := d.KeepsNoMore(dir)
		return err
	}
	if s := d.blocks.stock.Load(); s != nil {
		s.set(folders)
		return nil
	}
	d.ended()
	copies, err := OpenStock(dir)
	if err != nil {
		return err
	}
	ctx, stop := context.WithCancel(Unattended(context.Background()))
	s := &stock{d: d, copies: copies, moved: moved, numbered: numbered, stop: stop, over: make(chan struct{}), wake: make(chan struct{}, 1), state: map[Stocked]*Stock{}, missing: map[Stocked]time.Time{}, went: map[string]string{}, late: map[string]bool{}, swept: time.Now()}
	s.set(folders)
	d.keepers.Lock()
	defer d.keepers.Unlock()
	if d.blocks.closed.Load() {
		// Somebody has turned the library off meanwhile.
		stop()
		return nil
	}
	d.blocks.stock.Store(s)
	go s.run(ctx)
	return nil
}

// KeepsNoMore ends that, and deletes what was kept. It returns how many bytes that were.
func (d *Drive) KeepsNoMore(dir string) (int64, error) {
	d.keepsNothing()
	d.ended()
	return EmptyStock(dir)
}

// ended waits for the last one that was told to end: two at once would not know what the other one has written.
func (d *Drive) ended() {
	d.keepers.Lock()
	last := d.halted
	d.keepers.Unlock()
	if last != nil {
		<-last.over
	}
}

// Stocks says how far these folders are, in the order of their paths.
func (d *Drive) Stocks() []Stock {
	s := d.blocks.stock.Load()
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	all := make([]Stock, 0, len(s.folders))
	for _, f := range s.folders {
		all = append(all, *s.state[f])
	}
	return all
}

// Keeping says whether there is anything that this drive keeps.
func (d *Drive) Keeping() bool { return d.blocks.stock.Load() != nil }

// keepsNothing ends the work, and leaves what is here as it is. It does not wait for the end: whoever closes a drive can hold what a listing waits for.
func (d *Drive) keepsNothing() {
	d.keepers.Lock()
	defer d.keepers.Unlock()
	if s := d.blocks.stock.Swap(nil); s != nil {
		s.stop()
		s.mu.Lock()
		if s.quiet != nil {
			s.quiet.Stop()
		}
		s.mu.Unlock()
		d.halted = s
	}
}

// set says which folders there are now.
func (s *stock) set(folders []Stocked) {
	s.mu.Lock()
	folders = slices.Clone(folders)
	slices.SortFunc(folders, func(a, b Stocked) int { return strings.Compare(a.Path, b.Path) })
	if slices.Equal(folders, s.folders) {
		s.mu.Unlock()
		return
	}
	// One that only has another name is the same one.
	before := s.state
	s.state = map[Stocked]*Stock{}
	// named are those with another name, each with the one before.
	named := map[string]string{}
	for _, f := range folders {
		is := Stock{Stage: Counting}
		i := slices.IndexFunc(s.folders, func(o Stocked) bool { return o.ID != "" && o.ID == f.ID })
		if i < 0 {
			// The name says it only as long as the number of one of the two is not known. Another folder can have taken it over.
			i = slices.IndexFunc(s.folders, func(o Stocked) bool { return o.Path == f.Path && (o.ID == "" || f.ID == "") })
		}
		if i >= 0 {
			// Each has its own: two folders can have traded their names.
			is = *before[s.folders[i]]
			if old := s.folders[i].Path; old != f.Path && !slices.ContainsFunc(s.folders, func(o Stocked) bool { return o.Path == f.Path }) {
				named[f.Path] = old
			}
		}
		is.Path = f.Path
		s.state[f] = &is
	}
	// What was in one that nobody wants any more goes at once, and not only when the server says how things are.
	var gone []string
	for _, old := range s.folders {
		// Somebody else can have moved it into another one that stays. What is here of it is part of that one now.
		now, moved := s.went[old.ID]
		if !slices.ContainsFunc(folders, func(f Stocked) bool {
			return below(f.Path, old.Path) || f.ID != "" && f.ID == old.ID || moved && below(f.Path, now)
		}) {
			gone = append(gone, old.Path)
		}
	}
	s.folders = folders
	maps.DeleteFunc(s.went, func(id, now string) bool {
		// The settings have it, in one way or the other.
		return !slices.ContainsFunc(folders, func(f Stocked) bool { return f.ID == id && f.Path != now })
	})
	// Whoever is asked for once more gets the same patience as at first.
	clear(s.missing)
	// What the last round knew is not about these.
	s.walked, s.whole, s.futile = time.Time{}, false, 0
	s.mu.Unlock()
	for to, from := range named {
		// It opens under this one without a connection too, also when that ends before the next round.
		s.moves(from, to)
	}
	for _, p := range gone {
		s.release(p)
	}
	s.soon()
}

// release deletes what is here of a folder that is kept no more, by the records of it. What these do not say is left for the next round, which knows all
// that is wanted.
func (s *stock) release(from string) {
	s.notes.Lock()
	defer s.notes.Unlock()
	for line := []string{from}; len(line) > 0; {
		p := line[len(line)-1]
		line = line[:len(line)-1]
		is, _ := s.holds(p)
		for _, e := range append(is.All, is.Before...) {
			at := path.Join(p, e.Name)
			if s.has(at) {
				// Another one that stays can be in this one.
				continue
			}
			if e.Folder {
				line = append(line, at)
				continue
			}
			for i := int64(0); i*blockSize < e.Size; i++ {
				s.copies.Drop(s.name(s.d.blocks.key(at, e, i)))
			}
		}
		if !s.leads(p) {
			s.copies.Drop(s.d.listing(p))
			s.copies.Drop(s.held(p))
		}
	}
}

// soon has the next round begin.
func (s *stock) soon() {
	if s == nil {
		return
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// saved is told that something has gone to the server from here. It comes here too, once nobody has saved anything for a while: who saves every minute
// would otherwise download each version.
func (s *stock) saved(p string, e Entry) {
	if !s.has(p) {
		return
	}
	// The version before is not offered any more, also not without a connection: who saved this one would believe that it is lost.
	s.turns(p, &e)
	after := afterSaves
	s.mu.Lock()
	defer s.mu.Unlock()
	if e.Size >= heavy || s.items >= vast {
		after = afterLarge
	}
	due := time.Now().Add(after)
	if s.quiet == nil {
		s.quiet, s.due = time.AfterFunc(after, s.soon), due
		return
	}
	if due.Before(s.due) {
		// A large one was saved a moment ago. A small one after it does not have that come down sooner.
		return
	}
	s.due = due
	s.quiet.Reset(after)
}

// turns writes into the record of a folder what something in it is now, because of what somebody does here. It is nil when that is not there any more.
func (s *stock) turns(p string, now *Entry) {
	if p == "" || !s.has(parent(p)) {
		return
	}
	s.notes.Lock()
	defer s.notes.Unlock()
	was, found := s.holds(parent(p))
	if !found {
		// The next round makes one.
		return
	}
	named := func(e Entry) bool { return e.Name == path.Base(p) }
	is := was
	is.All, is.Before = slices.DeleteFunc(slices.Clone(was.All), named), slices.DeleteFunc(slices.Clone(was.Before), named)
	if now != nil {
		is.All = append(is.All, *now)
	}
	s.holdsNow(parent(p), was, is, true)
}

// renamed is told that a folder has another path now. It is looked through under that one at once: the next round can be ten minutes away, and somebody
// may take the computer along before that.
func (s *stock) renamed(from, to string) {
	if s.leads(from) || s.leads(to) {
		s.soon()
	}
}

// moves takes the records of a folder along to the name that somebody here has given it, or to the place that it has now, and those of all folders in it.
// What is here of the files has no path in its name. Without the records none of them opens without a connection until the next round has been there.
func (s *stock) moves(from, to string) {
	if !s.has(to) {
		return
	}
	s.notes.Lock()
	defer s.notes.Unlock()
	for line := []string{""}; len(line) > 0; {
		in := line[len(line)-1]
		line = line[:len(line)-1]
		is, found := s.holds(from + in)
		if !found || is.Way {
			// It was not kept before, or not as a whole. The next round makes one.
			continue
		}
		was, there := s.holds(to + in)
		s.holdsNow(to+in, was, is, there)
		for _, e := range is.All {
			if e.Folder {
				line = append(line, in+"/"+e.Name)
			}
		}
	}
}

// has says whether something is in one of the folders, or is one.
func (s *stock) has(p string) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.ContainsFunc(s.folders, func(f Stocked) bool { return below(f.Path, p) })
}

// leads says whether the listing of a folder is needed to get to one of them without a connection: that of each folder in them or above them.
func (s *stock) leads(p string) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.ContainsFunc(s.folders, func(f Stocked) bool { return below(f.Path, p) || below(p, f.Path) })
}

// name is what a part of a file is called here. The number of a file is in its tag, and with that the path says nothing more. Without the path a
// folder with another name has not to be fetched again.
func (s *stock) name(k blockKey) string {
	if guid(k.etag) == "" {
		return s.d.blocks.name(k)
	}
	return fmt.Sprintf("%s\x00%s\x00%d\x00%d\x00%d", k.library, k.etag, k.size, k.mtime, k.index)
}

// put keeps a part of the file at p, and says whether the disk has it.
func (s *stock) put(p, name, etag string, data []byte) bool {
	s.comes(name)
	// Somebody can give the folder up while it is on its way.
	return s.copies.Firm(name, etag, data, func() bool { return s.goesOn() && s.has(p) })
}

// write keeps what the next round would write again.
func (s *stock) write(name, etag string, data []byte) {
	s.comes(name)
	s.copies.Replace(name, etag, data, s.goesOn)
}

// comes notes what comes during a round, before it is there, so that the round does not take it for something old.
func (s *stock) comes(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.late[ident(name)] = true
}

// goesOn says whether this is still what the drive keeps. What waits for a slow disk longer than that would stay there for ever.
func (s *stock) goesOn() bool { return !s.d.blocks.closed.Load() && s.d.blocks.stock.Load() == s }

// find returns a part of a file from this computer.
func (b *blocks) find(k blockKey) (data []byte, etag string, found bool) {
	if s := b.stock.Load(); s != nil {
		if data, etag, found = s.copies.Get(s.name(k)); found {
			return data, etag, true
		}
	}
	return b.copies.Get(b.name(k))
}

// shelve keeps a part of a file that somebody has read.
func (b *blocks) shelve(k blockKey, etag string, data []byte) {
	if s := b.stock.Load(); k.etag != "" && s.has(k.path) {
		s.put(k.path, s.name(k), etag, data)
		return
	}
	b.copies.Put(b.name(k), etag, data, func() bool { return !b.closed.Load() })
}

// run goes on until somebody stops it.
func (s *stock) run(ctx context.Context) {
	defer close(s.over)
	for ctx.Err() == nil {
		began := time.Now()
		next := s.round(ctx)
		t := time.NewTimer(next)
		select {
		case <-t.C:
		case <-ctx.Done():
		case <-s.wake:
			// Somebody who saves every few seconds does not have it go around all the time.
			for left := pause - time.Since(began); left > 0 && s.settled() && ctx.Err() == nil; left = pause - time.Since(began) {
				t.Reset(left)
				select {
				case <-t.C:
				case <-ctx.Done():
				case <-s.wake:
					// Somebody can have chosen another folder just now, and that one does not wait for this.
				}
			}
		}
		t.Stop()
	}
}

// settled says whether all folders have been counted.
func (s *stock) settled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.walked.IsZero()
}

// errUnsure means that something changed while somebody went through it.
var errUnsure = errors.New("it changed meanwhile")

// round finds out what there is, lets go of what is there no more, and fetches the rest. It returns when the next one is due.
func (s *stock) round(ctx context.Context) time.Duration {
	if _, err := os.Lstat(s.copies.dir); errors.Is(err, fs.ErrNotExist) {
		// Somebody has emptied the folder of the copies, as programs that tidy up do. What was there has to come again.
		s.copies.Clear()
		s.mu.Lock()
		s.whole = false
		for _, k := range s.state {
			// Nor is anybody told that it is here, who may have no connection now.
			*k = Stock{Path: k.Path, Stage: Counting}
		}
		s.mu.Unlock()
	}
	s.mu.Lock()
	folders, mark, walked, whole := slices.Clone(s.folders), s.mark, s.walked, s.whole
	s.mu.Unlock()
	// What a listing from before this says can be older than the change that the mark is about.
	look := &looker{s: s, since: time.Now(), listed: map[string]map[string]Entry{}, failed: map[string]error{}, closed: map[string]bool{}, tags: map[string]bool{}}
	if census, can := s.d.remote.(Census); can {
		now, err := census.Mark(ctx)
		switch {
		case noAnswer(err) || ctx.Err() != nil:
			s.recount(folders)
			s.all(func(k *Stock) { k.wait(err) })
			return pause
		case err == nil:
			if now.same(mark) && now.settled() && whole && time.Since(walked) < sure {
				s.all(func(k *Stock) { k.Checked = time.Now() })
				return rounds
			}
			look.mark = &now
			s.mu.Lock()
			s.items = now.Items
			s.mu.Unlock()
		}
	}
	s.mu.Lock()
	clear(s.late)
	s.mu.Unlock()
	wanted, certain := map[string]bool{}, true
	// unknown are the folders of which nothing new could be found out in this round.
	var unknown []string
	for _, f := range folders {
		at, err := s.place(ctx, f, look)
		if err == nil {
			err = s.count(ctx, f, at, look, wanted)
		}
		switch {
		case ctx.Err() != nil:
			return pause
		case noAnswer(err):
			s.recount(folders)
			s.all(func(k *Stock) { k.wait(err) })
			return pause
		case s.lost(f, err, look.mark != nil):
			s.one(f, func(k *Stock) { *k = Stock{Path: k.Path, Stage: Lost, Checked: time.Now()} })
			if errors.Is(err, ErrDenied) {
				s.one(f, func(k *Stock) { k.Why = err.Error() })
			}
		case err != nil:
			certain = false
			unknown = append(unknown, f.Path)
			s.one(f, func(k *Stock) { k.wait(err) })
		}
	}
	// A folder in one of them that could not be listed is as good as unknown.
	unknown = slices.AppendSeq(unknown, maps.Keys(look.failed))
	certain = certain && len(look.failed) == 0
	s.ways(folders, look.listed, wanted)
	wanted[ident(s.roundName())] = true
	if certain {
		s.wentRound(look.since)
	}
	s.mu.Lock()
	late := time.Since(s.swept) >= unsureFor
	s.mu.Unlock()
	if certain || late {
		// One folder that is never listed would otherwise keep all older versions of all others here, until the disk is full.
		for _, p := range unknown {
			s.stays(p, wanted)
		}
		s.sweep(wanted)
	}
	all := true
	for _, f := range folders {
		err := s.fetch(ctx, f, look)
		if noAnswer(err) || ctx.Err() != nil {
			s.all(func(k *Stock) { k.wait(err) })
			return pause
		}
		all = all && err == nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !slices.Equal(folders, s.folders) {
		// Somebody has chosen others meanwhile, and has woken this up.
		return 0
	}
	s.walked, s.whole = look.since, all && certain
	if s.mark = (Mark{}); look.mark != nil && look.mark.settled() {
		// The server counts in seconds. Another change in the same one would look as if there was none.
		s.mark = *look.mark
	}
	switch {
	case s.whole:
		s.futile = 0
		return rounds
	case look.brought:
		s.futile = 0
	default:
		defer func() { s.futile++ }()
	}
	// A file that never comes is asked for less and less often.
	return min(pause<<min(s.futile, 10), rounds)
}

// noAnswer says whether the server cannot be asked at all now.
func noAnswer(err error) bool { return errors.Is(err, ErrOffline) || errors.Is(err, ErrSignedOut) }

// recount says how much is here of the folders that nobody has counted since the start, by the records on the disk. Without a connection a person wants to
// know most whether all of it is here. What the records do not say stays open.
func (s *stock) recount(folders []Stocked) {
	_, when, _ := s.copies.Get(s.roundName())
	at, err := time.Parse(time.RFC3339Nano, when)
	if err != nil {
		// Nobody has gone through all of them yet.
		return
	}
	for _, f := range folders {
		s.mu.Lock()
		k := s.state[f]
		counted := k == nil || !k.Checked.IsZero()
		s.mu.Unlock()
		if counted {
			continue
		}
		now, whole := Stock{Path: f.Path, Checked: at}, true
		for line := []string{f.Path}; len(line) > 0 && whole; {
			p := line[len(line)-1]
			line = line[:len(line)-1]
			var is ledger
			if is, whole = s.holds(p); !whole || is.Way {
				// Somebody can have chosen the folder above one that was kept before, and nobody has looked into that since.
				whole = false
				break
			}
			// Of one that is closed there is nothing to count.
			for _, e := range is.All {
				if e.Folder {
					line = append(line, path.Join(p, e.Name))
					continue
				}
				missing := s.lacks(path.Join(p, e.Name), e, nil)
				now.Files, now.Bytes, now.BytesHere = now.Files+1, now.Bytes+e.Size, now.BytesHere+e.Size-missing
				if missing == 0 {
					now.FilesHere++
				}
			}
		}
		if whole {
			now.stage()
			s.one(f, func(k *Stock) { *k = now })
		}
	}
}

// wait notes why something does not go on. What is here as a whole stays so.
func (k *Stock) wait(err error) {
	if err == nil || k.Stage == Here || k.Stage == Lost {
		return
	}
	k.Stage, k.Why = Waits, err.Error()
}

// all changes what is told of all folders, and one of one of them.
func (s *stock) all(change func(*Stock)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, k := range s.state {
		change(k)
	}
}

func (s *stock) one(f Stocked, change func(*Stock)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if k := s.state[f]; k != nil {
		change(k)
	}
}

// lost says whether a folder is not there any more, or closed to this account, by what the server said of it now and before. Once can be a mistake of the
// server, and all that is here of it goes then. open is whether the library itself answers: a company can have it closed to everybody who is not in the
// office, and that says nothing about the folder.
func (s *stock) lost(f Stocked, err error, open bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	gone, closed := errors.Is(err, ErrNotFound), open && errors.Is(err, ErrDenied)
	if !gone && !closed {
		delete(s.missing, f)
		return false
	}
	since, before := s.missing[f]
	if !before {
		s.missing[f] = time.Now()
		return false
	}
	return gone || time.Since(since) >= closedFor
}

// patient says whether a folder in one of them that is closed to this account now gets time, as the one that it is in does. That is so as long as something
// of it is here: a site that somebody works on is closed for a while, and all of it would have to come again after that.
func (s *stock) patient(p string, open bool) bool {
	is, found := s.holds(p)
	if !found || is.Closed {
		return false
	}
	return !s.lost(Stocked{Path: p}, ErrDenied, open)
}

// opened notes that the server has listed such a folder.
func (s *stock) opened(p string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.missing, Stocked{Path: p})
}

// sweep deletes what is in none of the folders any more: older versions, and what somebody has deleted.
func (s *stock) sweep(wanted map[string]bool) {
	s.copies.Only(func(id string) bool {
		if wanted[id] {
			return true
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.late[id]
	})
	s.mu.Lock()
	defer s.mu.Unlock()
	s.swept = time.Now()
}

// place returns where a folder is now.
func (s *stock) place(ctx context.Context, f Stocked, look *looker) (string, error) {
	if f.Path == "" {
		return "", nil
	}
	// The listings above it lead to it without a connection, and the one that it is in has its number.
	var is Entry
	found := true
	for at := ""; found && at != f.Path; {
		rest := strings.TrimPrefix(strings.TrimPrefix(f.Path, at), "/")
		next, _, _ := strings.Cut(rest, "/")
		f, err := s.d.glance(ctx, at, look.since)
		if noAnswer(err) || ctx.Err() != nil {
			return "", cmp.Or(err, ctx.Err())
		}
		if err != nil {
			// Who may see only this folder gets no listing of those above it.
			break
		}
		if look.listed[at] == nil {
			look.listed[at] = map[string]Entry{}
		}
		if is, found = f.byName[next]; found {
			// Without a connection this is the way there.
			look.listed[at][next] = is
		}
		at = path.Join(at, next)
	}
	id := guid(is.ETag)
	switch {
	case found && f.ID == "":
		if id != "" && s.numbered != nil {
			go s.numbered(f.Path, id)
		}
		return f.Path, nil
	case found && (id == "" || id == f.ID):
		return f.Path, nil
	case f.ID == "":
		return "", ErrNotFound
	}
	// Another folder can have this name by now, and that is not the one that the person meant.
	now, err := s.d.Numbered(ctx, f.ID, true)
	if err != nil {
		return "", err
	}
	if now != f.Path && s.moved != nil {
		s.mu.Lock()
		s.went[f.ID] = now
		s.mu.Unlock()
		// Whoever hears this may be about to end this here.
		go s.moved(f.ID, now)
		return "", errUnsure
	}
	return f.Path, nil
}

// looker lists the folders in one round.
type looker struct {
	s *stock
	// since is when the round began, and brought whether anything came in it.
	since   time.Time
	brought bool
	// mark is how the library stands, or nil when the server does not say that.
	mark *Mark
	// index has the names of all of it, once that is worth it, and tags the tags of the files.
	index *Index
	tried bool
	// asked is how many folders were listed one by one.
	asked int
	// listed are the paths above the folders, with what leads to these from there.
	listed map[string]map[string]Entry
	// failed are the folders that the server did not list in this round, and why.
	failed map[string]error
	// closed are those in them that this account may not see.
	closed map[string]bool
	// tags are those of all files that the folders have by now.
	tags map[string]bool
}

// list returns what is in a folder.
func (l *looker) list(ctx context.Context, p string) ([]Entry, error) {
	if l.index == nil && !l.tried && l.mark != nil && l.asked >= few {
		l.tried = true
		l.index = l.s.d.index.through(ctx, *l.mark)
	}
	for l.index != nil {
		entries, whole, more := l.s.d.index.within(l.index, p)
		if whole {
			return entries, nil
		}
		if !more {
			break
		}
		// The tags of the files come in large parts, and one request for each folder would be many more.
		t := time.NewTimer(time.Second)
		select {
		case <-t.C:
		case <-ctx.Done():
			t.Stop()
			return nil, ctx.Err()
		}
	}
	l.asked++
	if err := l.failed[p]; err != nil {
		// The second time in the same round brings no more.
		return nil, err
	}
	f, err := l.s.d.glance(ctx, p, l.since)
	if err != nil {
		return nil, err
	}
	return f.entries, nil
}

// partly is the error of somebody who has listed all folders but some.
type partly struct{ error }

func (p partly) Unwrap() error { return p.error }

// through calls do for each folder from a place on. One that the server does not list holds up none of the others, and the error says which that was.
func (l *looker) through(ctx context.Context, from string, do func(p string, all []Entry) error) (missed error) {
	for line := []string{from}; len(line) > 0; {
		p := line[len(line)-1]
		line = line[:len(line)-1]
		all, err := l.list(ctx, p)
		switch {
		case p != from && errors.Is(err, ErrDenied) && !l.s.patient(p, l.mark != nil):
			// Nobody who is signed in here may see that one, and that stays so.
			l.closed[p] = true
			continue
		case p != from && err != nil && !noAnswer(err) && ctx.Err() == nil:
			l.failed[p] = err
			if errors.Is(err, ErrNotFound) {
				// It went away while somebody looked.
				err = errUnsure
			}
			if missed == nil {
				missed = partly{fmt.Errorf("%s: %w", path.Base(p), err)}
			}
			continue
		case err != nil:
			return err
		}
		if p != from {
			l.s.opened(p)
		}
		if err := do(p, all); err != nil {
			return err
		}
		for _, e := range all {
			if e.Folder {
				line = append(line, path.Join(p, e.Name))
			}
		}
	}
	return missed
}

// count goes through a folder, and notes what belongs to it and how much of that is here.
func (s *stock) count(ctx context.Context, f Stocked, at string, look *looker, wanted map[string]bool) error {
	now := Stock{Path: f.Path, Checked: time.Now()}
	err := look.through(ctx, at, func(p string, all []Entry) error {
		s.note(p, all, wanted)
		wanted[ident(s.d.listing(p))], wanted[ident(s.held(p))] = true, true
		for _, e := range all {
			if e.Folder {
				continue
			}
			look.tags[e.ETag] = true
			now.Files++
			now.Bytes += e.Size
			if missing := s.lacks(path.Join(p, e.Name), e, wanted); missing == 0 {
				now.FilesHere++
				now.BytesHere += e.Size
			} else {
				now.BytesHere += e.Size - missing
			}
		}
		return nil
	})
	if some := (partly{}); err != nil && !errors.As(err, &some) {
		// Nothing is known of the folder itself.
		return err
	}
	for p := range look.closed {
		// Without this, nobody could tell after a start without a connection whether all of it is here.
		s.shut(p)
		wanted[ident(s.held(p))] = true
	}
	if now.stage(); err != nil {
		now.Stage, now.Why = Coming, err.Error()
	}
	s.one(f, func(k *Stock) { *k = now })
	return nil
}

// stage says how far it is by what is here.
func (k *Stock) stage() {
	if k.Stage = Coming; k.FilesHere == k.Files {
		k.Stage, k.Why = Here, ""
	}
}

// lacks returns how many bytes of a file are not here, and notes the names of its parts.
func (s *stock) lacks(p string, e Entry, wanted map[string]bool) (missing int64) {
	for i := int64(0); i*blockSize < e.Size; i++ {
		k := s.d.blocks.key(p, e, i)
		name := s.name(k)
		if wanted != nil {
			wanted[ident(name)] = true
		}
		if !s.copies.Whole(name, k.room()) {
			missing += k.room()
		}
	}
	return missing
}

// ledger is what the disk has of a folder that is kept, beside its listing. That one goes as soon as anything in the folder has changed, and is from when
// somebody looked into the folder last. Nobody but the stock writes this, and it is as new as the last round.
type ledger struct {
	// All is what was in the folder. Before are the versions from before of those files of which the newest one is not here as a whole, if these are.
	All    []Entry
	Before []Entry `json:",omitempty"`
	// Closed is for a folder that this account may not see. Nothing of it is here, and nothing is missing.
	Closed bool `json:",omitempty"`
	// Way is for a folder above one that is kept. All has what leads there and nothing else, so nobody can count by it what is in the folder.
	Way bool `json:",omitempty"`
}

// held is the name of the record of a folder.
func (s *stock) held(p string) string { return s.d.blocks.id + "\x00" + p + "\x00/here" }

// roundName is the name of the time of the last round in which all folders were listed. What the records say was so at that time.
func (s *stock) roundName() string { return s.d.blocks.id + "\x00/round" }

// holds returns the record of a folder.
func (s *stock) holds(p string) (is ledger, found bool) {
	if s == nil {
		return is, false
	}
	data, _, found := s.copies.Get(s.held(p))
	return is, found && json.Unmarshal(data, &is) == nil
}

// holdsNow puts a record on the disk, if it is something else than what is there.
func (s *stock) holdsNow(p string, was, is ledger, found bool) {
	// A server has its own order, and another one each time is nothing new.
	byName := func(a, b Entry) int { return strings.Compare(a.Name, b.Name) }
	slices.SortFunc(is.All, byName)
	slices.SortFunc(is.Before, byName)
	if found && was.Closed == is.Closed && was.Way == is.Way && slices.EqualFunc(was.All, is.All, same) && slices.EqualFunc(was.Before, is.Before, same) {
		return
	}
	if !s.leads(p) {
		// Somebody has given the folder up in the middle of a round, and what was here of it is deleted.
		return
	}
	if data, err := json.Marshal(is); err == nil {
		s.write(s.held(p), "", data)
	}
}

// shut writes into the record of a folder that this account may not see it.
func (s *stock) shut(p string) {
	s.notes.Lock()
	defer s.notes.Unlock()
	was, found := s.holds(p)
	s.holdsNow(p, was, ledger{Closed: true}, found)
}

// known returns what was in a folder at the last round, and when that was.
func (s *stock) known(p string) (is ledger, at time.Time, found bool) {
	if is, found = s.holds(p); !found || is.Closed {
		// Of one that this account may not see, nobody is told that it is empty.
		return ledger{}, at, false
	}
	_, when, _ := s.copies.Get(s.roundName())
	// Without a time it is from long ago, and better than nothing.
	at, _ = time.Parse(time.RFC3339Nano, when)
	return is, at, true
}

// wentRound notes that all folders were listed after some time.
func (s *stock) wentRound(since time.Time) {
	s.write(s.roundName(), since.Round(0).Format(time.RFC3339Nano), nil)
}

// note writes the record of a folder. Of a file with a new version that is not here yet, the one before has to do for the time without a connection, and
// stays. wanted gets the names of its parts. Without wanted, what was replaced goes at once.
func (s *stock) note(p string, all []Entry, wanted map[string]bool) {
	s.notes.Lock()
	defer s.notes.Unlock()
	old, found := s.holds(p)
	s.settles(p, old, found, all, wanted, nil)
}

// came writes the record of a folder after some of its files have come. What is in the folder it knows by itself: that took a while, and what somebody has
// saved, renamed or deleted here meanwhile is in the record, and not in the listing from before. tags are those of all files that are kept.
func (s *stock) came(p string, tags map[string]bool) {
	s.notes.Lock()
	defer s.notes.Unlock()
	if old, found := s.holds(p); found && !old.Way {
		s.settles(p, old, true, old.All, nil, tags)
	}
}

// settles makes the record of a folder from the one before and what is in the folder now. What is replaced stays as long as one of tags has it. notes is held.
func (s *stock) settles(p string, old ledger, found bool, all []Entry, wanted, tags map[string]bool) {
	last, before := map[string]Entry{}, map[string]Entry{}
	for _, e := range old.All {
		last[e.Name] = e
	}
	for _, e := range old.Before {
		before[e.Name] = e
	}
	now := ledger{All: make([]Entry, 0, len(all))}
	for _, e := range all {
		if e.Name == itself {
			continue
		}
		at := path.Join(p, e.Name)
		was, there := last[e.Name]
		if e.Folder && e.ETag == "" && was.Folder {
			// The names of a library come without the numbers of folders.
			e.ETag = was.ETag
		}
		now.All = append(now.All, e)
		if e.Folder {
			continue
		}
		if there && !was.Folder && same(was, e) {
			was, there = before[e.Name]
		} else if one, is := before[e.Name]; is && (!there || was.Folder || s.lacks(at, was, nil) > 0) {
			// Of several versions that came one after the other, the last one that is here as a whole counts.
			was, there = one, true
		}
		switch {
		case !there || was.Folder:
		case s.lacks(at, e, nil) == 0:
			other := func(o Entry) bool { return o.Name != e.Name && o.ETag != "" && o.ETag == was.ETag }
			if was.ETag != e.ETag && tags[was.ETag] || slices.ContainsFunc(all, other) || slices.ContainsFunc(old.Before, other) {
				// Somebody has given that one another name, or the folder that it was in, and has put a new one in its place. Both are wanted, and its parts
				// are the same under any name. It can also be all that is here of a file with that other name.
				continue
			}
			for i := int64(0); wanted == nil && i*blockSize < was.Size; i++ {
				s.copies.Drop(s.name(s.d.blocks.key(at, was, i)))
			}
		case s.lacks(at, was, nil) == 0:
			s.lacks(at, was, wanted)
			now.Before = append(now.Before, was)
		}
	}
	s.holdsNow(p, old, now, found)
}

// ways keeps what leads to the folders from those above them. What is known of one from before stays when nobody could look this time.
func (s *stock) ways(folders []Stocked, listed map[string]map[string]Entry, wanted map[string]bool) {
	s.notes.Lock()
	defer s.notes.Unlock()
	above := map[string]map[string]bool{}
	for _, f := range folders {
		for at := f.Path; at != ""; at = parent(at) {
			if above[parent(at)] == nil {
				above[parent(at)] = map[string]bool{}
			}
			above[parent(at)][path.Base(at)] = true
		}
	}
	// Where the library itself is kept, nothing is above it.
	for p, names := range above {
		wanted[ident(s.d.listing(p))], wanted[ident(s.held(p))] = true, true
		old, found := s.holds(p)
		now := ledger{Way: true}
		for name := range names {
			if e, there := listed[p][name]; there {
				now.All = append(now.All, e)
			} else if i := slices.IndexFunc(old.All, func(o Entry) bool { return o.Name == name }); i >= 0 {
				now.All = append(now.All, old.All[i])
			}
		}
		s.holdsNow(p, old, now, found)
	}
}

// stays adds to what is wanted all that is here from a folder on, by what was known of it last.
func (s *stock) stays(from string, wanted map[string]bool) {
	for line := []string{from}; len(line) > 0; {
		p := line[len(line)-1]
		line = line[:len(line)-1]
		is, _ := s.holds(p)
		wanted[ident(s.d.listing(p))], wanted[ident(s.held(p))] = true, true
		for _, e := range append(is.All, is.Before...) {
			if e.Folder {
				line = append(line, path.Join(p, e.Name))
				continue
			}
			s.lacks(path.Join(p, e.Name), e, wanted)
		}
	}
}

// instead returns what a folder has for somebody who cannot ask the server: where the newest version of a file is not here as a whole, the one that is. It
// is nil when nothing is another one by that.
func (b *blocks) instead(p string, all []Entry, is ledger) []Entry {
	have := make(map[string]Entry, len(is.Before))
	for _, e := range is.All {
		if !e.Folder {
			have[e.Name] = e
		}
	}
	older := make(map[string]Entry, len(is.Before))
	for _, e := range is.Before {
		older[e.Name] = e
	}
	var now []Entry
	for i, e := range all {
		at := path.Join(p, e.Name)
		if _, there := have[e.Name]; e.Folder || !there || b.holds(at, e) == Whole {
			continue
		}
		for _, was := range []Entry{have[e.Name], older[e.Name]} {
			if was.Name == "" || same(e, was) || b.holds(at, was) != Whole {
				continue
			}
			if now == nil {
				now = slices.Clone(all)
			}
			now[i] = was
			break
		}
	}
	return now
}

// fetch brings what is missing in a folder. It returns an error when something is still missing after that.
func (s *stock) fetch(ctx context.Context, f Stocked, look *looker) error {
	s.mu.Lock()
	k := s.state[f]
	if k == nil || k.Stage == Here || k.Stage == Lost || k.Stage == Waits || k.Stage == Counting {
		defer s.mu.Unlock()
		if k == nil || k.Stage == Here || k.Stage == Lost {
			return nil
		}
		return errUnsure
	}
	need := k.Bytes - k.BytesHere
	s.mu.Unlock()
	// full tells how much is missing at this moment.
	full := func(free int64) {
		s.one(f, func(k *Stock) {
			k.Stage, k.Why = Full, fmt.Sprintf("it needs %s more, and %s are free beside the 1 GB that stays free", size(k.Bytes-k.BytesHere), size(max(0, free-reserve)))
		})
	}
	if free, err := space(s.copies.dir); err == nil && free-need < reserve {
		full(free)
		return errUnsure
	}
	var failed error
	err := look.through(ctx, f.Path, func(p string, all []Entry) error {
		came := false
		for _, e := range all {
			if e.Folder || e.Size == 0 {
				continue
			}
			at := path.Join(p, e.Name)
			if s.lacks(at, e, nil) == 0 {
				continue
			}
			// A large file takes hours, and people want to see that it goes on.
			err := s.bring(ctx, at, e, func(bytes int64) { s.one(f, func(k *Stock) { k.BytesHere += bytes }) })
			switch {
			case err == nil:
				look.brought, came = true, true
				s.one(f, func(k *Stock) { k.FilesHere++ })
			case noAnswer(err) || ctx.Err() != nil || errors.Is(err, errDisk) || errors.Is(err, errRoom):
				if came {
					s.came(p, look.tags)
				}
				return err
			default:
				// This one stays away, and the others come all the same.
				failed = fmt.Errorf("%s: %w", e.Name, err)
			}
		}
		if came {
			// From now on the new ones open without a connection, and not the ones before.
			s.came(p, look.tags)
		}
		return nil
	})
	why := cmp.Or(err, failed)
	if errors.Is(why, errRoom) {
		// The disk is asked before the lock.
		free, _ := space(s.copies.dir)
		full(free)
		return why
	}
	s.one(f, func(k *Stock) {
		switch {
		case why == nil:
			// Somebody can have added a file since they were counted.
			k.Stage, k.Why, k.Files, k.Bytes = Here, "", max(k.Files, k.FilesHere), max(k.Bytes, k.BytesHere)
		case errors.Is(why, errDisk):
			k.Stage, k.Why = Full, why.Error()
		default:
			k.Stage, k.Why = Coming, why.Error()
		}
	})
	return why
}

var (
	// errDisk means that the disk does not take a part, and errRoom that something else has used up the room meanwhile.
	errDisk = errors.New("it could not be written to the disk")
	errRoom = errors.New("there is no room on the disk")
	// errNameless is for a file that the server gives no name for its version. Nobody could tell it from the next one.
	errNameless = errors.New("SharePoint does not say which version it is")
)

// bring fetches what is missing of a file, a few parts with each request. got is told how much came with each.
func (s *stock) bring(ctx context.Context, p string, e Entry, got func(bytes int64)) error {
	b := s.d.blocks
	if s.name(b.key(p, e, 0)) == "" {
		return errNameless
	}
	// All parts have to be of one version. Somebody can save the file at any moment, also with the same size as before.
	var seen Seen
	for i := int64(0); i*blockSize < e.Size; {
		if !s.has(p) {
			// Somebody has given the folder up meanwhile, and nothing more of it is to come.
			return errUnsure
		}
		first := b.key(p, e, i)
		if s.copies.Whole(s.name(first), first.room()) {
			if _, etag, found := s.copies.Get(s.name(first)); i == 0 && found {
				// What came in an earlier round says which version that was.
				seen.same(etag)
			}
			i++
			continue
		}
		// Somebody has read it before, and it only has to come over here.
		if data, etag, found := b.copies.Get(b.name(first)); found && int64(len(data)) == first.room() && seen.same(etag) {
			if !s.put(p, s.name(first), etag, data) {
				return s.refused(p)
			}
			b.copies.Drop(b.name(first))
			got(first.room())
			i++
			continue
		}
		var some []blockKey
		var want int64
		for j := i; j < i+together && j*blockSize < e.Size; j++ {
			k := b.key(p, e, j)
			if j > i && (s.copies.Whole(s.name(k), k.room()) || b.copies.Has(b.name(k))) {
				break
			}
			some, want = append(some, k), want+k.room()
		}
		if err := s.turn(ctx); err != nil {
			return err
		}
		if free, err := space(s.copies.dir); err == nil && free-want < reserve {
			// Other programs write to the disk too, and other libraries. One request at a time is on its way for all of those.
			b.done()
			return errRoom
		}
		data, v, err := b.remote.Read(ctx, p, i*blockSize, want)
		b.done()
		if err == nil && (v.Size >= 0 && v.Size != e.Size || int64(len(data)) != want || !seen.same(v.ETag)) {
			err = ErrChanged
		}
		if err != nil {
			if errors.Is(err, ErrChanged) || errors.Is(err, ErrNotFound) {
				// The listing is from before that.
				s.d.forget(p)
			}
			return err
		}
		for _, k := range some {
			if !s.put(p, s.name(k), v.ETag, data[:k.room()]) {
				return s.refused(p)
			}
			got(k.room())
			data = data[k.room():]
		}
		i += int64(len(some))
	}
	return nil
}

// refused is why a part of a file is not on the disk: nobody wants it any more, or the disk does not take it.
func (s *stock) refused(p string) error {
	if !s.has(p) {
		return errUnsure
	}
	return errDisk
}

// turn waits until nobody else has anything to ask, for a while, and until no other library fetches something for this.
func (s *stock) turn(ctx context.Context) error {
	m := s.d.blocks.Memory
	select {
	case m.turn <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	ample, can := s.d.remote.(interface{ Ample() bool })
	for began := time.Now(); m.reads.Load() > 0 && time.Since(began) < yieldsFor || can && !ample.Ample(); {
		t := time.NewTimer(200 * time.Millisecond)
		select {
		case <-t.C:
		case <-ctx.Done():
			t.Stop()
			<-m.turn
			return ctx.Err()
		}
	}
	return nil
}

// roomy waits until at least half of the requests are left for people.
func (d *Drive) roomy(ctx context.Context) error {
	ample, can := d.remote.(interface{ Ample() bool })
	for can && !ample.Ample() {
		t := time.NewTimer(200 * time.Millisecond)
		select {
		case <-t.C:
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		}
	}
	return nil
}

// done lets the next one have its turn.
func (b *Memory) done() { <-b.turn }

// glance returns a listing that the server was asked for at some time or later, for nobody in particular. Nobody is asked to sign in for it, and
// others go first.
func (d *Drive) glance(ctx context.Context, p string, since time.Time) (*folder, error) {
	for room := false; ; {
		d.mu.Lock()
		if have := d.folders[p]; have != nil && !have.asked.Before(since) {
			d.mu.Unlock()
			return have, nil
		}
		next := d.coming[p]
		if next == nil && !room {
			// Folders are many requests too, and nobody waits for these.
			d.mu.Unlock()
			if err := d.roomy(ctx); err != nil {
				return nil, err
			}
			room = true
			continue
		}
		// Also the one on the disk. After a restart the next one is held against that, and says what somebody else has saved and nobody here has seen.
		d.remembered(p)
		if next = d.coming[p]; d.blocks.closed.Load() {
			// Close forgets what it knows after this lock, and nothing may come after that.
			d.mu.Unlock()
			return nil, cmp.Or(ctx.Err(), context.Canceled)
		}
		if next == nil {
			next = d.expect(p)
			next.direct = true
			go d.fetch(p, next)
		}
		d.mu.Unlock()
		room = false
		select {
		case <-next.done:
			// One that was on its way already may be from before.
			if next.err != nil || !next.asked.Before(since) {
				return next, next.err
			}
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		d.mu.Lock()
		missed, why := next.missed, next.why
		d.mu.Unlock()
		if missed.After(since) {
			// The server gave no answer, and what was known before had to do.
			return nil, cmp.Or(why, ErrOffline)
		}
	}
}

// through returns an index of the library as it stands with this mark, for somebody who goes through many folders while nobody waits. It is nil
// when there is none to be had.
func (x *indexer) through(ctx context.Context, mark Mark) *Index {
	if x == nil || mark.Items > mostItems {
		return nil
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	x.load()
	for range 3 {
		if x.have != nil && x.have.mark.same(mark) {
			if x.have.untagged > 0 && !x.tagging && !time.Now().Before(x.tags) {
				x.tagging = true
				go x.tag(x.have)
			}
			return x.have
		}
		c := cmp.Or(x.under, x.behind)
		if c == nil {
			if time.Now().Before(x.calm) {
				return nil
			}
			c = newCheck()
			x.behind = c
			go x.run(c, x.begun, &mark)
		}
		x.mu.Unlock()
		select {
		case <-c.over:
		case <-ctx.Done():
		}
		x.mu.Lock()
		if ctx.Err() != nil {
			return nil
		}
	}
	return nil
}

// within returns what is in a folder by an index, and whether it has the tag of each file. more is whether others are on their way.
func (x *indexer) within(index *Index, p string) (entries []Entry, whole, more bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	// It stays in memory for as long as somebody goes through it.
	x.used = time.Now()
	if x.have == nil || !x.have.mark.same(index.mark) || x.doubted(p) {
		return nil, false, false
	}
	entries, whole, found := x.have.list(p, x.known())
	// A file without a tag cannot be told from its next version.
	whole = whole && found && !slices.ContainsFunc(entries, func(e Entry) bool { return !e.Folder && e.ETag == "" })
	return entries, whole, found && !whole && x.tagging
}

// size is a number of bytes as a person reads it.
func size(n int64) string {
	for _, u := range []struct {
		of   int64
		name string
	}{{1 << 30, "GB"}, {1 << 20, "MB"}, {1 << 10, "KB"}} {
		if n >= u.of {
			return fmt.Sprintf("%.1f %s", float64(n)/float64(u.of), u.name)
		}
	}
	return fmt.Sprintf("%d bytes", n)
}

// kept says which names there are, for the tests.
func (s *stock) kept() []string {
	s.copies.mu.Lock()
	defer s.copies.mu.Unlock()
	return slices.Sorted(maps.Keys(s.copies.byID))
}

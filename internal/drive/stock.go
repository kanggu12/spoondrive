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
	// few is how many folders are listed one by one. With more of them the names of the whole library take fewer requests.
	few = 10
	// reserve is what stays free on the disk.
	reserve = 1 << 30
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

	// mu guards what is below. No other lock is taken while it is held.
	mu      sync.Mutex
	folders []Stocked
	state   map[string]*Stock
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
	s := &stock{d: d, copies: copies, moved: moved, numbered: numbered, stop: stop, over: make(chan struct{}), wake: make(chan struct{}, 1), state: map[string]*Stock{}, late: map[string]bool{}}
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
		all = append(all, *s.state[f.Path])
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
	s.state = map[string]*Stock{}
	for _, f := range folders {
		old := before[f.Path]
		if i := slices.IndexFunc(s.folders, func(o Stocked) bool { return o.ID != "" && o.ID == f.ID }); old == nil && i >= 0 {
			old = before[s.folders[i].Path]
		}
		if old == nil {
			old = &Stock{Stage: Counting}
		}
		old.Path = f.Path
		s.state[f.Path] = old
	}
	s.folders = folders
	// What the last round knew is not about these.
	s.walked, s.whole, s.futile = time.Time{}, false, 0
	s.mu.Unlock()
	s.soon()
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

// put keeps something, and says whether the disk has it.
func (s *stock) put(name, etag string, data []byte) bool {
	s.mu.Lock()
	// Before it is there, so that no round takes it for something old.
	s.late[ident(name)] = true
	s.mu.Unlock()
	return s.copies.Replace(name, etag, data, func() bool { return !s.d.blocks.closed.Load() })
}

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
		s.put(s.name(k), etag, data)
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
			if left := pause - time.Since(began); left > 0 && s.settled() {
				t.Reset(left)
				select {
				case <-t.C:
				case <-ctx.Done():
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
	s.mu.Lock()
	folders, mark, walked, whole := slices.Clone(s.folders), s.mark, s.walked, s.whole
	s.mu.Unlock()
	// What a listing from before this says can be older than the change that the mark is about.
	look := &looker{s: s, since: time.Now(), listed: map[string]bool{}}
	if census, can := s.d.remote.(Census); can {
		now, err := census.Mark(ctx)
		switch {
		case noAnswer(err) || ctx.Err() != nil:
			s.all(func(k *Stock) { k.wait(err) })
			return pause
		case err == nil:
			if now.same(mark) && now.settled() && whole && time.Since(walked) < sure {
				s.all(func(k *Stock) { k.Checked = time.Now() })
				return rounds
			}
			look.mark = &now
		}
	}
	s.mu.Lock()
	clear(s.late)
	s.mu.Unlock()
	wanted, certain := map[string]bool{}, true
	for _, f := range folders {
		at, err := s.place(ctx, f, look)
		if err == nil {
			err = s.count(ctx, f.Path, at, look, wanted)
		}
		switch {
		case ctx.Err() != nil:
			return pause
		case noAnswer(err):
			s.all(func(k *Stock) { k.wait(err) })
			return pause
		case errors.Is(err, ErrNotFound):
			s.one(f.Path, func(k *Stock) { *k = Stock{Path: k.Path, Stage: Lost, Checked: time.Now()} })
		case err != nil:
			certain = false
			s.one(f.Path, func(k *Stock) { k.wait(err) })
		}
	}
	for p := range look.listed {
		wanted[ident(s.d.listing(p))] = true
	}
	if certain {
		s.sweep(wanted)
	}
	all := true
	for _, f := range folders {
		err := s.fetch(ctx, f.Path, look)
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
		s.futile++
	}
	// A file that never comes is asked for less and less often.
	return min(pause<<min(s.futile, 10), rounds)
}

// noAnswer says whether the server cannot be asked at all now.
func noAnswer(err error) bool { return errors.Is(err, ErrOffline) || errors.Is(err, ErrSignedOut) }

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

func (s *stock) one(p string, change func(*Stock)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if k := s.state[p]; k != nil {
		change(k)
	}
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
		look.listed[at] = true
		is, found = f.byName[next]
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
	// listed are the paths above the folders.
	listed map[string]bool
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
	f, err := l.s.d.glance(ctx, p, l.since)
	if err != nil {
		return nil, err
	}
	return f.entries, nil
}

// through calls do for each folder from a place on.
func (l *looker) through(ctx context.Context, from string, do func(p string, all []Entry) error) error {
	for line := []string{from}; len(line) > 0; {
		p := line[len(line)-1]
		line = line[:len(line)-1]
		all, err := l.list(ctx, p)
		switch {
		case p != from && errors.Is(err, ErrDenied):
			// Nobody who is signed in here may see that one, and that stays so.
			continue
		case p != from && errors.Is(err, ErrNotFound):
			// It went away while somebody looked.
			return errUnsure
		case err != nil:
			return err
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
	return nil
}

// count goes through a folder, and notes what belongs to it and how much of that is here.
func (s *stock) count(ctx context.Context, name, at string, look *looker, wanted map[string]bool) error {
	now := Stock{Path: name, Checked: time.Now()}
	err := look.through(ctx, at, func(p string, all []Entry) error {
		s.note(p, all)
		wanted[ident(s.d.listing(p))] = true
		for _, e := range all {
			if e.Folder {
				continue
			}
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
	if err != nil {
		return err
	}
	now.stage()
	s.one(name, func(k *Stock) { *k = now })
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
		if !s.copies.Has(name) {
			missing += k.room()
		}
	}
	return missing
}

// note keeps the listing of a folder for the time without a connection, if it is not here like that.
func (s *stock) note(p string, all []Entry) {
	name := s.d.listing(p)
	data, _, found := s.copies.Get(name)
	var before []Entry
	if found && json.Unmarshal(data, &before) == nil {
		own, rest := 0, map[string]Entry{}
		for _, e := range before {
			if e.Name == itself {
				own = 1
				continue
			}
			rest[e.Name] = e
		}
		if len(before)-own == len(all) && !slices.ContainsFunc(all, func(e Entry) bool {
			is, there := rest[e.Name]
			// The names of a library come without the numbers of folders.
			return !there || !(same(e, is) || e.Folder && is.Folder && e.ETag == "")
		}) {
			return
		}
		all = slices.Clone(all)
		for i, e := range all {
			if is := rest[e.Name]; e.Folder && is.Folder && e.ETag == "" {
				all[i].ETag = is.ETag
			}
		}
		if own == 1 {
			all = append(all, before[slices.IndexFunc(before, func(e Entry) bool { return e.Name == itself })])
		}
	}
	if data, err := json.Marshal(all); err == nil {
		s.put(name, time.Now().Round(0).Format(time.RFC3339Nano), data)
	}
}

// fetch brings what is missing in a folder. It returns an error when something is still missing after that.
func (s *stock) fetch(ctx context.Context, name string, look *looker) error {
	s.mu.Lock()
	k := s.state[name]
	if k == nil || k.Stage == Here || k.Stage == Lost || k.Stage == Waits || k.Stage == Counting {
		defer s.mu.Unlock()
		if k == nil || k.Stage == Here || k.Stage == Lost {
			return nil
		}
		return errUnsure
	}
	need := k.Bytes - k.BytesHere
	s.mu.Unlock()
	if free, err := space(s.copies.dir); err == nil && free-need < reserve {
		s.one(name, func(k *Stock) {
			k.Stage, k.Why = Full, fmt.Sprintf("it needs %s more, and %s are free", size(need), size(max(0, free-reserve)))
		})
		return errUnsure
	}
	var failed error
	err := look.through(ctx, name, func(p string, all []Entry) error {
		for _, e := range all {
			if e.Folder || e.Size == 0 {
				continue
			}
			at := path.Join(p, e.Name)
			missing := s.lacks(at, e, nil)
			if missing == 0 {
				continue
			}
			err := s.bring(ctx, at, e)
			switch {
			case err == nil:
				look.brought = true
				s.one(name, func(k *Stock) { k.FilesHere, k.BytesHere = k.FilesHere+1, k.BytesHere+missing })
			case noAnswer(err) || ctx.Err() != nil || errors.Is(err, errDisk):
				return err
			default:
				// This one stays away, and the others come all the same.
				failed = fmt.Errorf("%s: %w", e.Name, err)
			}
		}
		return nil
	})
	s.one(name, func(k *Stock) {
		k.stage()
		if err := cmp.Or(err, failed); err != nil && k.Stage != Here {
			k.Why = err.Error()
			if errors.Is(err, errDisk) {
				k.Stage = Full
			}
		}
	})
	return cmp.Or(err, failed)
}

// errDisk means that the disk does not take a part.
var errDisk = errors.New("it could not be written to the disk")

// bring fetches what is missing of a file, a few parts with each request.
func (s *stock) bring(ctx context.Context, p string, e Entry) error {
	b := s.d.blocks
	for i := int64(0); i*blockSize < e.Size; {
		first := b.key(p, e, i)
		if s.copies.Has(s.name(first)) {
			i++
			continue
		}
		// Somebody has read it before, and it only has to come over here.
		if data, etag, found := b.copies.Get(b.name(first)); found && int64(len(data)) == first.room() {
			if !s.put(s.name(first), etag, data) {
				return errDisk
			}
			b.copies.Drop(b.name(first))
			i++
			continue
		}
		var some []blockKey
		var want int64
		for j := i; j < i+together && j*blockSize < e.Size; j++ {
			k := b.key(p, e, j)
			if s.copies.Has(s.name(k)) || b.copies.Has(b.name(k)) {
				break
			}
			some, want = append(some, k), want+k.room()
		}
		if err := s.turn(ctx); err != nil {
			return err
		}
		data, v, err := b.remote.Read(ctx, p, i*blockSize, want)
		b.done()
		if err == nil && (v.Size >= 0 && v.Size != e.Size || int64(len(data)) != want) {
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
			if !s.put(s.name(k), v.ETag, data[:k.room()]) {
				return errDisk
			}
			data = data[k.room():]
		}
		i += int64(len(some))
	}
	return nil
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

// done lets the next one have its turn.
func (b *Memory) done() { <-b.turn }

// glance returns a listing that the server was asked for at some time or later, for nobody in particular. Nobody is asked to sign in for it, and
// others go first.
func (d *Drive) glance(ctx context.Context, p string, since time.Time) (*folder, error) {
	for {
		d.mu.Lock()
		if have := d.folders[p]; have != nil && !have.asked.Before(since) {
			d.mu.Unlock()
			return have, nil
		}
		next := d.coming[p]
		if next == nil {
			next = d.expect(p)
			next.direct = true
			go d.fetch(p, next)
		}
		d.mu.Unlock()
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

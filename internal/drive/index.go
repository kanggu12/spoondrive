package drive

import (
	"bytes"
	"cmp"
	"context"
	"encoding/gob"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"
)

// Census is a remote that can name everything in it in a few requests, however many folders there are.
type Census interface {
	// Mark says in one small request how everything stands. While it stays the same, so does the rest.
	Mark(ctx context.Context) (Mark, error)
	// All hands on everything there is, in parts.
	All(ctx context.Context, part func([]Item)) error
	// Tags returns the files whose numbers are from first to last, by number and without their paths. Each has its ETag, and what the
	// census says of it at the same moment.
	Tags(ctx context.Context, first, last int64) (map[int64]Item, error)
}

// Mark is how a library stands.
type Mark struct {
	Items            int
	Changed, Deleted time.Time
	// At is when the server said so, by its own clock.
	At time.Time
}

// same says whether nothing happened between two marks, as far as they tell.
func (m Mark) same(o Mark) bool {
	return m.Items == o.Items && m.Changed.Equal(o.Changed) && m.Deleted.Equal(o.Deleted)
}

// settled says whether the last change is long enough ago. The server counts in seconds, and another change
// in the same one leaves the mark as it is.
func (m Mark) settled() bool {
	return m.At.Sub(m.Changed) >= settling && m.At.Sub(m.Deleted) >= settling
}

// Item is a file or a folder in a census. Its number stays for as long as it is there.
type Item struct {
	ID       int64
	Path     string
	Folder   bool
	Size     int64
	Modified time.Time
	// Revision grows with every change.
	Revision int64
	// Tag is the ETag of a file, and only there in an answer to Tags.
	Tag string
}

// seconds is the time of the last change as an index has it, or 0 without one.
func (i Item) seconds() int64 {
	if i.Modified.IsZero() {
		return 0
	}
	return i.Modified.Unix()
}

const (
	settling = 5 * time.Second
	// mostItems is how many files and folders an index has at most. One takes about 200 bytes of memory.
	mostItems = 300_000
	// trusted is how long an index is good while the mark stays the same. Not every change may show in it.
	trusted = 5 * time.Minute
	// fewItems is how many files and folders a library has at most in which a census tells what is new in many folders. That is two
	// requests, and some seconds of the server's time.
	fewItems = 10_000
	// rests is how many times as long as the last census took nobody asks for another one.
	rests = 4
	// futile is how long after a failure, or a change that has to wait for its census, nobody asks again. After
	// a census that failed it is as long as after one that did not, when that is longer, up to tedious.
	futile = 10 * time.Second
	// tedious is how long nobody asks again at the most when the server has failed to send names or tags.
	tedious = 10 * time.Minute
	// inMemory is how long an index stays in memory after its last use.
	inMemory = 5 * time.Minute
	// tagged is how many files and folders one request for tags is about.
	tagged = 500
	// nameless stands for the tag of a file for which the server had none, and overtaken for that of one which has changed since the
	// census. With the size and the time from before, the new tag would say that a program here has seen the new version.
	nameless  = "-"
	overtaken = "?"
	// prompt is how long a listing waits for the mark. Then it goes to the server by itself.
	prompt = 2 * time.Second
	// A storm is a program that goes through many folders: so many listings within that time.
	stormy   = 10
	stormFor = 10 * time.Second
)

// ErrTooMany means that a library is too large for an index.
var ErrTooMany = fmt.Errorf("it has more than %d files and folders, which is too many for the index", mostItems)

// errLater means that the library changed and that it is too early for another census.
var errLater = errors.New("the library changed, and its names are read again in a moment")

// These two are for somebody who did not want to wait for longer: it is not clear yet whether the library changed, or
// it did.
var (
	ErrNoAnswer = errors.New("the server has not said yet whether anything changed")
	ErrMaking   = errors.New("the library changed, and its names are being read again")
)

// Index is everything that is in a library, as it was at one time. It never changes: a newer one takes its place.
type Index struct {
	mark Mark
	// swept is when the census began, and passing is whether it was for folders in view.
	swept   time.Time
	passing bool
	// folders are the paths, with "" for the library itself, and at finds them.
	folders []string
	at      map[string]int32
	// The rest has one entry for each file and folder, in the order of the folders and of the names in them.
	ids      []int64
	in       []int32
	names    []string
	isFolder []bool
	sizes    []int64
	modified []int64
	revision []int64
	tags     []string
	// first is where the entries of a folder begin. They end where those of the next one do.
	first []int32
	// folded are the names as they are compared.
	folded []string
	// untagged is how many files have no tag.
	untagged int
}

// stored is an index on the disk.
type stored struct {
	Form             int
	Items            int
	Changed, Deleted time.Time
	At, Swept        time.Time
	Checked          time.Time
	Took             time.Duration
	Folders          []string
	IDs              []int64
	In               []int32
	Names            []string
	IsFolder         []bool
	Sizes            []int64
	Modified         []int64
	Revision         []int64
	Tags             []string
}

// form is the number of the format. One with another number is made anew.
const form = 2

// Len is how many files and folders there are.
func (x *Index) Len() int { return len(x.ids) }

// newIndex puts a census in order.
func newIndex(mark Mark, swept time.Time, items []Item, before *Index) *Index {
	x := &Index{mark: mark, swept: swept, at: map[string]int32{"": 0}, folders: []string{""}}
	// A folder that is only in the path of something else counts too: the census may come to it later, or
	// this person may not see it.
	var add func(p string) int32
	add = func(p string) int32 {
		if n, there := x.at[p]; there {
			return n
		}
		add(parent(p))
		x.at[p] = int32(len(x.folders))
		x.folders = append(x.folders, p)
		return x.at[p]
	}
	for _, i := range items {
		add(parent(i.Path))
		if i.Folder {
			add(i.Path)
		}
	}
	slices.SortFunc(items, func(a, b Item) int {
		if n := x.at[parent(a.Path)] - x.at[parent(b.Path)]; n != 0 {
			return int(n)
		}
		return strings.Compare(a.Path, b.Path)
	})
	// The same name twice would be one file for the system.
	items = slices.CompactFunc(items, func(a, b Item) bool { return a.Path == b.Path })
	n := len(items)
	x.ids, x.in, x.names, x.isFolder = make([]int64, n), make([]int32, n), make([]string, n), make([]bool, n)
	x.sizes, x.modified, x.revision, x.tags = make([]int64, n), make([]int64, n), make([]int64, n), make([]string, n)
	for i, one := range items {
		x.ids[i], x.in[i], x.names[i] = one.ID, x.at[parent(one.Path)], one.Path[strings.LastIndexByte(one.Path, '/')+1:]
		x.isFolder[i], x.sizes[i], x.revision[i] = one.Folder, one.Size, one.Revision
		x.modified[i] = one.seconds()
	}
	x.finish()
	x.keepTags(before)
	return x
}

// finish makes what follows from the rest.
func (x *Index) finish() {
	x.first = make([]int32, len(x.folders)+1)
	for _, in := range x.in {
		x.first[in+1]++
	}
	for i := range x.folders {
		x.first[i+1] += x.first[i]
	}
	x.folded = make([]string, len(x.names))
	x.untagged = 0
	for i, name := range x.names {
		x.folded[i] = Fold(name)
	}
	x.count()
}

// count counts the files without a tag.
func (x *Index) count() {
	x.untagged = 0
	for i, t := range x.tags {
		if t == "" && !x.isFolder[i] {
			x.untagged++
		}
	}
}

// keepTags takes the tags that are missing from another index, for what is the same in it.
func (x *Index) keepTags(before *Index) {
	if before == nil {
		return
	}
	at := make(map[int64]int, len(before.ids))
	for i, id := range before.ids {
		if before.tags[i] != "" && before.tags[i] != overtaken {
			at[id] = i
		}
	}
	for i, id := range x.ids {
		if old, there := at[id]; there && x.tags[i] == "" && !x.isFolder[i] && x.revision[i] == before.revision[old] && x.sizes[i] == before.sizes[old] && x.modified[i] == before.modified[old] {
			x.tags[i] = before.tags[old]
			x.untagged--
		}
	}
}

// entry returns one of the entries as a listing has it, with the tag that belongs to it.
func (x *Index) entry(i int, tag string) Entry {
	e := Entry{Name: x.names[i], Folder: x.isFolder[i]}
	// The server says neither of a folder.
	if !e.Folder {
		if e.Size = x.sizes[i]; tag != nameless && tag != overtaken {
			e.ETag = tag
		}
		if x.modified[i] != 0 {
			e.Modified = time.Unix(x.modified[i], 0).UTC()
		}
	}
	return e
}

// list returns what is in a folder. The tags are those of all entries, and whole is whether each file in the folder has one.
func (x *Index) list(p string, tags []string) (entries []Entry, whole, found bool) {
	n, there := x.at[p]
	if !there {
		return nil, false, false
	}
	entries, whole = make([]Entry, 0, x.first[n+1]-x.first[n]), true
	for i := x.first[n]; i < x.first[n+1]; i++ {
		entries = append(entries, x.entry(int(i), tags[i]))
		whole = whole && (x.isFolder[i] || tags[i] != "" && tags[i] != overtaken)
	}
	return entries, whole, true
}

// lacking returns the files that the next request for tags is about, as places in an order by number: the most without a tag that fit into
// one, and the newest of those. A program that goes through all folders comes to the others meanwhile, and their listings have tags too.
func (x *Index) lacking(order []int, tags []string) (some []int) {
	most := 0
	for end := len(order); end > 0; {
		if i := order[end-1]; x.isFolder[i] || tags[i] != "" {
			end--
			continue
		}
		// The first and the last one have none, and so the request is not longer than it has to be.
		from, count := end-1, 0
		for at := end - 1; at >= max(0, end-tagged); at-- {
			if i := order[at]; !x.isFolder[i] && tags[i] == "" {
				from = at
				count++
			}
		}
		if count > most {
			some, most = order[from:end], count
		}
		end = from
	}
	return some
}

func (x *Index) encode(checked time.Time, took time.Duration) ([]byte, error) {
	var b bytes.Buffer
	err := gob.NewEncoder(&b).Encode(stored{form, x.mark.Items, x.mark.Changed, x.mark.Deleted, x.mark.At, x.swept, checked, took,
		x.folders, x.ids, x.in, x.names, x.isFolder, x.sizes, x.modified, x.revision, x.tags})
	return b.Bytes(), err
}

func decode(data []byte) (x *Index, checked time.Time, took time.Duration, ok bool) {
	var s stored
	if gob.NewDecoder(bytes.NewReader(data)).Decode(&s) != nil || s.Form != form {
		return nil, checked, 0, false
	}
	n := len(s.IDs)
	// What was written by this program fits together. A sum over the file has found all else before.
	if len(s.In) != n || len(s.Names) != n || len(s.IsFolder) != n || len(s.Sizes) != n || len(s.Modified) != n || len(s.Revision) != n || len(s.Tags) != n || len(s.Folders) == 0 {
		return nil, checked, 0, false
	}
	x = &Index{mark: Mark{s.Items, s.Changed, s.Deleted, s.At}, swept: s.Swept, folders: s.Folders, at: make(map[string]int32, len(s.Folders)),
		ids: s.IDs, in: s.In, names: s.Names, isFolder: s.IsFolder, sizes: s.Sizes, modified: s.Modified, revision: s.Revision, tags: s.Tags}
	for i, p := range x.folders {
		x.at[p] = int32(i)
	}
	x.finish()
	return x, s.Checked, s.Took, true
}

// indexer keeps the index of a library true.
type indexer struct {
	census Census
	copies *Copies
	// name is that of the index among the copies.
	name string
	// closed says whether nothing is kept any more.
	closed func() bool

	// mu guards the fields below.
	mu   sync.Mutex
	have *Index
	// looked is whether the disk was asked for one, and loading is there while it is.
	looked  bool
	loading chan struct{}
	// checked is when the index was last known to be true, and took is how long the last census took. since is when the index came here.
	checked, since time.Time
	took           time.Duration
	// used is when somebody wanted it last, and answered is when the server was asked for somebody last who looks for something.
	used, answered time.Time
	// under is the check that goes on, or nil. behind is a census that nobody waits for, because the mark says
	// that nothing changed, and calm is before when there is no other one.
	under, behind *check
	calm          time.Time
	// failed is why the last check brought nothing, and again is before when nobody asks the server once more.
	failed error
	again  time.Time
	// came are the tags of the index with those that came since it was made, in the order of its entries. It is nil when none did.
	came []string
	// tagging is whether tags are on their way. After fails failures in a row nobody asks for more before tags.
	tagging bool
	fails   int
	tags    time.Time
	// saved is whether the index was written once more, because it was not on the disk any longer. unwritten is whether it was made for
	// folders in view: there can be another one every half minute, and the disk gets the last of them.
	saved, unwritten bool
	// begun counts the times that all was forgotten. What was asked for before does not count after it.
	begun int
	// listings are the times of the last ones that went to the server or would have.
	listings [stormy]time.Time
	at       int
	// doubts are folders in which something was not as the index said, and since when.
	doubts map[string]time.Time
}

// check is one look at the server.
type check struct {
	// marked is closed when it is clear whether the index is still true, and over when a new one is there.
	marked, over chan struct{}
	// done and of say how far the census is.
	done, of int
	// passing is whether the index does not go to the disk yet.
	passing bool
	err     error
}

// load takes the index from the disk, once. mu is held, but not while the disk is asked.
func (x *indexer) load() {
	x.used = time.Now()
	for x.loading != nil {
		other := x.loading
		x.mu.Unlock()
		<-other
		x.mu.Lock()
	}
	if x.have != nil || x.looked {
		return
	}
	x.looked, x.loading = true, make(chan struct{})
	begun := x.begun
	x.mu.Unlock()
	data, _, found := x.copies.Get(x.name)
	var have *Index
	var checked time.Time
	var took time.Duration
	if found {
		have, checked, took, _ = decode(data)
	}
	x.mu.Lock()
	close(x.loading)
	x.loading = nil
	if have != nil && x.have == nil && x.begun == begun {
		x.have, x.checked, x.took, x.since = have, checked, took, time.Now()
	}
}

// look begins a check, or returns the one that goes on. mu is held.
func (x *indexer) look() *check {
	if x.under == nil {
		x.under = newCheck()
		go x.run(x.under, x.begun, nil)
	}
	return x.under
}

func newCheck() *check { return &check{marked: make(chan struct{}), over: make(chan struct{})} }

// run does a check. With a mark it is a census behind the scenes, of a library that stands like that.
func (x *indexer) run(c *check, begun int, mark *Mark) {
	hidden := mark != nil
	ctx := context.Background()
	if hidden {
		// Nobody is asked to sign in for it.
		ctx = Unattended(ctx)
	}
	x.mu.Lock()
	if other := x.behind; !hidden && other != nil && other.passing {
		// That one ends soon, and has all that is there by now.
		x.mu.Unlock()
		<-other.over
		x.mu.Lock()
	}
	began := time.Now()
	have, took, busy := x.have, x.took, x.behind != nil && !hidden
	x.mu.Unlock()
	made, mark, err := x.compare(ctx, c, began, mark, have, took, busy)
	spent := time.Since(began)
	x.mu.Lock()
	if x.begun != begun {
		// All was forgotten meanwhile, and this is not kept.
		x.mu.Unlock()
		c.end(ErrNotFound)
		return
	}
	// Soon enough for a server that was away for a moment, and not as often as a census can be asked for that
	// always fails near its end.
	next := time.Now().Add(futile)
	if ended(c.marked) {
		next = began.Add(max(futile, min((rests+1)*spent, spent+tedious)))
	}
	if hidden {
		x.behind = nil
		if err != nil {
			// The mark still says that nothing changed, and so there is nothing to tell anybody.
			if x.calm = next; c.passing && time.Until(next) < trusted {
				// The folders in view take turns meanwhile, and that works as well.
				x.calm = time.Now().Add(trusted)
			}
		}
	} else {
		x.under = nil
		x.failed, x.again = err, next
	}
	if made != nil {
		if x.settle(); x.have != have {
			// Tags came meanwhile.
			made.keepTags(x.have)
		}
		made.passing = c.passing
		x.have, x.took, x.since, x.saved, x.unwritten = made, spent, time.Now(), false, c.passing
		// What was not as it said since the census began can be missing in the new one too.
		maps.DeleteFunc(x.doubts, func(_ string, since time.Time) bool { return since.Before(began) })
	}
	// After somebody set the clock back, the last time lies ahead. It would count as very old until the clock is there.
	if err == nil && (began.Round(0).After(x.checked) || x.checked.After(time.Now().Round(0))) {
		x.checked = began.Round(0)
	}
	if err == nil && !hidden {
		x.answered = began.Round(0)
	}
	if err == nil && made == nil && x.behind == nil && age(x.have.swept) >= max(trusted, 20*x.took) && !time.Now().Before(x.calm) {
		// Good enough for whoever waits. Whether the mark tells of everything shows behind the scenes.
		x.behind = newCheck()
		go x.run(x.behind, x.begun, mark)
	}
	x.mu.Unlock()
	c.end(err)
	if made != nil && !c.passing {
		x.keep(made)
	}
}

// end lets go of all who wait.
func (c *check) end(err error) {
	c.err = err
	if !ended(c.marked) {
		close(c.marked)
	}
	close(c.over)
}

// compare returns a new index, or none when the one that is here is still true. busy is whether a census goes
// on already.
func (x *indexer) compare(ctx context.Context, c *check, began time.Time, mark *Mark, have *Index, took time.Duration, busy bool) (*Index, *Mark, error) {
	if mark == nil {
		now, err := x.census.Mark(ctx)
		if err != nil {
			return nil, nil, err
		}
		mark = &now
		if have != nil && have.mark.same(now) && have.mark.settled() {
			return nil, mark, nil
		}
		// One for folders in view comes before anybody asks, and does not count as an answer to that.
		if have != nil && (busy || !have.passing && age(have.swept) < rests*took) {
			return nil, nil, errLater
		}
	}
	if mark.Items > mostItems {
		return nil, nil, ErrTooMany
	}
	x.mu.Lock()
	c.of = mark.Items
	x.mu.Unlock()
	close(c.marked)
	items := make([]Item, 0, mark.Items)
	err := x.census.All(ctx, func(some []Item) {
		items = append(items, some...)
		x.mu.Lock()
		c.done += len(some)
		x.mu.Unlock()
	})
	if err != nil {
		return nil, nil, err
	}
	return newIndex(*mark, began.Round(0), items, have), mark, nil
}

// upTo returns an index of the library as it stands with this mark, for somebody who wants to know in which of many folders something is
// new. It is nil when there is none. later is whether it is too early for one, and then it is the last one that there was, or nil.
func (x *indexer) upTo(mark Mark) (have *Index, later bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if mark.Items > fewItems {
		return nil, false
	}
	x.load()
	if x.have != nil && x.have.mark.same(mark) && x.have.mark.settled() {
		return x.have, false
	}
	if x.under != nil || x.behind != nil {
		return x.have, true
	}
	if time.Now().Before(x.calm) {
		// The last one failed.
		return nil, false
	}
	if x.have != nil && age(x.have.swept) < share*x.took {
		return x.have, true
	}
	c := newCheck()
	c.passing, x.behind = true, c
	go x.run(c, x.begun, &mark)
	x.mu.Unlock()
	<-c.over
	x.mu.Lock()
	if c.err != nil {
		return nil, false
	}
	return x.have, x.have == nil
}

// keep puts the index on the disk.
func (x *indexer) keep(index *Index) {
	x.mu.Lock()
	checked, took := x.checked, x.took
	x.unwritten = x.unwritten && x.have != index
	x.mu.Unlock()
	data, err := index.encode(checked, took)
	if err != nil || x.copies == nil {
		return
	}
	x.copies.Replace(x.name, "", data, func() bool {
		x.mu.Lock()
		defer x.mu.Unlock()
		return x.have == index && !x.closed()
	})
}

// Index returns the index of the library and since when it is known to be true. It waits so long for the
// server, and then returns the one from before, or nil when there is none yet. The error says why it is not newer.
func (d *Drive) Index(ctx context.Context, wait time.Duration) (*Index, time.Time, error) {
	x := d.index
	if x == nil {
		return nil, time.Time{}, errors.ErrUnsupported
	}
	x.mu.Lock()
	x.load()
	// One that was made for folders in view says nothing of what came right after it, and somebody may look for just that.
	if x.have != nil && age(x.checked) < fresh && (!x.have.passing || age(x.answered) < fresh) {
		defer x.mu.Unlock()
		return x.have, x.checked, nil
	}
	if x.failed != nil && !errors.Is(x.failed, ErrSignedOut) && time.Now().Before(x.again) {
		defer x.mu.Unlock()
		return x.have, x.checked, x.failed
	}
	c := x.look()
	x.mu.Unlock()
	late := time.NewTimer(wait)
	defer late.Stop()
	select {
	case <-c.over:
	case <-late.C:
	case <-ctx.Done():
		return nil, time.Time{}, ctx.Err()
	}
	switch {
	case !ended(c.over):
	case c.err == nil:
		d.letsIn()
	case errors.Is(c.err, ErrDenied) || errors.Is(c.err, ErrNotFound):
		// Whoever may open only one folder of a library gets no names of it either. Its listing says whether that is so, and Barred
		// knows it after that.
		_, _, _ = d.shown(ctx, "", fresh)
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	switch {
	case ended(c.over):
		return x.have, x.checked, c.err
	case x.have != nil && ended(c.marked):
		return x.have, x.checked, ErrMaking
	case x.have != nil && age(x.checked) >= fresh:
		return x.have, x.checked, ErrNoAnswer
	}
	return x.have, x.checked, nil
}

// Making says how far the index is that is being made, or 0 of 0.
func (d *Drive) Making() (done, of int) {
	if d.index == nil {
		return 0, 0
	}
	d.index.mu.Lock()
	defer d.index.mu.Unlock()
	if c := d.index.under; c != nil {
		return c.done, c.of
	}
	return 0, 0
}

// age is how long ago something was by the clock on the wall, or very long when that was set back.
func age(t time.Time) time.Duration {
	if d := time.Now().Round(0).Sub(t.Round(0)); d >= 0 {
		return d
	}
	return 1 << 62
}

// listing returns a folder out of the index while a program goes through many of them, and since when it is
// known to be like that. onDisk is whether the disk has all of it in the index there. For anybody who opens a folder now and then,
// the server is asked.
func (x *indexer) listing(p string) (entries []Entry, at time.Time, onDisk, found bool) {
	if x == nil {
		return nil, at, false, false
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	now := time.Now()
	oldest := x.listings[x.at]
	x.listings[x.at] = now
	x.at = (x.at + 1) % stormy
	if oldest.IsZero() || now.Sub(oldest) > stormFor {
		return nil, at, false, false
	}
	x.load()
	if x.have == nil || age(x.checked) >= fresh {
		if x.failed != nil && time.Now().Before(x.again) {
			return nil, at, false, false
		}
		c := x.look()
		if x.have == nil {
			// It takes a while. This folder does not wait for it.
			return nil, at, false, false
		}
		x.mu.Unlock()
		late := time.NewTimer(prompt)
		select {
		case <-c.marked:
		case <-late.C:
		}
		late.Stop()
		x.mu.Lock()
	}
	if x.have == nil || age(x.checked) >= fresh {
		return nil, at, false, false
	}
	if x.have.untagged > 0 && !x.tagging && !time.Now().Before(x.tags) {
		x.tagging = true
		go x.tag(x.have)
	}
	if x.doubted(p) {
		return nil, at, false, false
	}
	// The tags of a large library take minutes. A folder does not wait for those of the others.
	entries, whole, found := x.have.list(p, x.known())
	if !found || !whole {
		return nil, at, false, false
	}
	return entries, x.checked, x.written(), true
}

// written says whether the disk has all that the index knows by now. mu is held.
func (x *indexer) written() bool { return !x.unwritten && x.came == nil }

// known are the tags of the index as far as they are here. mu is held.
func (x *indexer) known() []string {
	if x.came != nil {
		return x.came
	}
	return x.have.tags
}

// learn takes over the tag of an entry when it has none yet. mu is held.
func (x *indexer) learn(i int, tag string) {
	if has := x.known()[i]; x.have.isFolder[i] || tag == "" || has != "" && has != overtaken {
		return
	}
	if x.came == nil {
		// The index itself never changes.
		x.came = slices.Clone(x.have.tags)
	}
	x.came[i] = tag
}

// settle makes the tags that came a part of the index. mu is held.
func (x *indexer) settle() {
	if x.have != nil && x.came != nil {
		next := *x.have
		next.tags = x.came
		next.count()
		x.have = &next
	}
	x.came = nil
}

// listed is told what the server says of a folder that it was asked for at some time. The index has the tags of the files from that, and
// does not ask for them once more.
func (x *indexer) listed(p string, entries []Entry, asked time.Time) {
	if x == nil {
		return
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.have == nil || x.have.untagged == 0 || asked.Before(x.since) {
		// An answer from before the census can have a tag that the file had until then.
		return
	}
	n, there := x.have.at[p]
	if !there {
		return
	}
	from, to := int(x.have.first[n]), int(x.have.first[n+1])
	for _, e := range entries {
		// One that has changed since the census is another one.
		if i, there := slices.BinarySearch(x.have.names[from:to], e.Name); there && !e.Folder && x.have.sizes[from+i] == e.Size && x.have.modified[from+i] == e.Modified.Unix() {
			x.learn(from+i, e.ETag)
		}
	}
}

// before returns a folder out of the index however old that is, for when the server cannot be asked, and since
// when it is known to be like that.
func (x *indexer) before(p string) (entries []Entry, at time.Time, onDisk, found bool) {
	if x == nil {
		return nil, at, false, false
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	x.load()
	if x.have == nil {
		return nil, at, false, false
	}
	if x.doubted(p) {
		return nil, at, false, false
	}
	entries, _, found = x.have.list(p, x.known())
	return entries, x.checked, x.written(), found
}

// doubt notes that something in a folder was not as the index said.
func (x *indexer) doubt(p string) {
	if x == nil {
		return
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.have != nil {
		x.doubts[p] = time.Now().Round(0)
	}
}

// doubtBelow notes that a folder is not there any more, or somewhere else, with all that is in it.
func (x *indexer) doubtBelow(p string) { x.doubt(p + "/") }

// doubted says whether the index has to be left aside for a folder. mu is held.
func (x *indexer) doubted(p string) bool {
	is := func(p string) bool {
		since, there := x.doubts[p]
		return there && since.After(x.have.swept)
	}
	if is(p) {
		return true
	}
	for at := p; at != ""; at = parent(at) {
		if is(at + "/") {
			return true
		}
	}
	return false
}

// tag asks for the tags that are missing in an index, a few hundred at a time and one request after the other, with a short
// rest between them. Folders use them as they come.
func (x *indexer) tag(old *Index) {
	var err error
	defer func() {
		x.mu.Lock()
		defer x.mu.Unlock()
		x.tagging = false
		if err == nil {
			x.fails = 0
			return
		}
		x.tags = time.Now().Add(min(futile<<min(x.fails, 10), tedious))
		x.fails++
	}()
	order := make([]int, len(old.ids))
	for i := range order {
		order[i] = i
	}
	slices.SortFunc(order, func(a, b int) int { return int(old.ids[a] - old.ids[b]) })
	pause := time.Duration(0)
	for {
		var some []int
		x.mu.Lock()
		if x.have == old && time.Since(x.used) <= inMemory {
			some = old.lacking(order, x.known())
		}
		x.mu.Unlock()
		if len(some) == 0 {
			break
		}
		if pause > 0 {
			// Listings bring some of them meanwhile.
			time.Sleep(pause)
			pause = 0
			continue
		}
		began := time.Now()
		var got map[int64]Item
		// Nobody is asked to sign in for it. The program can be done long since.
		if got, err = x.census.Tags(Unattended(context.Background()), old.ids[some[0]], old.ids[some[len(some)-1]]); err != nil {
			break
		}
		x.mu.Lock()
		if x.have == old {
			for _, i := range some {
				// The tag of a file that has changed since the census, or left, belongs to no version that is known here. Asking again
				// brings no more. Its folder is listed.
				tag := overtaken
				if is, there := got[old.ids[i]]; there && is.Revision == old.revision[i] && is.Size == old.sizes[i] && is.seconds() == old.modified[i] {
					tag = cmp.Or(is.Tag, nameless)
				}
				x.learn(i, tag)
			}
		}
		x.mu.Unlock()
		pause = min(time.Since(began), 2*time.Second) / 4
	}
	x.mu.Lock()
	if x.have != old || x.came == nil {
		// Whoever put another one in its place has kept that, or does so now.
		x.mu.Unlock()
		return
	}
	x.settle()
	have := x.have
	x.mu.Unlock()
	x.keep(have)
}

// rest gives back the memory of an index that nobody uses. It is on the disk still.
func (x *indexer) rest() {
	if x == nil {
		return
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.have == nil || x.under != nil || x.behind != nil || x.tagging || time.Since(x.used) <= inMemory || x.copies == nil {
		return
	}
	if x.unwritten || !x.saved && !x.copies.Has(x.name) {
		// Otherwise it had to make room there, or somebody cleared the copies.
		x.saved = true
		go x.keep(x.have)
		return
	}
	x.have, x.came, x.looked, x.saved = nil, nil, false, false
}

// newIndexer makes one for a remote that can be counted, and nil for any other.
func newIndexer(r Remote, copies *Copies, id string, closed func() bool) *indexer {
	c, can := r.(Census)
	if !can {
		return nil
	}
	return &indexer{census: c, copies: copies, name: id + "\x00index", closed: closed, doubts: map[string]time.Time{}}
}

// forget lets go of all that is known.
func (x *indexer) forget() {
	if x == nil {
		return
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	x.begun++
	x.under, x.behind = nil, nil
	x.came = nil
	x.have, x.looked, x.checked, x.failed, x.took, x.calm, x.saved, x.unwritten = nil, false, time.Time{}, nil, 0, time.Time{}, false, false
	clear(x.doubts)
}

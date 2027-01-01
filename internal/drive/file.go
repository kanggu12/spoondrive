package drive

import (
	"bytes"
	"container/list"
	"context"
	"errors"
	"fmt"
	"io"
	"runtime/debug"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// blockSize is how much of a file one request brings. A request takes about a third of a
	// second before its first byte, so small ones would make reading slow, and large ones would
	// make a look at the first lines of a file expensive.
	blockSize = 2 << 20
	// ahead is how many blocks are fetched before they are asked for when a file is read in order.
	ahead = 3
	// After long blocks in order, a program most likely goes through all of a file. One request then brings
	// together blocks, and two such are on their way before they are asked for. The server counts requests,
	// and a file of many GB would otherwise use up what it takes.
	long     = 8
	together = 4
	// idle is how long a part stays in memory after it was used. With many libraries on, each would
	// otherwise keep its share for days.
	idle = time.Minute
)

// blockKey names a part of one version of a file. A changed file has other keys, so old parts are
// never handed out for it.
type blockKey struct {
	// library is the one that the path is in.
	library string
	path    string
	etag    string
	size    int64
	mtime   int64
	index   int64
}

// block is a part of a file, or the request for it that is under way.
type block struct {
	key blockKey
	// done is closed when the fields below are set.
	done chan struct{}
	data []byte
	etag string
	err  error
	// used is when it was asked for last, and wanted is whether a program did that, or only somebody
	// who thinks that it will. The second keeps it here until the program comes, or letGo says that it
	// will not. The lock of the blocks guards both.
	used   time.Time
	wanted bool
}

// Memory keeps the parts that were used last, of all libraries together. If each had its own, a program
// that goes through many of them would fill it once for each.
type Memory struct {
	// room is how many blocks are kept that were used, and how many may be here or on their way that
	// nobody asked for yet.
	room int

	// mu guards the two below. The front of order is what was used last.
	mu    sync.Mutex
	byKey map[blockKey]*list.Element
	order *list.List

	// reads is how many requests are on their way for what people read. Whoever fetches something for later waits for them, and for turn: one
	// request at a time does that, for all libraries together.
	reads atomic.Int32
	turn  chan struct{}
}

// NewMemory makes room for so many bytes of what was used last.
func NewMemory(limit int64) *Memory {
	// With fewer, one program would find no room for what is read ahead for it.
	room := max(int(limit/blockSize), 2*(ahead+1))
	return &Memory{room: room, byKey: map[blockKey]*list.Element{}, order: list.New(), turn: make(chan struct{}, 1)}
}

// blocks are the parts of one library.
type blocks struct {
	*Memory
	remote   Remote
	copies   *Copies
	activity *Activity
	// id is in front of every path in the copies.
	id string
	// closed is set when no more copies are wanted.
	closed atomic.Bool
	// stock has the folders that a person keeps on this computer, or is nil.
	stock atomic.Pointer[stock]
}

func newBlocks(r Remote, memory *Memory, copies *Copies, id string, a *Activity) *blocks {
	return &blocks{Memory: memory, remote: r, copies: copies, id: id, activity: a}
}

// get returns a block and starts the request for it when nobody has. It does not wait. wanted says
// that a program asks for it now.
func (b *blocks) get(k blockKey, wanted bool) *block {
	b.mu.Lock()
	defer b.mu.Unlock()
	if e := b.byKey[k]; e != nil {
		b.order.MoveToFront(e)
		n := e.Value.(*block)
		n.used, n.wanted = time.Now(), n.wanted || wanted
		return n
	}
	n := &block{key: k, done: make(chan struct{}), used: time.Now(), wanted: wanted}
	b.byKey[k] = b.order.PushFront(n)
	b.makeRoom()
	go b.fetch(n)
	return n
}

// arrived counts the time of a block from now on. It may have been on its way for longer than all
// others are here, and would be the first to go before anybody has read it.
func (b *blocks) arrived(n *block) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if e := b.byKey[n.key]; e != nil && e.Value.(*block) == n {
		n.used = time.Now()
		b.order.MoveToFront(e)
	}
}

// makeRoom drops what was used longest ago. mu is held.
func (b *Memory) makeRoom() {
	used := b.order.Len() - b.early()
	for e := b.order.Back(); e != nil && used > b.room; {
		n := e.Value.(*block)
		e = e.Prev()
		if n.wanted && ended(n.done) {
			b.drop(n)
			used--
		}
	}
}

// early counts what is on its way or came before it was asked for. If it went from here, it would
// be fetched a second time. mu is held.
func (b *Memory) early() int {
	n := 0
	for e := b.order.Front(); e != nil; e = e.Next() {
		if one := e.Value.(*block); !one.wanted || !ended(one.done) {
			n++
		}
	}
	return n
}

// expect starts a request for a block that somebody will ask for, unless there are as many as most
// already.
func (b *blocks) expect(k blockKey, most int) *block {
	b.mu.Lock()
	full := b.byKey[k] == nil && b.early() >= most
	b.mu.Unlock()
	if full {
		return nil
	}
	return b.get(k, false)
}

// expectMany starts one request for blocks that follow each other, for those of them that nobody has, and
// returns these. There is none when there would be more than most that nobody asked for yet: the parts of one
// request would become requests of their own.
func (b *blocks) expectMany(keys []blockKey, most int) []*block {
	b.mu.Lock()
	defer b.mu.Unlock()
	keys = slices.DeleteFunc(keys, func(k blockKey) bool { return b.byKey[k] != nil })
	if len(keys) == 0 || b.early()+len(keys) > most {
		return nil
	}
	var all []*block
	for _, k := range keys {
		n := &block{key: k, done: make(chan struct{}), used: time.Now()}
		b.byKey[k] = b.order.PushFront(n)
		all = append(all, n)
	}
	b.makeRoom()
	go b.fetch(all...)
	return all
}

// letGo takes back that somebody will ask for these blocks. They stay for as long as any others that were used.
func (b *Memory) letGo(all ...*block) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, n := range all {
		n.wanted = true
	}
}

// Rest gives back the memory of parts that nobody reads any more. It is called now and then.
func (b *Memory) Rest() {
	if b.rest() {
		// By itself Go keeps it for minutes, and nobody reads now who would have to wait.
		debug.FreeOSMemory()
	}
}

// rest lets go of what nobody asked for lately, and says whether that was the last there was. The
// copies on the disk have it still.
func (b *Memory) rest() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	had := b.order.Len()
	for e := b.order.Back(); e != nil; {
		n := e.Value.(*block)
		if time.Since(n.used) < idle {
			return false
		}
		// drop takes it out of the order, and with it the way to the next one.
		e = e.Prev()
		// One that is still on its way, over a slow line or until somebody signs in, can be joined.
		if ended(n.done) {
			b.drop(n)
		}
	}
	return had > 0 && b.order.Len() == 0
}

// forget lets go of all of this library.
func (b *blocks) forget() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for e := b.order.Back(); e != nil; {
		n := e.Value.(*block)
		e = e.Prev()
		if n.key.library == b.id {
			b.drop(n)
		}
	}
}

// drop takes a block out. mu is held.
func (b *Memory) drop(n *block) {
	// A newer block may have taken the key, and that one stays.
	if e := b.byKey[n.key]; e != nil && e.Value.(*block) == n {
		b.order.Remove(e)
		delete(b.byKey, n.key)
	}
}

// room is how much of a file is in the block with this key.
func (k blockKey) room() int64 { return min(blockSize, k.size-k.index*blockSize) }

// name is what the block is called in the copies.
func (b *blocks) name(k blockKey) string {
	// A version without a name cannot be told from the next one, so it is never kept on the disk.
	if k.etag == "" {
		return ""
	}
	return fmt.Sprintf("%s\x00%s\x00%s\x00%d\x00%d\x00%d", b.id, k.path, k.etag, k.size, k.mtime, k.index)
}

// fetch fills blocks of one file, in their order: from the copies, and the rest with one request for all that
// follow each other.
func (b *blocks) fetch(all ...*block) {
	var some []*block
	for _, n := range all {
		if data, etag, found := b.find(n.key); found && int64(len(data)) == n.key.room() {
			n.data, n.etag = data, etag
			b.activity.got(n.key, n.key.room(), false)
			if len(all) > 1 {
				b.arrived(n)
			}
			close(n.done)
			continue
		}
		if len(some) > 0 && some[len(some)-1].key.index+1 != n.key.index {
			go b.ask(some)
			some = nil
		}
		some = append(some, n)
	}
	if len(some) > 0 {
		b.ask(some)
	}
}

// ask fills blocks that follow each other from the server.
func (b *blocks) ask(some []*block) {
	first, want := some[0].key, int64(0)
	for _, n := range some {
		want += n.key.room()
	}
	b.reads.Add(1)
	data, v, err := b.remote.Read(context.Background(), first.path, first.index*blockSize, want)
	b.reads.Add(-1)
	// A size other than the listing's means another version. So does an answer that is too short.
	if err == nil && (v.Size >= 0 && v.Size != first.size || int64(len(data)) != want) {
		err = ErrChanged
	}
	for _, n := range some {
		n.etag, n.err = v.ETag, err
		if err != nil {
			// A failure is not kept: the next read asks again.
			b.mu.Lock()
			b.drop(n)
			b.mu.Unlock()
			close(n.done)
			continue
		}
		n.data, data = data[:n.key.room()], data[n.key.room():]
		if len(some) > 1 {
			// Each has its own memory, and gives it back alone.
			n.data = bytes.Clone(n.data)
		}
		// Before the reader goes on, so that the status is never behind what a program has.
		b.activity.got(n.key, n.key.room(), true)
		b.arrived(n)
		close(n.done)
	}
	if err != nil {
		return
	}
	for _, n := range some {
		// After the reader has its data: a slow disk then costs nobody any time.
		b.shelve(n.key, v.ETag, n.data)
	}
}

// File is an open file. All that is read through it comes from the version it was opened at.
type File struct {
	drive *Drive
	// at is where it is, and which version. here returns that as it is now.
	at atomic.Pointer[spot]

	seen *Seen
	// quiet is a file that is read for its words. Nothing follows from it for the files beside it, and little
	// for what comes next in it.
	quiet bool
	// plain is a file that is read as the server has it, whatever is here.
	plain bool
	// reads is whether the program that opened it can only read it. Nobody changes that once others know of the file.
	reads bool
	// draft is what is here in its place, or nil, and number finds that. wrote is whether anything was changed through this
	// one. mu guards all three.
	draft  *draft
	number uint64
	wrote  bool
	// who is the program that has it open, or 0, and heard the last draft that is known to have been read through this one. mu guards
	// them.
	who   int
	heard *draft
	// asked is the path that the program knows, when it is an old one. Nobody changes that once others know of the file.
	asked string
	// first is where it was when it was opened.
	first *spot
	// opened is when somebody opened it, view is the version as one that is known here, and read is whether something of it was read
	// through this one. failed is why something that a program wrote is not in the draft. mu guards these too.
	opened time.Time
	view   *view
	read   bool
	failed error
	// aside is what the file became when a program here put it out of the way, and gone is whether one put another in its place.
	aside atomic.Pointer[draft]
	gone  atomic.Bool

	// mu guards last, since a system reads ahead with several threads.
	mu sync.Mutex
	// last is the block that was read last, or -1, and inRow how many before it were read in order.
	last, inRow int64
	// begun is whether anything was read.
	begun bool
	// stepped is whether the walk has heard of it. Two programs side by side would look like one that goes back if it heard twice.
	stepped bool
	// coming are the blocks that were asked for before anybody read them.
	coming []*block
}

// Seen is what the server called a version when it sent the first part of it. All who read this
// version share one, for as long as the system keeps parts of it: a program that opens the file
// again gets those without a question here, and the rest has to be of the same version.
type Seen struct {
	mu   sync.Mutex
	etag string
	// also are what the server called the same version after it was moved.
	also []string
}

// same says whether a part belongs to the others. The first part decides what they are.
func (s *Seen) same(etag string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.etag == "" {
		s.etag = etag
	}
	return s.etag == etag || slices.Contains(s.also, etag)
}

// moved notes that a version has another name since it is somewhere else.
func (s *Seen) moved(from, to string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.etag != "" && (s.etag == from || slices.Contains(s.also, from)) && !slices.Contains(s.also, to) {
		s.also = append(s.also, to)
	}
}

// name is what the server called the version that was read, or "".
func (s *Seen) name() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.etag
}

// Open opens a file at the version that its listing shows.
func (d *Drive) Open(ctx context.Context, p string) (*File, error) {
	at := d.leads(ctx, p)
	e, err := d.lookup(ctx, at)
	if err != nil {
		return nil, err
	}
	if e.Folder {
		return nil, ErrNotFile
	}
	return d.openAt(at, e, new(Seen)).as(p), nil
}

// file makes an open file.
func (d *Drive) file(p string, e Entry, seen *Seen) *File {
	f := &File{drive: d, seen: seen, last: -1}
	f.first = &spot{path: p, entry: e, moves: d.trail.length()}
	f.at.Store(f.first)
	return f
}

// OpenAt opens the version of a file that was seen before. When the server has another one by
// now, reading fails with ErrChanged.
func (d *Drive) OpenAt(p string, e Entry, seen *Seen) *File {
	return d.openAt(d.leadsFor(0, p), e, seen).as(p)
}

// as notes the path by which a program has asked for a file, when that is an old one.
func (f *File) as(p string) *File {
	if f.here().path != p {
		f.asked = p
	}
	return f
}

func (d *Drive) openAt(p string, e Entry, seen *Seen) *File {
	f := d.file(p, e, seen)
	f.opened = time.Now()
	if e.draft != nil {
		o := e.draft.out
		o.mu.Lock()
		defer o.mu.Unlock()
		if f.number = e.draft.number; !e.draft.dead {
			f.join(e.draft)
		}
	}
	return f
}

// certain is how old a listing may be that nobody doubts when a file in it is opened.
const certain = 2 * time.Second

// Still finds out for a program that has just opened the file whether the server has this version yet, when what is known about it is
// some seconds old. Later it would be too late: the program has begun to read then, and can only get an error. The answer brings the start
// of the file along, which nearly every program reads first. Without an answer it is taken for the same, and reading says the rest.
func (f *File) Still(ctx context.Context) bool {
	at := f.here()
	if f.local() != nil || at.entry.draft != nil || at.entry.Size == 0 {
		return true
	}
	f.drive.mu.Lock()
	in := f.drive.folders[parent(at.path)]
	sure := in != nil && in.age() < certain
	f.drive.mu.Unlock()
	if sure {
		return true
	}
	// The next ones can be on their way while this one is waited for.
	f.step()
	b := f.drive.blocks.get(f.key(0), true)
	select {
	case <-b.done:
	case <-ctx.Done():
		return true
	}
	err := f.check(b)
	return !errors.Is(err, ErrChanged) && !errors.Is(err, ErrNotFound)
}

// step tells the walk once that a program has come to this file.
func (f *File) step() {
	f.mu.Lock()
	first := !f.stepped && !f.quiet
	f.stepped = true
	f.mu.Unlock()
	if first {
		f.drive.step(f.here().path, false)
	}
}

// Done says that nobody reads this file any more.
func (f *File) Done() {
	f.leave()
	f.mu.Lock()
	left := f.coming
	f.coming = nil
	f.mu.Unlock()
	f.drive.blocks.letGo(left...)
}

// Entry returns the version that the file was opened at.
func (f *File) Entry() Entry { return f.here().entry }

// ReadAt fills buf from a place in the file and returns how much it filled. It ends early only at
// the end of the file, and then with io.EOF.
func (f *File) ReadAt(ctx context.Context, buf []byte, off int64) (int, error) {
	if d := f.local(); d != nil {
		n, err := d.readAt(ctx, buf, off)
		if err == nil || errors.Is(err, io.EOF) {
			f.lookedAt(d)
		}
		return n, err
	}
	f.mu.Lock()
	first, known := !f.begun, f.view != nil && f.read
	f.begun = true
	f.mu.Unlock()
	if first && !f.quiet {
		f.step()
		if !f.plain {
			f.drive.sawOne(f.here().path, f.here().entry)
		}
	}
	n := 0
	// to is the last block that this is about.
	to := (off + int64(len(buf)) - 1) / blockSize
	for n < len(buf) && off < f.here().entry.Size {
		index, at := off/blockSize, f.here()
		b := f.drive.blocks.get(f.key(index), true)
		f.readAhead(index, to)
		select {
		case <-b.done:
		case <-ctx.Done():
			return n, ctx.Err()
		}
		if err := f.check(b); err != nil {
			if f.elsewhere(ctx, at, err) {
				continue
			}
			return n, err
		}
		got := copy(buf[n:], b.data[off-index*blockSize:])
		n += got
		off += int64(got)
	}
	if !known {
		f.looked()
	}
	if n < len(buf) {
		return n, io.EOF
	}
	return n, nil
}

func (f *File) key(index int64) blockKey {
	return f.drive.blocks.key(f.here().path, f.here().entry, index)
}

func (b *blocks) key(p string, e Entry, index int64) blockKey {
	return blockKey{b.id, p, e.ETag, e.Size, e.Modified.UnixNano(), index}
}

// check makes sure that a block belongs to the version that was read before. Two versions in one
// file would be damage that nobody notices.
func (f *File) check(b *block) error {
	err := b.err
	if err == nil && !f.seen.same(b.etag) {
		err = ErrChanged
	}
	if errors.Is(err, ErrChanged) || errors.Is(err, ErrNotFound) {
		// The listing is out of date. Without this, opening the file again would fail for as long
		// as the listing is kept.
		f.drive.forget(f.here().path)
	}
	return err
}

// readAhead starts the next blocks when a file is read in order, and those up to to in any case. A file manager
// that looks at the start of each file for a preview does not set it off.
func (f *File) readAhead(index, to int64) {
	f.mu.Lock()
	inOrder := index == f.last+1 && f.last >= 0
	var left []*block
	switch {
	case inOrder:
		f.inRow++
	case index != f.last && index != f.last-1:
		// One back is no jump: a system asks with several threads, and they overtake each other.
		f.inRow = 0
		// What was to come after the place before would keep its room from all others for a minute.
		left, f.coming = f.coming, nil
	}
	f.last = index
	through := f.inRow >= long && !f.quiet
	f.mu.Unlock()
	f.drive.blocks.letGo(left...)
	var more []*block
	defer func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.coming = append(slices.DeleteFunc(f.coming, func(n *block) bool { return n.key.index <= index }), more...)
	}()
	if through {
		// What is left of the four that this one belongs to, and the next three times four, so that a far server has something to do all
		// the time. All but the first four are not for a time when many programs do the same: with one request each on its way all of
		// them get on.
		room := f.drive.blocks.room
		next := (index/together + 1) * together
		for from, end := index+1, next; from < next+3*together; from, end = end, end+together {
			var keys []blockKey
			for i := from; i < end && i*blockSize < f.here().entry.Size; i++ {
				keys = append(keys, f.key(i))
			}
			most := room
			if from >= next+together {
				most = room / 2
			}
			more = append(more, f.drive.blocks.expectMany(keys, most)...)
		}
		return
	}
	switch {
	case inOrder && f.quiet:
		to = max(to, index+1)
	case inOrder:
		to = max(to, index+ahead)
	}
	for i := index + 1; i <= min(to, index+ahead) && i*blockSize < f.here().entry.Size; i++ {
		if n := f.drive.blocks.expect(f.key(i), f.drive.blocks.room); n != nil {
			more = append(more, n)
		}
	}
}

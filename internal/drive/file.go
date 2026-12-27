package drive

import (
	"container/list"
	"context"
	"errors"
	"fmt"
	"io"
	"runtime/debug"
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
}

// NewMemory makes room for so many bytes of what was used last.
func NewMemory(limit int64) *Memory {
	// With fewer, one program would find no room for what is read ahead for it.
	room := max(int(limit/blockSize), 2*(ahead+1))
	return &Memory{room: room, byKey: map[blockKey]*list.Element{}, order: list.New()}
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

// letGo takes back that somebody will ask for a block. It stays for as long as any other that was used.
func (b *Memory) letGo(n *block) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n.wanted = true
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

// fetch fills a block.
func (b *blocks) fetch(n *block) {
	off := n.key.index * blockSize
	want := min(blockSize, n.key.size-off)
	// A version without a name cannot be told from the next one, so it is never kept on the disk.
	name := ""
	if n.key.etag != "" {
		name = fmt.Sprintf("%s\x00%s\x00%s\x00%d\x00%d\x00%d", b.id, n.key.path, n.key.etag, n.key.size, n.key.mtime, n.key.index)
	}
	if data, etag, found := b.copies.Get(name); found && int64(len(data)) == want {
		n.data, n.etag = data, etag
		b.activity.got(n.key, want, false)
		close(n.done)
		return
	}
	data, v, err := b.remote.Read(context.Background(), n.key.path, off, want)
	// A size other than the listing's means another version. So does an answer that is too short.
	if err == nil && (v.Size >= 0 && v.Size != n.key.size || int64(len(data)) != want) {
		err = ErrChanged
	}
	n.data, n.etag, n.err = data, v.ETag, err
	if err != nil {
		// A failure is not kept: the next read asks again.
		b.mu.Lock()
		b.drop(n)
		b.mu.Unlock()
	}
	if err == nil {
		// Before the reader goes on, so that the status is never behind what a program has.
		b.activity.got(n.key, want, true)
		b.arrived(n)
	}
	close(n.done)
	if err == nil {
		// After the reader has its data: a slow disk then costs nobody any time.
		b.copies.Put(name, v.ETag, data, func() bool { return !b.closed.Load() })
	}
}

// File is an open file. All that is read through it comes from the version it was opened at.
type File struct {
	drive *Drive
	path  string
	entry Entry

	seen *Seen
	// quiet is a file that is read for its words. Nothing follows from it for the files beside it, and little
	// for what comes next in it.
	quiet bool

	// mu guards last, since a system reads ahead with several threads.
	mu sync.Mutex
	// last is the block that was read last, or -1.
	last int64
	// begun is whether anything was read.
	begun bool
}

// Seen is what the server called a version when it sent the first part of it. All who read this
// version share one, for as long as the system keeps parts of it: a program that opens the file
// again gets those without a question here, and the rest has to be of the same version.
type Seen struct {
	mu   sync.Mutex
	etag string
}

// same says whether a part belongs to the others. The first part decides what they are.
func (s *Seen) same(etag string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.etag == "" {
		s.etag = etag
	}
	return s.etag == etag
}

// Open opens a file at the version that its listing shows.
func (d *Drive) Open(ctx context.Context, p string) (*File, error) {
	e, err := d.Lookup(ctx, p)
	if err != nil {
		return nil, err
	}
	if e.Folder {
		return nil, ErrNotFile
	}
	return d.OpenAt(p, e, new(Seen)), nil
}

// OpenAt opens the version of a file that was seen before. When the server has another one by
// now, reading fails with ErrChanged.
func (d *Drive) OpenAt(p string, e Entry, seen *Seen) *File {
	return &File{drive: d, path: p, entry: e, seen: seen, last: -1}
}

// Entry returns the version that the file was opened at.
func (f *File) Entry() Entry { return f.entry }

// ReadAt fills buf from a place in the file and returns how much it filled. It ends early only at
// the end of the file, and then with io.EOF.
func (f *File) ReadAt(ctx context.Context, buf []byte, off int64) (int, error) {
	f.mu.Lock()
	first := !f.begun
	f.begun = true
	f.mu.Unlock()
	if first && !f.quiet {
		f.drive.step(f.path, false)
	}
	n := 0
	// to is the last block that this is about.
	to := (off + int64(len(buf)) - 1) / blockSize
	for n < len(buf) && off < f.entry.Size {
		index := off / blockSize
		b := f.drive.blocks.get(f.key(index), true)
		f.readAhead(index, to)
		select {
		case <-b.done:
		case <-ctx.Done():
			return n, ctx.Err()
		}
		if err := f.check(b); err != nil {
			return n, err
		}
		got := copy(buf[n:], b.data[off-index*blockSize:])
		n += got
		off += int64(got)
	}
	if n < len(buf) {
		return n, io.EOF
	}
	return n, nil
}

func (f *File) key(index int64) blockKey { return f.drive.blocks.key(f.path, f.entry, index) }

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
		f.drive.forget(f.path)
	}
	return err
}

// readAhead starts the next blocks when a file is read in order, and those up to to in any case. A file manager
// that looks at the start of each file for a preview does not set it off.
func (f *File) readAhead(index, to int64) {
	f.mu.Lock()
	inOrder := index == f.last+1 && f.last >= 0
	f.last = index
	f.mu.Unlock()
	switch {
	case inOrder && f.quiet:
		to = max(to, index+1)
	case inOrder:
		to = max(to, index+ahead)
	}
	for i := index + 1; i <= min(to, index+ahead) && i*blockSize < f.entry.Size; i++ {
		f.drive.blocks.expect(f.key(i), f.drive.blocks.room)
	}
}

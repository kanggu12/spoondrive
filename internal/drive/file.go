package drive

import (
	"container/list"
	"context"
	"fmt"
	"io"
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
	path  string
	etag  string
	size  int64
	mtime int64
	index int64
}

// block is a part of a file, or the request for it that is under way.
type block struct {
	key blockKey
	// done is closed when the fields below are set.
	done chan struct{}
	data []byte
	etag string
	err  error
	// used is when it was asked for last. The lock of the blocks guards it.
	used time.Time
}

// blocks keeps the parts that were used last.
type blocks struct {
	remote   Remote
	copies   *Copies
	activity *Activity
	// id is in front of every path in the copies.
	id string
	// room is how many blocks are kept.
	room int
	// closed is set when no more copies are wanted.
	closed atomic.Bool

	// mu guards the two below. The front of order is what was used last.
	mu    sync.Mutex
	byKey map[blockKey]*list.Element
	order *list.List
}

func newBlocks(r Remote, memory int64, copies *Copies, id string, a *Activity) *blocks {
	// Fewer would throw out what is read ahead before it is used.
	room := max(int(memory/blockSize), 2*(ahead+1))
	return &blocks{remote: r, copies: copies, id: id, activity: a, room: room, byKey: map[blockKey]*list.Element{}, order: list.New()}
}

// get returns a block and starts the request for it when nobody has. It does not wait.
func (b *blocks) get(k blockKey) *block {
	b.mu.Lock()
	defer b.mu.Unlock()
	if e := b.byKey[k]; e != nil {
		b.order.MoveToFront(e)
		n := e.Value.(*block)
		n.used = time.Now()
		return n
	}
	n := &block{key: k, done: make(chan struct{}), used: time.Now()}
	b.byKey[k] = b.order.PushFront(n)
	for b.order.Len() > b.room {
		// A reader that still waits for this block has it in hand, so it can go from here.
		b.drop(b.order.Back().Value.(*block))
	}
	go b.fetch(n)
	return n
}

// rest lets go of what nobody asked for lately. The copies on the disk have it still.
func (b *blocks) rest() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for e := b.order.Back(); e != nil; {
		n := e.Value.(*block)
		if time.Since(n.used) < idle {
			return
		}
		// drop takes it out of the order, and with it the way to the next one.
		e = e.Prev()
		select {
		case <-n.done:
			b.drop(n)
		default:
			// Still on its way, over a slow line or after a new sign-in, and others can join.
		}
	}
}

// drop takes a block out. mu is held.
func (b *blocks) drop(n *block) {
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

	// mu guards the two below, since a system reads ahead with several threads.
	mu sync.Mutex
	// etag is what the server called the version when it sent the first part.
	etag string
	// last is the block that was read last, or -1.
	last int64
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
	return d.OpenAt(p, e), nil
}

// OpenAt opens the version of a file that was seen before. When the server has another one by
// now, reading fails with ErrChanged.
func (d *Drive) OpenAt(p string, e Entry) *File {
	return &File{drive: d, path: p, entry: e, last: -1}
}

// Entry returns the version that the file was opened at.
func (f *File) Entry() Entry { return f.entry }

// ReadAt fills buf from a place in the file and returns how much it filled. It ends early only at
// the end of the file, and then with io.EOF.
func (f *File) ReadAt(ctx context.Context, buf []byte, off int64) (int, error) {
	n := 0
	for n < len(buf) && off < f.entry.Size {
		index := off / blockSize
		b := f.drive.blocks.get(f.key(index))
		f.readAhead(index)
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

func (f *File) key(index int64) blockKey {
	return blockKey{f.path, f.entry.ETag, f.entry.Size, f.entry.Modified.UnixNano(), index}
}

// check makes sure that a block belongs to the version that was read before. Two versions in one
// file would be damage that nobody notices.
func (f *File) check(b *block) error {
	err := b.err
	if err == nil {
		f.mu.Lock()
		if f.etag == "" {
			f.etag = b.etag
		}
		if f.etag != b.etag {
			err = ErrChanged
		}
		f.mu.Unlock()
	}
	if err == ErrChanged {
		// The listing is out of date. Without this, opening the file again would fail for as long
		// as the listing is kept.
		f.drive.forget(f.path)
	}
	return err
}

// readAhead starts the next blocks when a file is read in order. A file manager that looks at the
// start of each file for a preview does not set it off.
func (f *File) readAhead(index int64) {
	f.mu.Lock()
	inOrder := index == f.last+1 && f.last >= 0
	f.last = index
	f.mu.Unlock()
	if !inOrder {
		return
	}
	for i := index + 1; i <= index+ahead && i*blockSize < f.entry.Size; i++ {
		f.drive.blocks.get(f.key(i))
	}
}

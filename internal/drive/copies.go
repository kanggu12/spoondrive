package drive

import (
	"bytes"
	"container/list"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kanggu12/spoondrive/internal/system"
)

// Copies keeps parts of files on the disk, so that what was read once opens again without the
// server. All libraries share one, and the parts used longest ago leave first. A nil Copies keeps
// nothing.
type Copies struct {
	// dir holds one file for each part, named after what is in it.
	dir string
	// writing is held by all who write a copy, and by the one who deletes them all, so that none
	// turns up after that.
	writing sync.RWMutex
	// reading is held by all who read a copy, and on Windows for a moment by the one who puts another in its place, which
	// it does not do to a file that is open. Linux does, and there nobody waits for a disk that hangs.
	reading sync.RWMutex
	// turns has room for all who may write or wait for it at the same time.
	turns chan struct{}

	// mu guards the fields below. The front of order is what was used last.
	mu    sync.Mutex
	limit int64
	size  int64
	byID  map[string]*list.Element
	order *list.List
}

// atOnce is how many copies may be on their way to the disk. Each holds its data in memory, and a disk
// that is slower than the network, such as a home folder on a server, would never catch up.
const atOnce = 8

// patience is how long a listing waits for its turn, which is small, and anything for a file that another program has.
const patience = 2 * time.Second

// unfinished starts the name of a copy that is being written.
const unfinished = ".new-"

// copied is one part on the disk.
type copied struct {
	id   string
	size int64
}

// OpenCopies takes up the copies in a folder. limit is how many bytes they may have.
func OpenCopies(dir string, limit int64) (*Copies, error) {
	// Only their owner reads them: they are other people's documents.
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	// The folder can be a link to a larger disk, and a walk does not follow the one it starts at.
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	c := &Copies{dir: dir, limit: limit, turns: make(chan struct{}, atOnce), byID: map[string]*list.Element{}, order: list.New()}
	type old struct {
		copied
		used time.Time
	}
	parts, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	// Each file is a question to the disk, and there can be 100,000 of them. A home folder on a server
	// takes a while for each, and answers many at once as fast as one.
	var (
		mu    sync.Mutex
		have  []old
		wait  sync.WaitGroup
		turns = make(chan struct{}, 32)
	)
	for _, part := range parts {
		wait.Go(func() {
			turns <- struct{}{}
			defer func() { <-turns }()
			// What is no folder has nothing in it.
			entries, _ := os.ReadDir(filepath.Join(dir, part.Name()))
			var some []old
			for _, e := range entries {
				// Only what looks like ours counts, and only ours is ever deleted.
				fresh := strings.HasPrefix(e.Name(), unfinished)
				if !fresh && len(e.Name()) != 2*sha256.Size {
					continue
				}
				i, err := e.Info()
				switch {
				case err != nil:
					// A file that left since the folder was read is no longer a copy.
				case !fresh:
					some = append(some, old{copied{e.Name(), i.Size()}, i.ModTime()})
				case time.Since(i.ModTime()) > time.Hour:
					// What was being written when a service was killed. One from just now may still be written.
					os.Remove(filepath.Join(dir, part.Name(), e.Name()))
				}
			}
			mu.Lock()
			defer mu.Unlock()
			have = append(have, some...)
		})
	}
	wait.Wait()
	// The time of a file says when it was used last, see Get.
	slices.SortFunc(have, func(a, b old) int { return b.used.Compare(a.used) })
	for _, o := range have {
		c.byID[o.id] = c.order.PushBack(&o.copied)
		c.size += o.size
	}
	c.shrink(limit)
	return c, nil
}

// Size returns how many bytes the copies have, and how many they may have.
func (c *Copies) Size() (has, limit int64) {
	if c == nil {
		return 0, 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.size, c.limit
}

// Limit changes how many bytes the copies may have. Deleting what is over it can take a while, and
// nobody waits for that.
func (c *Copies) Limit(limit int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.limit = limit
	if c.size > limit {
		go c.shrink(limit)
	}
}

// Clear deletes all copies and returns how many bytes they had.
func (c *Copies) Clear() int64 {
	c.writing.Lock()
	defer c.writing.Unlock()
	c.mu.Lock()
	had, all := c.size, c.byID
	c.byID, c.size = map[string]*list.Element{}, 0
	c.order.Init()
	c.mu.Unlock()
	// Deleting many takes a while, and whoever reads does not wait for it.
	for id := range all {
		_ = system.Remove(c.file(id))
	}
	// Nobody writes now, so what is unfinished stays so.
	left, _ := filepath.Glob(filepath.Join(c.dir, "??", unfinished+"*"))
	for _, p := range left {
		_ = system.Remove(p)
	}
	return had
}

// file returns where a part is. Folders by the first two letters keep each of them small.
func (c *Copies) file(id string) string { return filepath.Join(c.dir, id[:2], id) }

// A copy is its data, then the server's name for the version, then this at the end.
const tail = 4 + sha256.Size

// Get returns a part and the name of its version.
func (c *Copies) Get(name string) (data []byte, etag string, found bool) {
	if c == nil || name == "" {
		return nil, "", false
	}
	id := ident(name)
	c.mu.Lock()
	e := c.byID[id]
	if e != nil {
		c.order.MoveToFront(e)
	}
	c.mu.Unlock()
	if e == nil {
		return nil, "", false
	}
	c.reading.RLock()
	all, err := os.ReadFile(c.file(id))
	c.reading.RUnlock()
	// A disk can lose the end of a file in a power cut, and the sum finds that and anything else.
	if err == nil && len(all) >= tail {
		body, check := all[:len(all)-sha256.Size], all[len(all)-sha256.Size:]
		n := int(binary.LittleEndian.Uint32(body[len(body)-4:]))
		if want := sha256.Sum256(body); bytes.Equal(want[:], check) && n <= len(body)-4 {
			now := time.Now()
			// For the order after the next start. If it fails, the copy leaves a little early.
			_ = os.Chtimes(c.file(id), now, now)
			at := len(body) - 4 - n
			return body[:at:at], string(body[at : at+n]), true
		}
	}
	if system.Busy(err) {
		// A new one takes its place at this moment, and is not to go with it.
		return nil, "", false
	}
	// Broken or gone. The server has it still.
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := c.byID[id]; e != nil {
		c.drop(e)
	}
	return nil, "", false
}

// Has says whether something is kept under a name.
func (c *Copies) Has(name string) bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.byID[ident(name)] != nil
}

// Put keeps a part, if it is still wanted when its turn comes and the disk keeps up. It says nothing
// when it cannot: the part is fetched again then.
func (c *Copies) Put(name, etag string, data []byte, wanted func() bool) {
	c.put(name, etag, data, wanted, false)
}

// Replace is Put for what can change under its name, and says whether it is on the disk now. What is wanted no more goes
// with Drop, after wanted says so.
func (c *Copies) Replace(name, etag string, data []byte, wanted func() bool) bool {
	return c.put(name, etag, data, wanted, true)
}

// Drop deletes what is kept under a name.
func (c *Copies) Drop(name string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := c.byID[ident(name)]; e != nil {
		c.drop(e)
	}
}

// ident is the name of the file for a part.
func ident(name string) string {
	sum := sha256.Sum256([]byte(name))
	return hex.EncodeToString(sum[:])
}

// turn gets a place among those who write. Who can wait does so for a moment.
func (c *Copies) turn(wait bool) bool {
	select {
	case c.turns <- struct{}{}:
		return true
	default:
	}
	if !wait {
		return false
	}
	late := time.NewTimer(patience)
	defer late.Stop()
	select {
	case c.turns <- struct{}{}:
		return true
	case <-late.C:
		return false
	}
}

func (c *Copies) put(name, etag string, data []byte, wanted func() bool, replace bool) bool {
	if c == nil || name == "" {
		return false
	}
	if !c.turn(replace) {
		return false
	}
	defer func() { <-c.turns }()
	c.writing.RLock()
	defer c.writing.RUnlock()
	if !wanted() {
		return false
	}
	id := ident(name)
	size := int64(len(data) + len(etag) + tail)
	c.mu.Lock()
	skip := !replace && c.byID[id] != nil || size > c.limit
	c.mu.Unlock()
	if skip {
		return false
	}
	end := binary.LittleEndian.AppendUint32([]byte(etag), uint32(len(etag)))
	check := sha256.New()
	check.Write(data)
	check.Write(end)
	if err := c.write(id, data, check.Sum(end), replace); err != nil {
		// On a full disk half of the copies leave, so that they are never what keeps other programs from
		// saving. Anything else is no reason to lose them.
		if system.Full(err) {
			has, _ := c.Size()
			c.shrink(has / 2)
		}
		return false
	}
	c.mu.Lock()
	if e := c.byID[id]; e == nil {
		c.byID[id] = c.order.PushFront(&copied{id, size})
		c.size += size
	} else {
		it := e.Value.(*copied)
		c.size += size - it.size
		it.size = size
		c.order.MoveToFront(e)
	}
	limit := c.limit
	c.mu.Unlock()
	if replace && !wanted() {
		// It was dropped while it was written.
		c.Drop(name)
		return false
	}
	c.shrink(limit)
	return true
}

// write makes the file in one step, so that nobody finds half of one.
func (c *Copies) write(id string, data, end []byte, replace bool) error {
	dir := filepath.Dir(c.file(id))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, unfinished+"*")
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		_, err = f.Write(end)
	}
	if err = errors.Join(err, f.Close()); err == nil {
		err = c.move(f.Name(), c.file(id), replace)
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}

// move gives a finished file its name.
func (c *Copies) move(from, to string, replace bool) error {
	alone := replace && runtime.GOOS == "windows"
	for until := time.Now().Add(patience); ; time.Sleep(10 * time.Millisecond) {
		if alone {
			c.reading.Lock()
		}
		err := os.Rename(from, to)
		if alone {
			c.reading.Unlock()
		}
		// Another program may have it for a moment, such as one that looks for viruses.
		if !system.Busy(err) || time.Now().After(until) {
			return err
		}
	}
}

// shrink deletes what was used longest ago until no more than most bytes are left. There can be very
// many, and whoever reads meanwhile waits for one of them at the most.
func (c *Copies) shrink(most int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for c.size > most && c.order.Len() > 0 {
		c.drop(c.order.Back())
		c.mu.Unlock()
		c.mu.Lock()
	}
}

// drop deletes one copy. mu is held.
func (c *Copies) drop(e *list.Element) {
	it := e.Value.(*copied)
	c.order.Remove(e)
	delete(c.byID, it.id)
	c.size -= it.size
	if system.Busy(os.Remove(c.file(it.id))) {
		// Whoever reads it now is done in a moment, and nobody waits for that here.
		go c.later(it.id)
	}
}

// later deletes the file of a copy that was busy, unless there is a new one under the same name by then.
func (c *Copies) later(id string) {
	for until := time.Now().Add(patience); time.Now().Before(until); {
		time.Sleep(10 * time.Millisecond)
		// Nobody writes now.
		c.writing.Lock()
		c.mu.Lock()
		again := c.byID[id] != nil
		c.mu.Unlock()
		busy := false
		if !again {
			busy = system.Busy(os.Remove(c.file(id)))
		}
		c.writing.Unlock()
		if !busy {
			return
		}
	}
}

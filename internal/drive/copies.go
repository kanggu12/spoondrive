package drive

import (
	"bytes"
	"container/list"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kanggu12/spoondrive/internal/system"
)

// Copies keeps parts of files on the disk, so that what was read once opens again without the
// server. All libraries share one. A nil Copies keeps nothing.
//
// When there is no more room, those that were read only once leave first (S3-FIFO, Yang and others, SOSP 2023):
// new ones wait in line, and at its end stay only those that were read again meanwhile. A program that goes
// through a whole library then pushes out what it brought itself, and not what people open every day. What
// comes back soon after it left stays too.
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

	// mu guards the fields below.
	mu    sync.Mutex
	limit int64
	size  int64
	byID  map[string]*list.Element
	// firm is whether nothing leaves to make room. Somebody wants all that is in there.
	firm bool
	// fresh are those that came lately, and proven those that were read again. What came last is in front.
	// ofFresh is how many bytes the first have.
	fresh, proven *list.List
	ofFresh       int64
	// left are those that left the first line, by a number made from their names, and the oldest of them first.
	left   map[uint64]bool
	oldest []uint64
}

// remembered is how many that left are remembered.
const remembered = 20_000

// atOnce is how many copies may be on their way to the disk. Each holds its data in memory, and a disk
// that is slower than the network, such as a home folder on a server, would never catch up.
const atOnce = 8

// patience is how long a listing waits for its turn, which is small, and anything for a file that another program has.
const patience = 2 * time.Second

// unfinished starts the name of a copy that is being written.
const unfinished = ".new-"

// taken is what a file with that many bytes takes on most disks, which give it whole blocks of 4 KB. Listings and sums are far smaller than
// that, and there are thousands of them.
func taken(bytes int64) int64 { return (bytes + 4095) / 4096 * 4096 }

// copied is one part on the disk. size is the room that it takes there.
type copied struct {
	id   string
	size int64
	// used is how often it was read again, up to 3, and proven whether it is among those that stay.
	used   uint8
	proven bool
}

// The time of a file says when it came or was read again, and its last digits how often that was. A disk that
// keeps no such digits loses only that.
const (
	digits      = time.Millisecond
	oursFrom    = 420_000
	oursForUse  = 100
	oursForStay = 1000
)

// stamp is the time that the file of a copy gets.
func (o *copied) stamp(now time.Time) time.Time {
	n := oursFrom + int(o.used)*oursForUse
	if o.proven {
		n += oursForStay
	}
	return now.Truncate(digits).Add(time.Duration(n))
}

// stamped reads what the time of a file says.
func (o *copied) stamped(t time.Time) {
	n := t.Nanosecond()%int(digits) - oursFrom
	if used := n % oursForStay / oursForUse; n >= 0 && n < 2*oursForStay && n%oursForUse == 0 && used <= 3 {
		o.used, o.proven = uint8(used), n >= oursForStay
	}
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
	c := &Copies{dir: dir, limit: limit, turns: make(chan struct{}, atOnce), byID: map[string]*list.Element{}, fresh: list.New(), proven: list.New(), left: map[uint64]bool{}}
	type old struct {
		copied
		at time.Time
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
					one := old{copied{id: e.Name(), size: taken(i.Size())}, i.ModTime()}
					one.stamped(one.at)
					some = append(some, one)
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
	slices.SortFunc(have, func(a, b old) int { return a.at.Compare(b.at) })
	for _, o := range have {
		c.add(&o.copied)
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
	c.byID, c.size, c.ofFresh = map[string]*list.Element{}, 0, 0
	c.fresh.Init()
	c.proven.Init()
	clear(c.left)
	c.oldest = nil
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
	var now time.Time
	if e != nil {
		now = c.again(e)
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
			// For the time after the next start. If it fails, the copy leaves a little early.
			if !now.IsZero() {
				_ = os.Chtimes(c.file(id), now, now)
			}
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

// again notes that a copy was used again, and returns the new time for its file if it says something new. mu is held.
func (c *Copies) again(e *list.Element) time.Time {
	it := e.Value.(*copied)
	if it.used == 3 {
		return time.Time{}
	}
	it.used++
	return it.stamp(time.Now())
}

// add takes up a copy. mu is held, or nobody else is there yet.
func (c *Copies) add(it *copied) {
	c.size += it.size
	if it.proven {
		c.byID[it.id] = c.proven.PushFront(it)
		return
	}
	c.byID[it.id] = c.fresh.PushFront(it)
	c.ofFresh += it.size
}

// number stands for a copy that left. Two in 20,000 with the same one are rare, and do no harm.
func number(id string) uint64 {
	n, _ := strconv.ParseUint(id[:16], 16, 64)
	return n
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

// Whole is Has for something with so many bytes, and says no when the file is too short for that. A computer that goes off can leave such a file.
func (c *Copies) Whole(name string, bytes int64) bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.byID[ident(name)]
	return e != nil && e.Value.(*copied).size >= taken(bytes+tail)
}

// Put keeps a part, if it is still wanted when its turn comes and the disk keeps up. It says nothing
// when it cannot: the part is fetched again then.
func (c *Copies) Put(name, etag string, data []byte, wanted func() bool) {
	c.put(name, etag, data, wanted, false, false)
}

// Replace is Put for what can change under its name, and says whether it is on the disk now. What is wanted no more goes
// with Drop, after wanted says so.
func (c *Copies) Replace(name, etag string, data []byte, wanted func() bool) bool {
	return c.put(name, etag, data, wanted, true, false)
}

// Firm is Replace for what nobody fetches again once it is here. It stays there when the computer goes off in the next moment: a name can reach the disk
// before the contents, and the file would then seem to be there. That takes the disk some milliseconds, so a listing does without.
func (c *Copies) Firm(name, etag string, data []byte, wanted func() bool) bool {
	return c.put(name, etag, data, wanted, true, true)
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

// Only deletes all that nobody wants any more. wanted gets the name of the file for a part, as ident makes it.
func (c *Copies) Only(wanted func(id string) bool) {
	c.mu.Lock()
	all := slices.Collect(maps.Keys(c.byID))
	c.mu.Unlock()
	for _, id := range all {
		if wanted(id) {
			continue
		}
		// One at a time, so that whoever reads meanwhile does not wait for all of them.
		c.mu.Lock()
		if e := c.byID[id]; e != nil {
			c.drop(e)
		}
		c.mu.Unlock()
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

func (c *Copies) put(name, etag string, data []byte, wanted func() bool, replace, firm bool) bool {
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
	size := taken(int64(len(data) + len(etag) + tail))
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
	if err := c.write(id, data, check.Sum(end), replace, firm); err != nil {
		// On a full disk half of the copies leave, so that they are never what keeps other programs from
		// saving. Anything else is no reason to lose them.
		if system.Full(err) {
			has, _ := c.Size()
			c.shrink(has / 2)
		}
		return false
	}
	c.mu.Lock()
	var stamp time.Time
	if e := c.byID[id]; e == nil {
		// It was here not long ago, and somebody wants it again.
		it := &copied{id: id, size: size, proven: c.left[number(id)]}
		c.add(it)
		if stamp = it.stamp(time.Now()); it.proven {
			delete(c.left, number(id))
		}
	} else {
		it := e.Value.(*copied)
		c.size += size - it.size
		if !it.proven {
			c.ofFresh += size - it.size
		}
		it.size = size
		// What is written again and again is in use, such as the listing of a folder.
		stamp = c.again(e)
	}
	limit := c.limit
	c.mu.Unlock()
	if !stamp.IsZero() {
		_ = os.Chtimes(c.file(id), stamp, stamp)
	}
	if replace && !wanted() {
		// It was dropped while it was written.
		c.Drop(name)
		return false
	}
	c.shrink(limit)
	return true
}

// write makes the file in one step, so that nobody finds half of one.
func (c *Copies) write(id string, data, end []byte, replace, firm bool) error {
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
	if err == nil && firm {
		err = f.Sync()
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

// shrink deletes copies until no more than most bytes are left. There can be very many, and whoever reads
// meanwhile waits for one of them at the most.
func (c *Copies) shrink(most int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for c.size > most && len(c.byID) > 0 && !c.firm {
		// The line of the new ones is short: a tenth. It is longer only while the others leave room. The newest
		// one stays, also where it is more than that by itself.
		if e := c.fresh.Back(); e != nil && (c.ofFresh >= most/10 && c.fresh.Len() > 1 || c.proven.Len() == 0) {
			it := e.Value.(*copied)
			if it.used == 0 {
				c.leave(it.id)
				c.drop(e)
			} else {
				c.fresh.Remove(e)
				c.ofFresh -= it.size
				it.used, it.proven = 0, true
				c.byID[it.id] = c.proven.PushFront(it)
				now := it.stamp(time.Now())
				_ = os.Chtimes(c.file(it.id), now, now)
			}
		} else if e := c.proven.Back(); e.Value.(*copied).used > 0 {
			// Once more around, for each time that it was read.
			e.Value.(*copied).used--
			c.proven.MoveToFront(e)
		} else {
			c.drop(e)
		}
		c.mu.Unlock()
		c.mu.Lock()
	}
}

// leave remembers a copy that leaves the first line. mu is held.
func (c *Copies) leave(id string) {
	n := number(id)
	if c.left[n] {
		return
	}
	c.left[n] = true
	c.oldest = append(c.oldest, n)
	if len(c.oldest) > remembered {
		delete(c.left, c.oldest[0])
		c.oldest = c.oldest[1:]
	}
}

// drop deletes one copy. mu is held.
func (c *Copies) drop(e *list.Element) {
	it := e.Value.(*copied)
	if it.proven {
		c.proven.Remove(e)
	} else {
		c.fresh.Remove(e)
		c.ofFresh -= it.size
	}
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

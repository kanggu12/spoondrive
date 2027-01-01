package drive

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// shredder is the part of a cabinet that deletes and moves.
type shredder struct {
	deleting []string
	// bin is what was deleted, in that order.
	bin []*binned
	// numbers are those of the folders that somebody asked about.
	numbers map[string]string
	// wheres is how often somebody asked where something is.
	wheres int
	// unseen are files that this person does not see.
	unseen map[string]bool
	// on is how many of these requests are on their way.
	on int
	// delays returns how much later something is done of which nobody hears, or 0.
	delays func(what, p string) time.Duration
	// asked are the requests that delete, move or restore, also those that came to nothing.
	asked []string
	// slowCount is how often a folder that is empty is said to have something in it.
	slowCount int
	// threw are the numbers that were named again after a restart.
	threw map[string]string
}

type binned struct {
	number, path string
	file         *paper
	back         bool
}

func (c *cabinet) AllowDeleting(folders []string) { c.with(func() { c.deleting = folders }) }

// number is what a folder keeps. mu is held.
func (c *cabinet) number(p string) string {
	if c.numbers == nil {
		c.numbers = map[string]string{}
	}
	if c.numbers[p] == "" {
		c.last++
		c.numbers[p] = "f" + strconv.Itoa(c.last)
	}
	return c.numbers[p]
}

// tag is what a listing says of a folder. mu is held.
func (c *cabinet) tag(p string) string { return `"{` + c.number(p) + `},1"` }

// Whereabouts finds what has a number.
func (c *cabinet) Whereabouts(_ context.Context, id string, folder bool) (string, error) {
	if err := c.trouble("where", id); err != nil {
		return "", err
	}
	c.meets("where", id)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.wheres++
	if folder {
		for p, n := range c.numbers {
			if n == id && c.folders[p] {
				return p, nil
			}
		}
		return "", ErrNotFound
	}
	for p, f := range c.files {
		if strconv.Itoa(f.id) == id {
			return p, nil
		}
	}
	return "", ErrNotFound
}

// carry is what somebody else does: a file or a folder gets another name, or goes into another folder.
func (c *cabinet) carry(from, to string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if f := c.files[from]; f != nil {
		delete(c.files, from)
		if parent(from) != parent(to) {
			f.version++
		}
		c.files[to] = f
		return
	}
	c.relabel(from, to)
}

// relabel gives a folder and all that is in it other paths. mu is held.
func (c *cabinet) relabel(from, to string) {
	id := c.number(from)
	for p, f := range maps.Clone(c.files) {
		if below(from, p) {
			delete(c.files, p)
			c.files[to+p[len(from):]] = f
		}
	}
	for p := range maps.Clone(c.folders) {
		if below(from, p) {
			delete(c.folders, p)
			c.folders[to+p[len(from):]] = true
		}
	}
	for p, n := range maps.Clone(c.numbers) {
		if below(from, p) {
			delete(c.numbers, p)
			c.numbers[to+p[len(from):]] = n
		}
	}
	c.numbers[to] = id
}

// discard is what somebody else does: a folder goes into the recycle bin with all that is in it.
func (c *cabinet) discard(p string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	maps.DeleteFunc(c.files, func(at string, _ *paper) bool { return below(p, at) })
	maps.DeleteFunc(c.folders, func(at string, _ bool) bool { return below(p, at) })
	maps.DeleteFunc(c.numbers, func(at, _ string) bool { return below(p, at) })
}

// spelled finds a name in any case. mu is held.
func (c *cabinet) spelled(p string) string {
	for at := range c.files {
		if strings.EqualFold(at, p) {
			return at
		}
	}
	for at := range c.folders {
		if strings.EqualFold(at, p) {
			return at
		}
	}
	return p
}

func (c *cabinet) Facts(_ context.Context, p string, folder bool) (Facts, error) {
	if err := c.trouble("facts", p); err != nil {
		return Facts{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	p = c.spelled(p)
	if folder {
		if !c.folders[p] {
			return Facts{}, ErrNotFound
		}
		return Facts{ID: c.number(p), Name: path.Base(p)}, nil
	}
	f := c.files[p]
	if f == nil {
		return Facts{}, ErrNotFound
	}
	return Facts{ID: strconv.Itoa(f.id), Name: path.Base(p), Tag: f.etag(), Label: fmt.Sprint(len(f.older)+1, ".0"), Size: int64(len(f.data))}, nil
}

func (c *cabinet) ItemCount(_ context.Context, p string) (n int, id string, err error) {
	if err := c.trouble("count", p); err != nil {
		return 0, "", err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.folders[p] {
		return 0, "", ErrNotFound
	}
	if n = c.inside(p); n == 0 && c.slowCount > 0 {
		c.slowCount--
		n = 1
	}
	return n, c.number(p), nil
}

// inside counts what is in a folder. mu is held.
func (c *cabinet) inside(p string) (n int) {
	for at := range c.files {
		if parent(at) == p {
			n++
		}
	}
	for at := range c.folders {
		if at != "" && parent(at) == p {
			n++
		}
	}
	return n
}

// does is what all requests that delete or move have in common. do returns what comes of it, and is called with the lock.
func (c *cabinet) does(what, p string, folders []string, do func() error) error {
	if !Inside(folders, p) {
		panic(what + " outside: " + p)
	}
	c.with(func() { c.on++ })
	defer c.with(func() { c.on-- })
	c.takes()
	c.with(func() { c.asked = append(c.asked, what+" "+p) })
	if err := c.trouble(what, p); err != nil {
		return err
	}
	c.meets(what, p)
	c.mu.Lock()
	delays := c.delays
	c.mu.Unlock()
	if delays != nil {
		if by := delays(what, p); by > 0 {
			time.AfterFunc(by, func() { c.with(func() { _ = do() }) })
			return ErrUnsure
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := do(); err != nil {
		return err
	}
	c.done = append(c.done, what+" "+p)
	if c.lose != nil && c.lose(what, p) {
		return ErrUnsure
	}
	return nil
}

func (c *cabinet) Recycle(ctx context.Context, p, etag string) (bin string, err error) {
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	err = c.does("recycle", p, c.deleting, func() error {
		f := c.files[p]
		switch {
		case f == nil:
			return ErrNotFound
		case f.etag() != etag:
			return ErrConflict
		}
		bin = fmt.Sprint("bin", len(c.bin))
		c.bin = append(c.bin, &binned{number: bin, path: p, file: f})
		delete(c.files, p)
		return nil
	})
	return bin, err
}

func (c *cabinet) RecycleFolder(_ context.Context, p string) (bin string, err error) {
	err = c.does("recycle folder", p, c.deleting, func() error {
		switch {
		case !c.folders[p]:
			return ErrNotFound
		case c.inside(p) > 0:
			return ErrNotEmpty
		}
		bin = fmt.Sprint("bin", len(c.bin))
		c.bin = append(c.bin, &binned{number: bin, path: p})
		delete(c.folders, p)
		delete(c.numbers, p)
		return nil
	})
	return bin, err
}

func (c *cabinet) Threw(bin, p string) {
	c.with(func() {
		if c.threw == nil {
			c.threw = map[string]string{}
		}
		c.threw[bin] = p
	})
}

func (c *cabinet) Restore(_ context.Context, bin string) error {
	return c.does("restore", "open/x", []string{"open"}, func() error {
		for _, b := range c.bin {
			if b.number != bin || b.back {
				continue
			}
			if c.files[c.spelled(b.path)] != nil {
				return ErrExists
			}
			b.back = true
			b.file.version++
			c.files[b.path] = b.file
			// The server makes a folder anew when it is not there any more.
			for up := parent(b.path); up != ""; up = parent(up) {
				c.folders[up] = true
			}
			return nil
		}
		return ErrNotFound
	})
}

func (c *cabinet) MoveFile(_ context.Context, from, to string) error {
	if !Inside(c.open, to) {
		panic("move outside: " + to)
	}
	return c.does("move", from, c.deleting, func() error {
		f := c.files[from]
		switch at := c.spelled(to); {
		case f == nil:
			return ErrNotFound
		case at != from && (c.files[at] != nil || c.folders[at]):
			return ErrExists
		case !c.folders[parent(to)]:
			return ErrNotFound
		}
		delete(c.files, from)
		if parent(from) != parent(to) {
			f.version++
			f.modified = time.Now().UTC().Truncate(time.Second)
		}
		c.files[to] = f
		return nil
	})
}

func (c *cabinet) MoveFolder(_ context.Context, from, to string) error {
	if !Inside(c.open, to) {
		panic("move outside: " + to)
	}
	return c.does("move folder", from, c.deleting, func() error {
		switch at := c.spelled(to); {
		case !c.folders[from]:
			return ErrNotFound
		case at != from && (c.files[at] != nil || c.folders[at]):
			return ErrExists
		case !c.folders[parent(to)]:
			return ErrNotFound
		}
		c.relabel(from, to)
		return nil
	})
}

// thrown is what is in the recycle bin, with what was in it.
func (c *cabinet) thrown() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	all := []string{}
	for _, b := range c.bin {
		switch {
		case b.back:
		case b.file == nil:
			all = append(all, b.path+"/")
		default:
			all = append(all, b.path+": "+string(b.file.data))
		}
	}
	return all
}

// requests are those that wanted to delete, move or restore since the last time.
func (c *cabinet) requests() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	was := c.asked
	c.asked = nil
	return was
}

// counter is a brake that says no after a number of files.
type counter struct {
	mu          sync.Mutex
	taken, most int
}

func (n *counter) Take(string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.taken >= cmp.Or(n.most, 1000) {
		return ErrBraked
	}
	n.taken++
	return nil
}

func (n *counter) Give() {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.taken--
}

func (n *counter) count() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.taken
}

// bench is a drive on which something can be deleted too.
func bench(t *testing.T, c *cabinet, dir string) (*Drive, *counter) {
	t.Helper()
	return benchFor(t, c, dir, nil)
}

// benchFor is bench for a test that hears of the trouble. What the last start has left can lead to some at once.
func benchFor(t *testing.T, c *cabinet, dir string, hears func(Trouble)) (*Drive, *counter) {
	t.Helper()
	d, n := New(c, NewMemory(1<<20), nil, "x"), &counter{}
	d.Brake, d.Trouble = n, hears
	if err := d.Allow([]string{"open"}, dir, t.Logf); err != nil {
		t.Fatal(err)
	}
	d.AllowDeleting([]string{"open"})
	inView(t, d)
	return d, n
}

// looks has a drive know what is in the open folder now.
func looks(t *testing.T, d *Drive) {
	t.Helper()
	time.Sleep(fresh)
	d.names(t, "open")
	time.Sleep(time.Second)
	// The first one was the old listing, and this is the one that came after it.
	d.names(t, "open")
}

// cannot expects that a file is neither deleted nor lost, for a reason.
func cannot(t *testing.T, what string, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Errorf("%s: %v, want %v", what, err, want)
	}
}

func TestDeletedFilesGoIntoTheBin(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		c.folders["open/in"] = true
		c.save("open/in/Deep.txt", "deep")
		d, n := bench(t, c, t.TempDir())
		f, err := d.Open(t.Context(), "open/Plan.txt")
		if err != nil {
			t.Fatal(err)
		}
		began := time.Now()
		d.delete(t, "open/Plan.txt")
		if took := time.Since(began); took > time.Second {
			t.Errorf("it took %v", took)
		}
		expect(t, "the folder", d.names(t, "open"), []string{"in/"})
		expect(t, "the server", c.names(), []string{"in/", "in/Deep.txt"})
		expect(t, "the bin", c.thrown(), []string{"open/Plan.txt: the old plan"})
		expect(t, "the brake", n.count(), 1)
		cannot(t, "once more", d.Remove(t.Context(), "open/Plan.txt", nil), ErrNotFound)

		// What a program writes to a file that is gone goes nowhere, as on any disk.
		if _, err := f.WriteAt(t.Context(), []byte("lost"), 0); err != nil {
			// All of it would have to come from the server first.
			cannot(t, "writing to it", err, ErrNotFound)
		}
		shut(t, f)
		time.Sleep(time.Hour)
		expect(t, "the server an hour later", c.names(), []string{"in/", "in/Deep.txt"})

		cannot(t, "a folder with a file", d.Remove(t.Context(), "open/in", nil), ErrNotEmpty)
		d.delete(t, "open/in/Deep.txt")
		d.delete(t, "open/in")
		expect(t, "the folder", d.names(t, "open"), []string{})
		expect(t, "the bin", c.thrown(), []string{"open/Plan.txt: the old plan", "open/in/Deep.txt: deep", "open/in/"})
		expect(t, "requests", c.requests(), []string{"recycle open/Plan.txt", "recycle open/in/Deep.txt", "recycle folder open/in"})

		// The names are free again.
		if _, err := d.Mkdir(t.Context(), "open/in"); err != nil {
			t.Error(err)
		}
		d.make(t, "open/in/Deep.txt", "new")
		time.Sleep(time.Minute)
		expect(t, "the server", c.has("open/in/Deep.txt"), "new")
		expect(t, "the folder", d.names(t, "open/in"), []string{"Deep.txt"})
		finish(t, d)
	})
}

// TestDeletingWhereItIsNotAllowed asks for all that must not go, and nothing may even be sent.
func TestDeletingWhereItIsNotAllowed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		for _, p := range []string{"open/a", "open/a/b", "open/only", "openly"} {
			c.folders[p] = true
			c.save(p+"/x", "x")
		}
		d, _ := bench(t, c, t.TempDir())
		if err := d.Allow([]string{"open", "open/a/b"}, "", t.Logf); err != nil {
			t.Fatal(err)
		}
		d.AllowDeleting([]string{"open/a", "open/a/b", "openly", "shut"})
		d.Elsewhere = func(p string) string {
			if p == "open/a/x" {
				return "Finance/Plans/x"
			}
			return ""
		}
		for p, want := range map[string]error{"open/only/x": ErrStays, "open/a": ErrStays, "open/a/b": ErrStays, "openly/x": ErrClosed, "shut/Theirs.txt": ErrClosed,
			"open": ErrClosed, "": ErrClosed, "open/a/x": ErrStays} {
			cannot(t, p, d.Remove(t.Context(), p, nil), want)
			cannot(t, "asking for "+p, asked(d.MayRemove(t.Context(), p)), want)
		}
		if _, err := d.MayRemove(t.Context(), "open/a/b/x"); err != nil {
			t.Error(err)
		}
		expect(t, "requests", len(c.requests()), 0)
		// Without a brake there is nobody who counts.
		d.Brake = nil
		cannot(t, "without a brake", d.Remove(t.Context(), "open/a/b/x", nil), ErrBraked)
		d.Brake = &counter{most: 1}
		d.delete(t, "open/a/b/x")
		c.save("open/a/b/y", "y")
		c.with(func() { c.folders["open/a/b/z"] = true })
		time.Sleep(time.Minute)
		d.names(t, "open/a/b")
		time.Sleep(time.Second)
		d.names(t, "open/a/b")
		cannot(t, "after the brake", d.Remove(t.Context(), "open/a/b/y", nil), ErrBraked)
		cannot(t, "a folder after the brake", d.Remove(t.Context(), "open/a/b/z", nil), ErrBraked)
		expect(t, "requests", c.requests(), []string{"recycle open/a/b/x"})
		finish(t, d)
	})
}

// TestOnlyTheVersionThatWasSeen has somebody else save the file at each moment before it is gone.
func TestOnlyTheVersionThatWasSeen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		d, _ := bench(t, c, t.TempDir())
		ctx := t.Context()
		seen, err := d.Lookup(ctx, "open/Plan.txt")
		if err != nil {
			t.Fatal(err)
		}
		// After it was listed, and nobody here knows that yet.
		time.Sleep(2 * time.Second)
		c.save("open/Plan.txt", "the second plan")
		cannot(t, "an old listing", d.Remove(ctx, "open/Plan.txt", nil), ErrBusy)
		expect(t, "the server", c.has("open/Plan.txt"), "the second plan")
		// The listing that came with the question has the new one, and nobody has seen that.
		cannot(t, "the version of before", d.Remove(ctx, "open/Plan.txt", &seen), ErrBusy)
		looks(t, d)
		c.save("open/Plan.txt", "the third plan")
		time.Sleep(11 * time.Minute)
		cannot(t, "one that has just appeared", d.Remove(ctx, "open/Plan.txt", nil), ErrBusy)
		expect(t, "the bin", c.thrown(), []string{})
		// A moment later it is what a person can have seen.
		time.Sleep(justNow)
		d.delete(t, "open/Plan.txt")
		expect(t, "the bin", c.thrown(), []string{"open/Plan.txt: the third plan"})

		// The server has given it another tag, and that is all.
		c.save("open/Photo.jpg", "a photo")
		looks(t, d)
		c.touch("open/Photo.jpg")
		d.delete(t, "open/Photo.jpg")
		// The same for one from here, which has another time on the server.
		d.make(t, "open/Mine.jpg", "my photo")
		time.Sleep(20 * time.Second)
		c.touch("open/Mine.jpg")
		d.delete(t, "open/Mine.jpg")
		d.make(t, "open/Mine.jpg", "my second photo")
		time.Sleep(20 * time.Second)
		c.touch("open/Mine.jpg")
		time.Sleep(12 * time.Minute)
		d.delete(t, "open/Mine.jpg")
		expect(t, "the bin", c.thrown()[1:], []string{"open/Photo.jpg: a photo", "open/Mine.jpg: my photo", "open/Mine.jpg: my second photo"})

		// One from here is known by the time of this computer, until a listing has that of the server.
		d.make(t, "open/Mine.jpg", "my third photo")
		time.Sleep(12 * time.Minute)
		d.delete(t, "open/Mine.jpg")

		// One from here that somebody else has saved since.
		d.make(t, "open/Mine.txt", "mine")
		time.Sleep(20 * time.Second)
		c.save("open/Mine.txt", "of a colleague")
		cannot(t, "what a colleague saved", d.Remove(ctx, "open/Mine.txt", nil), ErrBusy)
		expect(t, "the server", c.has("open/Mine.txt"), "of a colleague")
		// Another file with the same size and time has the name.
		c.save("open/Twin.txt", "1234")
		looks(t, d)
		c.with(func() {
			was := c.files["open/Twin.txt"]
			c.last++
			c.files["open/Twin.txt"] = &paper{data: []byte("5678"), id: c.last, version: was.version, modified: was.modified}
		})
		cannot(t, "a twin", d.Remove(ctx, "open/Twin.txt", nil), ErrBusy)
		expect(t, "the server", c.has("open/Twin.txt"), "5678")
		finish(t, d)
	})
}

// TestListingsWithoutTags are those out of an index. The tag is asked for, and has to be that of what was shown.
func TestListingsWithoutTags(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		c.save("open/Other.txt", "other")
		d, _ := bench(t, c, t.TempDir())
		d.names(t, "open")
		bare := func(name string) {
			d.mu.Lock()
			defer d.mu.Unlock()
			f := d.folders["open"]
			e := f.byName[name]
			e.ETag = ""
			f.byName[name] = e
		}
		bare("Plan.txt")
		d.delete(t, "open/Plan.txt")
		expect(t, "the bin", c.thrown(), []string{"open/Plan.txt: the old plan"})
		bare("Other.txt")
		time.Sleep(2 * time.Second)
		c.save("open/Other.txt", "newer")
		cannot(t, "a newer one", d.Remove(t.Context(), "open/Other.txt", nil), ErrBusy)
		expect(t, "requests", c.requests(), []string{"recycle open/Plan.txt"})
		finish(t, d)
	})
}

// TestWhatWasSavedHereGoesFirst deletes files whose last version the server does not have.
func TestWhatWasSavedHereGoesFirst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		d, _ := bench(t, c, t.TempDir())
		ctx := t.Context()
		d.over(t, "open/Plan.txt", "the new plan")
		began := time.Now()
		d.delete(t, "open/Plan.txt")
		if took := time.Since(began); took > time.Second {
			t.Errorf("it took %v", took)
		}
		expect(t, "the bin", c.thrown(), []string{"open/Plan.txt: the new plan"})

		// Somebody else saved it too: both versions stay, and none of them is what the program meant.
		c.save("open/Two.txt", "one")
		looks(t, d)
		d.over(t, "open/Two.txt", "from here")
		c.save("open/Two.txt", "of a colleague")
		cannot(t, "two versions", d.Remove(ctx, "open/Two.txt", nil), ErrBusy)
		time.Sleep(time.Minute)
		expect(t, "the server", c.has("open/Two.txt"), "of a colleague")
		all := c.names()
		if len(all) != 2 || !strings.HasPrefix(all[0], "Two (conflict") || c.has("open/"+all[0]) != "from here" {
			t.Errorf("on the server: %q", all)
		}

		// A program is not done with it.
		c.save("open/Open.txt", "whole")
		looks(t, d)
		time.Sleep(justNow)
		f, err := d.Open(ctx, "open/Open.txt")
		if err != nil {
			t.Fatal(err)
		}
		put(t, f, "half")
		cannot(t, "half a file", d.Remove(ctx, "open/Open.txt", nil), ErrBusy)
		shut(t, f)

		// The server is away. The answer is there soon, and nothing is lost.
		c.with(func() { c.fail = func(string, string) error { return ErrOffline } })
		began = time.Now()
		cannot(t, "without a server", d.Remove(ctx, "open/Open.txt", nil), ErrBusy)
		if took := time.Since(began); took > 5*time.Second {
			t.Errorf("the answer took %v", took)
		}
		c.with(func() { c.fail = nil })
		d.Retry()
		time.Sleep(time.Minute)
		expect(t, "the server", c.has("open/Open.txt"), "halfe")
		expect(t, "requests", c.requests(), []string{"recycle open/Plan.txt"})
		finish(t, d)
	})
}

// TestSavedWhileItIsDeleted has a program write to the file between the request and its answer. That may be nowhere else.
func TestSavedWhileItIsDeleted(t *testing.T) {
	for _, had := range []bool{false, true} {
		for _, ends := range []bool{false, true} {
			t.Run(fmt.Sprintf("saved before %v, closed in time %v", had, ends), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					c := newCabinet()
					d, _ := bench(t, c, t.TempDir())
					if had {
						d.over(t, "open/Plan.txt", "from here")
						time.Sleep(10 * time.Second)
					}
					f, err := d.Open(t.Context(), "open/Plan.txt")
					if err != nil {
						t.Fatal(err)
					}
					buf := make([]byte, 100)
					f.ReadAt(t.Context(), buf, 0)
					c.with(func() { c.slow = 2 * time.Second })
					done := make(chan error)
					go func() { done <- d.Remove(t.Context(), "open/Plan.txt", nil) }()
					time.Sleep(time.Second)
					if err := f.Truncate(t.Context(), 0); err != nil {
						t.Fatal(err)
					}
					put(t, f, "saved meanwhile")
					if ends {
						shut(t, f)
					}
					if err := <-done; err != nil {
						t.Error(err)
					}
					if !ends {
						shut(t, f)
					}
					expect(t, "here", d.has(t, "open/Plan.txt"), "saved meanwhile")
					time.Sleep(time.Minute)
					expect(t, "the server", c.has("open/Plan.txt"), "saved meanwhile")
					expect(t, "how much is in the bin", len(c.thrown()), 1)
					finish(t, d)
				})
			})
		}
	}
}

// TestCopiesArriveFirst is mv to another library, zip -m and the like: the original must not go while what was made of it can still
// be refused.
func TestCopiesArriveFirst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, other := newCabinet(), newCabinet()
		d, _ := bench(t, c, t.TempDir())
		into, _ := bench(t, other, t.TempDir())
		d.Others = func() []*Drive { return []*Drive{d, into} }
		const mv = saver
		by := func(program int) context.Context { return By(t.Context(), program) }
		make := func(d *Drive, p, data string, program int) {
			f, err := d.Create(by(program), p, true)
			if err != nil {
				t.Fatal(err)
			}
			put(t, f, data)
			shut(t, f)
		}
		fails := func(with error) { other.with(func() { other.fail = func(string, string) error { return with } }) }

		c.save("open/a.txt", "a")
		c.save("open/b.txt", "b")
		c.save("open/c.txt", "c")
		c.save("open/d.txt", "d")
		looks(t, d)
		make(into, "open/a.txt", "a", mv)
		if err := d.Remove(by(mv), "open/a.txt", nil); err != nil {
			t.Error(err)
		}
		expect(t, "the copy, before anything else", other.has("open/a.txt"), "a")

		fails(ErrFull)
		make(into, "open/renamed.txt", "b", mv)
		cannot(t, "the copy was refused", d.Remove(by(mv), "open/b.txt", nil), ErrBusy)
		// Somebody else has nothing to do with that.
		if err := d.Remove(by(another), "open/c.txt", nil); err != nil {
			t.Error(err)
		}
		// A file manager can be the same program for days. After a minute only a copy with the same name counts.
		time.Sleep(2 * time.Minute)
		if err := d.Remove(by(mv), "open/b.txt", nil); err != nil {
			t.Error(err)
		}
		make(into, "open/d.txt", "d", another)
		time.Sleep(2 * time.Minute)
		cannot(t, "one with the same name", d.Remove(by(mv), "open/d.txt", nil), ErrBusy)
		cannot(t, "and nobody knows whose", d.Remove(t.Context(), "open/d.txt", nil), ErrBusy)
		fails(nil)
		if err := d.Remove(t.Context(), "open/d.txt", nil); err != nil {
			t.Error(err)
		}
		expect(t, "the copy", other.has("open/d.txt"), "d")

		// A list of what is deleted is open the whole time.
		c.save("open/e.txt", "e")
		looks(t, d)
		list, err := d.Create(by(mv), "open/list.txt", true)
		if err != nil {
			t.Fatal(err)
		}
		put(t, list, "open/e.txt")
		if err := d.Remove(by(mv), "open/e.txt", nil); err != nil {
			t.Error(err)
		}
		shut(t, list)
		time.Sleep(time.Minute)
		finish(t, d)
		finish(t, into)
	})
}

// TestAnswersThatGetLost has each request break off in each way. It is never sent twice, and what is said afterwards is so.
func TestAnswersThatGetLost(t *testing.T) {
	for _, one := range []struct {
		name   string
		broken func(c *cabinet)
		want   error
		gone   bool
	}{
		{"it arrived", func(c *cabinet) { c.lose = func(string, string) bool { return true } }, nil, true},
		{"it did not arrive", func(c *cabinet) {
			c.fail = func(what, _ string) error {
				if strings.HasPrefix(what, "recycle") {
					return ErrUnsure
				}
				return nil
			}
		}, ErrUnsure, false},
		{"it arrives late", func(c *cabinet) { c.delays = func(string, string) time.Duration { return 40 * time.Second } }, ErrUnsure, true},
		{"nothing answers any more", func(c *cabinet) {
			c.lose = func(string, string) bool {
				c.fail = func(string, string) error { return ErrOffline }
				return true
			}
		}, ErrUnsure, true},
	} {
		for _, p := range []string{"open/Plan.txt", "open/empty"} {
			t.Run(one.name+", "+p, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					c := newCabinet()
					c.folders["open/empty"] = true
					d, _ := bench(t, c, t.TempDir())
					d.names(t, "open")
					one.broken(c)
					began := time.Now()
					if err := d.Remove(t.Context(), p, nil); !errors.Is(err, one.want) {
						t.Errorf("%v, want %v", err, one.want)
					}
					if took := time.Since(began); took > awaited+time.Second {
						t.Errorf("the answer took %v", took)
					}
					expect(t, "requests", len(c.requests()), 1)
					c.with(func() { c.fail, c.lose, c.delays = nil, nil, nil })
					time.Sleep(2 * time.Minute)
					there := slices.ContainsFunc(d.names(t, "open"), func(n string) bool { return strings.TrimSuffix(n, "/") == path.Base(p) })
					if there == one.gone {
						t.Errorf("in the folder: %q", d.names(t, "open"))
					}
					expect(t, "requests after that", len(c.requests()), 0)
					finish(t, d)
				})
			})
		}
	}
}

// TestWhoeverGivesUp stops waiting, or closes the folder, before the request goes out. Then it does not.
func TestWhoeverGivesUp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		d, _ := bench(t, c, t.TempDir())
		c.with(func() { c.slow = 10 * time.Second })
		d.over(t, "open/Plan.txt", "new")
		ctx, stop := context.WithTimeout(t.Context(), 3*time.Second)
		defer stop()
		cannot(t, "somebody gave up", d.Remove(ctx, "open/Plan.txt", nil), context.DeadlineExceeded)
		time.Sleep(time.Minute)
		d.over(t, "open/Plan.txt", "newer")
		done := make(chan error)
		go func() { done <- d.Remove(t.Context(), "open/Plan.txt", nil) }()
		time.Sleep(3 * time.Second)
		d.AllowDeleting(nil)
		cannot(t, "deleting was turned off", <-done, ErrStays)
		d.AllowDeleting([]string{"open"})
		d.over(t, "open/Plan.txt", "the newest")
		c.with(func() { c.slow = time.Minute })
		began := time.Now()
		cannot(t, "it takes too long", d.Remove(t.Context(), "open/Plan.txt", nil), ErrBusy)
		if took := time.Since(began); took > awaited+time.Second {
			t.Errorf("the answer took %v", took)
		}
		time.Sleep(5 * time.Minute)
		expect(t, "the server", c.has("open/Plan.txt"), "the newest")
		expect(t, "requests", len(c.requests()), 0)
		finish(t, d)
	})
}

// TestFoldersWithSomethingUnseen has a file in the folder that this person may not see.
func TestFoldersWithSomethingUnseen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		c.folders["open/in"] = true
		c.save("open/in/x", "x")
		d, _ := bench(t, c, t.TempDir())
		d.delete(t, "open/in/x")
		c.save("open/in/Salaries.txt", "secret")
		// It is in no listing, and this stands for that.
		c.unseen = map[string]bool{"open/in/Salaries.txt": true}
		cannot(t, "a folder that looks empty", d.Remove(t.Context(), "open/in", nil), ErrNotEmpty)
		expect(t, "requests", c.requests(), []string{"recycle open/in/x"})
		c.remove("open/in/Salaries.txt")
		// The server counts what was just deleted for a moment.
		time.Sleep(time.Minute)
		c.save("open/in/y", "y")
		time.Sleep(time.Minute)
		cannot(t, "a new one that no listing had", d.Remove(t.Context(), "open/in/y", nil), ErrBusy)
		expect(t, "the folder", d.names(t, "open/in"), []string{"y"})
		d.delete(t, "open/in/y")
		c.with(func() { c.slowCount = 2 })
		d.delete(t, "open/in")
		expect(t, "the folder", d.names(t, "open"), []string{"Plan.txt"})
		finish(t, d)
	})
}

// TestOldListingsDoNotBringItBack has a listing on its way while the file goes.
func TestOldListingsDoNotBringItBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		c.save("open/Other.txt", "other")
		d, _ := bench(t, c, t.TempDir())
		d.names(t, "open")
		time.Sleep(time.Minute)
		c.with(func() { c.late = 3 * time.Second })
		d.names(t, "open")
		d.delete(t, "open/Plan.txt")
		for range 10 {
			expect(t, "the folder", d.names(t, "open"), []string{"Other.txt"})
			time.Sleep(time.Second)
		}
		c.with(func() { c.late = 0 })
		// A listing from before that comes even later is no news either, and one from after it is.
		time.Sleep(buried)
		o := d.out.Load()
		o.mu.Lock()
		at := o.tombs["open/Plan.txt"].at
		expect(t, "in a listing from before", o.hidden("open/Plan.txt", Entry{Name: "Plan.txt"}, at.Add(-time.Second)), true)
		expect(t, "in a listing from after it", o.hidden("open/Plan.txt", Entry{Name: "Plan.txt"}, at.Add(time.Second)), false)
		o.mu.Unlock()
		// Somebody puts another one there, or brings it back.
		c.save("open/Plan.txt", "another")
		time.Sleep(time.Minute)
		d.names(t, "open")
		time.Sleep(time.Second)
		expect(t, "the folder", d.names(t, "open"), []string{"Other.txt", "Plan.txt"})
		finish(t, d)
	})
}

// TestNothingIsDeletedByItself restarts the drive, turns folders on and off, and has files come and go on the server.
func TestNothingIsDeletedByItself(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, dir := newCabinet(), t.TempDir()
		for i := range 3 {
			d, _ := bench(t, c, dir)
			fresh := fmt.Sprint("open/New ", i)
			d.names(t, "open")
			d.over(t, "open/Plan.txt", "new")
			d.make(t, fresh, "new")
			time.Sleep(10 * time.Second)
			c.remove(fresh)
			d.AllowDeleting(nil)
			if err := d.Allow(nil, "", t.Logf); err != nil {
				t.Fatal(err)
			}
			d.Close()
			d.Reopen()
			if err := d.Allow([]string{"open"}, "", t.Logf); err != nil {
				t.Fatal(err)
			}
			d.AllowDeleting([]string{"open"})
			// The folder looks as if all in it were gone.
			c.with(func() {
				c.fail = func(what, _ string) error {
					if what == "list" {
						return ErrNotFound
					}
					return nil
				}
			})
			time.Sleep(time.Minute)
			_, _ = d.List(t.Context(), "open")
			c.with(func() { c.fail = nil })
			d.Retry()
			time.Sleep(15 * time.Minute)
			finish(t, d)
		}
		expect(t, "requests", len(c.requests()), 0)
	})
}

// TestAFolderThatFillsMeanwhile has two programs delete an empty folder. The first one is refused, and until then a third program saves
// something in it.
func TestAFolderThatFillsMeanwhile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		c.folders["open/in"] = true
		d, _ := bench(t, c, t.TempDir())
		d.names(t, "open/in")
		c.with(func() {
			c.slow = 5 * time.Second
			c.fail = func(what, _ string) error {
				if what == "recycle folder" {
					return ErrDenied
				}
				return nil
			}
		})
		said := make(chan error, 2)
		for who := range 2 {
			go func() { said <- d.Remove(By(t.Context(), who+1), "open/in", nil) }()
			time.Sleep(time.Second)
		}
		d.make(t, "open/in/New.txt", "saved here")
		cannot(t, "the first one", <-said, ErrDenied)
		c.with(func() { c.fail = nil })
		cannot(t, "the second one", <-said, ErrNotEmpty)
		expect(t, "requests", len(c.requests()), 1)
		time.Sleep(time.Hour)
		expect(t, "the server", c.names(), []string{"Plan.txt", "in/", "in/New.txt"})
		finish(t, d)
	})
}

// TestTheBrakeCountsWhatWentAway has requests that come to nothing. Only those count that somebody can find in the recycle bin.
func TestTheBrakeCountsWhatWentAway(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		c.folders["open/in"], c.folders["shut/in"] = true, true
		d, n := bench(t, c, t.TempDir())
		if err := d.Allow([]string{"open", "shut"}, t.TempDir(), t.Logf); err != nil {
			t.Fatal(err)
		}
		for _, one := range []struct {
			why   error
			hears error
			count int
		}{{ErrDenied, ErrDenied, 0}, {ErrLocked, ErrBusy, 0}, {ErrSignedOut, ErrSignedOut, 0}, {ErrOffline, ErrOffline, 0}, {ErrRefused, ErrRefused, 0}, {ErrUnsure, ErrUnsure, 3}} {
			looks(t, d)
			c.with(func() {
				c.fail = func(what, _ string) error {
					if strings.HasPrefix(what, "recycle") || strings.HasPrefix(what, "move") {
						return one.why
					}
					return nil
				}
			})
			if err := d.Remove(t.Context(), "open/Plan.txt", nil); !errors.Is(err, one.hears) && !errors.Is(err, one.why) {
				t.Errorf("a file: %v, want %v", err, one.hears)
			}
			if err := d.Remove(t.Context(), "open/in", nil); err == nil {
				t.Error("a folder: it is gone")
			}
			// From there nobody can move it back, and so it counts too.
			if err := d.Rename(t.Context(), "open/Plan.txt", "shut/in/Plan.txt", true); err == nil {
				t.Error("a move: it is gone")
			}
			expect(t, one.why.Error(), n.count(), one.count)
			c.with(func() { c.fail = nil })
			time.Sleep(20 * time.Minute)
		}
		finish(t, d)
	})
}

// TestAFolderInThePlaceOfAFile has somebody put an empty folder where a program has seen a file a moment ago, and the other way round.
func TestAFolderInThePlaceOfAFile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		c.folders["open/in"] = true
		d, _ := bench(t, c, t.TempDir())
		looks(t, d)
		file, _ := d.Lookup(t.Context(), "open/Plan.txt")
		folder, _ := d.Lookup(t.Context(), "open/in")
		c.remove("open/Plan.txt")
		c.with(func() { delete(c.folders, "open/in"); c.folders["open/Plan.txt"] = true })
		c.save("open/in", "a file")
		looks(t, d)
		time.Sleep(time.Minute)
		cannot(t, "a folder", d.Remove(t.Context(), "open/Plan.txt", &file), ErrBusy)
		cannot(t, "a file", d.Remove(t.Context(), "open/in", &folder), ErrBusy)
		expect(t, "requests", len(c.requests()), 0)
		finish(t, d)
	})
}

// TestTheServerShowsItALittleLonger has listings that go on with a file for some seconds after it was deleted.
func TestTheServerShowsItALittleLonger(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		d, _ := bench(t, c, t.TempDir())
		looks(t, d)
		was := *c.files["open/Plan.txt"]
		d.delete(t, "open/Plan.txt")
		c.with(func() { c.files["open/Plan.txt"] = &was })
		for range 5 {
			time.Sleep(5 * time.Second)
			expect(t, "the folder", d.names(t, "open"), []string(nil))
			if _, err := d.Lookup(t.Context(), "open/Plan.txt"); !errors.Is(err, ErrNotFound) {
				t.Errorf("the file: %v", err)
			}
		}
		// When it stays, somebody has brought it back.
		time.Sleep(buried)
		looks(t, d)
		expect(t, "the folder", d.names(t, "open"), []string{"Plan.txt"})
		finish(t, d)
	})
}

// TestAnotherFileThanTheOneShown has a program delete a file that it saw. A colleague has deleted that, and somebody here has made another
// one with its name.
func TestAnotherFileThanTheOneShown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		d, _ := bench(t, c, t.TempDir())
		looks(t, d)
		shown, err := d.Lookup(t.Context(), "open/Plan.txt")
		if err != nil {
			t.Fatal(err)
		}
		c.remove("open/Plan.txt")
		looks(t, d)
		d.make(t, "open/Plan.txt", "another plan")
		time.Sleep(time.Minute)
		// With another tag, it is what the server has, and no longer what is saved here.
		c.touch("open/Plan.txt")
		time.Sleep(12 * time.Minute)
		looks(t, d)
		cannot(t, "the one that it saw", d.Remove(t.Context(), "open/Plan.txt", &shown), errNewer)
		expect(t, "requests", len(c.requests()), 0)
		d.delete(t, "open/Plan.txt")
		expect(t, "the server", c.names(), []string(nil))
		finish(t, d)
	})
}

// TestAskingAboutAFolder is what Windows does before it deletes one. A folder with something in it stays, and nobody hears of a request.
func TestAskingAboutAFolder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		c.folders["open/empty"] = true
		c.save("open/full/a.txt", "a")
		c.folders["open/full"] = true
		d, _ := bench(t, c, t.TempDir())
		cannot(t, "with a file in it", asked(d.MayRemove(t.Context(), "open/full")), ErrNotEmpty)
		cannot(t, "an empty one", asked(d.MayRemove(t.Context(), "open/empty")), nil)
		d.make(t, "open/empty/New.txt", "new")
		cannot(t, "with a file in it that is only here", asked(d.MayRemove(t.Context(), "open/empty")), ErrNotEmpty)
		expect(t, "requests", len(c.requests()), 0)
		time.Sleep(time.Minute)
		finish(t, d)
	})
}

// TestANewFileThatNobodyHasSeen deletes a file by its name, which somebody else has just made. The drive knows it because of a window.
func TestANewFileThatNobodyHasSeen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const p = "open/New.txt"
		c := newCabinet()
		d, _ := bench(t, c, t.TempDir())
		d.names(t, "open")
		w := d.Watch("open", func(bool) {})
		time.Sleep(20 * time.Second)
		c.save(p, "theirs")
		time.Sleep(26 * time.Second)
		// The system looks for the name in the folder. Nobody gets to see that.
		if all, err := d.Names(t.Context(), "open"); err != nil || len(all) != 2 {
			t.Errorf("%q %v", all, err)
		}
		cannot(t, "nobody has seen it", d.Remove(t.Context(), p, nil), ErrBusy)
		expect(t, "the bin", c.thrown(), []string{})
		// Now it is in a list, as before each rm -r.
		d.names(t, "open")
		d.delete(t, p)
		expect(t, "the bin", c.thrown(), []string{p + ": theirs"})
		over(w)
		finish(t, d)
	})
}

// TestTheirsUnderTheNameAgain has a program save a file by the version it has read, while somebody else has saved it. A window has the
// drive know of that. What came from here goes beside the file, and the name stands for the other version then, which was never shown.
func TestTheirsUnderTheNameAgain(t *testing.T) {
	for _, away := range []time.Duration{0, 2 * time.Minute} {
		for _, name := range []string{"open/Plan.txt", "open/Other.txt", "open/in/Plan.txt", "open/Plan.old"} {
			t.Run(name+" "+away.String(), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					const p = "open/Plan.txt"
					c := newCabinet()
					c.folders["open/in"] = true
					d, _ := bench(t, c, t.TempDir())
					readBy(t, d, p, saver)
					w := d.Watch("open", func(bool) {})
					time.Sleep(20 * time.Second)
					c.save(p, "theirs")
					time.Sleep(2 * time.Minute)
					if away > 0 {
						c.with(func() { c.fail = func(string, string) error { return ErrOffline } })
					}
					if err := saves(t, d, p, "mine", 0, saver); err != nil {
						t.Fatal(err)
					}
					time.Sleep(away)
					c.with(func() { c.fail = nil })
					time.Sleep(time.Minute)
					if !c.got("mine") || c.has(p) != "theirs" {
						t.Fatalf("there is %q, and it has %q", c.names(), c.has(p))
					}
					// By now the program means what it has saved, and the name stands for something else.
					if name != p {
						if err := d.Rename(By(t.Context(), saver), p, name, false); err != nil {
							t.Fatal(err)
						}
						time.Sleep(20 * time.Second)
					}
					cannot(t, "nobody has seen it", d.Remove(By(t.Context(), saver), name, nil), ErrBusy)
					cannot(t, "at once", d.Remove(By(t.Context(), saver), name, nil), ErrBusy)
					expect(t, "the bin", c.thrown(), []string{})
					d.names(t, parent(name))
					time.Sleep(justNow)
					d.delete(t, name)
					if name == "open/Plan.old" {
						// The server gives it the name of a backup only after a minute.
						name = p
					}
					expect(t, "the bin", c.thrown(), []string{name + ": theirs"})
					over(w)
					finish(t, d)
				})
			})
		}
	}
}

// TestUnseenInAFolderThatMoves gives a folder another name in which somebody else has just saved a file and made one. Nobody here has
// seen that before, and nobody has afterwards.
func TestUnseenInAFolderThatMoves(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		c.folders["open/in"] = true
		c.save("open/in/Plan.txt", "the plan")
		c.save("open/in/Known.txt", "known")
		d, _ := bench(t, c, t.TempDir())
		d.names(t, "open/in")
		w := d.Watch("open/in", func(bool) {})
		time.Sleep(20 * time.Second)
		c.save("open/in/Plan.txt", "theirs")
		c.save("open/in/New.txt", "new")
		time.Sleep(26 * time.Second)
		if all, _ := d.Names(t.Context(), "open/in"); len(all) != 3 {
			t.Fatalf("the drive knows only of %q", all)
		}
		over(w)
		d.move(t, "open/in", "open/on")
		cannot(t, "another version", d.Remove(t.Context(), "open/on/Plan.txt", nil), ErrBusy)
		cannot(t, "a new file", d.Remove(t.Context(), "open/on/New.txt", nil), ErrBusy)
		d.delete(t, "open/on/Known.txt")
		d.names(t, "open/on")
		time.Sleep(justNow)
		d.delete(t, "open/on/Plan.txt")
		d.delete(t, "open/on/New.txt")
		expect(t, "the bin", c.thrown(), []string{"open/on/Known.txt: known", "open/on/Plan.txt: theirs", "open/on/New.txt: new"})
		finish(t, d)
	})
}

// TestReadIsSeen has a program read the beginning of a version that was in no list yet. It knows that one, and can delete it by its name.
// One that has only opened it does not.
func TestReadIsSeen(t *testing.T) {
	for _, reads := range []bool{false, true} {
		t.Run(fmt.Sprint(reads), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				const p = "open/Plan.txt"
				c := newCabinet()
				d, _ := bench(t, c, t.TempDir())
				d.names(t, "open")
				w := d.Watch("open", func(bool) {})
				time.Sleep(20 * time.Second)
				c.save(p, strings.Repeat("theirs", 1<<20))
				time.Sleep(26 * time.Second)
				f, err := d.Open(By(t.Context(), saver), p)
				if err != nil {
					t.Fatal(err)
				}
				if reads {
					if _, err := f.ReadAt(t.Context(), make([]byte, 6), 0); err != nil {
						t.Fatal(err)
					}
				}
				f.Done()
				time.Sleep(justNow)
				if reads {
					d.delete(t, p)
				} else {
					cannot(t, "only open", d.Remove(t.Context(), p, nil), ErrBusy)
				}
				over(w)
				finish(t, d)
			})
		})
	}
}

// TestNothingComesBackLater does something more before or after a new file is deleted that has arrived without an answer.
func TestNothingComesBackLater(t *testing.T) {
	const in, p = "open/Sub", "open/Sub/New.txt"
	for _, one := range []struct {
		name string
		// does is all that happens after the file is saved, and ends with the network there. It returns the drive that runs then.
		does func(t *testing.T, d *Drive, begin func() *Drive, online func()) *Drive
		want []string
	}{
		{"saved again and deleted again", func(t *testing.T, d *Drive, _ func() *Drive, online func()) *Drive {
			d.delete(t, p)
			d.make(t, p, "mine")
			d.delete(t, p)
			online()
			return d
		}, []string{"Plan.txt", "Sub/"}},
		{"deleted after a restart", func(t *testing.T, d *Drive, begin func() *Drive, online func()) *Drive {
			stops(t, d)
			d = begin()
			d.delete(t, p)
			online()
			return d
		}, []string{"Plan.txt", "Sub/"}},
		{"in a folder with another name", func(t *testing.T, d *Drive, _ func() *Drive, online func()) *Drive {
			d.delete(t, p)
			// It is back right when nobody asks for the file.
			time.Sleep(time.Minute)
			online()
			d.move(t, in, "open/Other")
			return d
		}, []string{"Other/", "Plan.txt"}},
	} {
		t.Run(one.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, dir := newCabinet(), t.TempDir()
				c.folders[in] = true
				begin := func() *Drive {
					d := New(c, NewMemory(1<<20), nil, "x")
					d.Brake = &counter{}
					if err := d.Allow([]string{"open"}, dir, t.Logf); err != nil {
						t.Fatal(err)
					}
					d.AllowDeleting([]string{"open"})
					d.names(t, "open")
					return d
				}
				d := begin()
				d.names(t, in)
				went := false
				c.with(func() {
					c.lose = func(string, string) bool { return true }
					c.fail = func(what, _ string) error {
						if !went && what == "put" {
							went = true
							return nil
						}
						if what == "list" {
							return nil
						}
						return ErrOffline
					}
				})
				d.make(t, p, "mine")
				time.Sleep(5 * time.Second)
				expect(t, "the server has it", c.has(p), "mine")
				d = one.does(t, d, begin, func() { c.with(func() { c.fail, c.lose = nil, nil }) })
				time.Sleep(time.Hour)
				expect(t, "the server", c.names(), one.want)
				finish(t, d)
				expect(t, "notes", slices.ContainsFunc(left(t, dir), func(at string) bool { return strings.HasSuffix(at, gone) }), false)
			})
		})
	}
}

// TestANoteThatCannotBeRead has a fault of the disk in a note about a deleted file. What waits goes out all the same.
func TestANoteThatCannotBeRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, dir := newCabinet(), t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, "1-1"+gone), 0o700); err != nil {
			t.Fatal(err)
		}
		d := New(c, NewMemory(1<<20), nil, "x")
		d.Brake = &counter{}
		if err := d.Allow([]string{"open"}, dir, t.Logf); err != nil {
			t.Fatal(err)
		}
		d.make(t, "open/New.txt", "mine")
		time.Sleep(time.Minute)
		expect(t, "the server", c.has("open/New.txt"), "mine")
		finish(t, d)
	})
}

// TestNothingComesBack loses the answer to a new file that has arrived, and a program deletes it or gives it another name while there is no
// network. Once there is one again, the server must not have it under the old name, and nobody must see it there meanwhile. But one that a
// person has put there by hand, with the same in it, stays whatever happens.
func TestNothingComesBack(t *testing.T) {
	const p, to = "open/New.txt", "open/Final.txt"
	for _, one := range []struct {
		name             string
		moved, restarted bool
		// only is whether nothing may be deleted in the folder.
		only bool
		// waits is how long the file is there before a program deletes it, and 5 s when it is not said.
		waits time.Duration
		// byHand is how long after that somebody puts the same file on the server in the browser. Then no upload from here has arrived.
		byHand time.Duration
		// timeless is whether the server does not say what time it is.
		timeless bool
		// told is whether somebody hears that it is there. It is there then, and also when somebody has put it there.
		told bool
	}{
		{name: "deleted"}, {name: "renamed", moved: true}, {name: "deleted before a restart", restarted: true}, {name: "renamed before a restart", moved: true, restarted: true},
		{name: "deleted in a folder for saving", only: true, told: true}, {name: "deleted there before a restart", only: true, restarted: true, told: true},
		{name: "deleted after a while", waits: 3 * time.Minute, told: true}, {name: "the server does not say the time", timeless: true, told: true},
		{name: "somebody uploads it at once", byHand: 15 * time.Second, told: true}, {name: "somebody uploads it", byHand: 30 * time.Minute},
		{name: "somebody uploads it after a long wait", waits: 20 * time.Minute, byHand: time.Second, told: true}, {name: "somebody uploads it before a restart", byHand: 15 * time.Second, restarted: true, told: true},
		{name: "somebody uploads what was renamed", moved: true, byHand: 30 * time.Minute},
		// The drive has tried it so often by then that one of its requests went out at nearly the same time.
		{name: "somebody uploads it instead of waiting", waits: 18 * time.Second, byHand: time.Second, told: true},
	} {
		t.Run(one.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, dir := newCabinet(), t.TempDir()
				// No clock is right.
				c.ahead, c.timeless = -7*time.Minute, one.timeless
				var mu sync.Mutex
				var heard []Trouble
				begin := func() *Drive {
					d := New(c, NewMemory(1<<20), nil, "x")
					d.Brake, d.Trouble = &counter{}, func(one Trouble) { mu.Lock(); heard = append(heard, one); mu.Unlock() }
					if err := d.Allow([]string{"open"}, dir, t.Logf); err != nil {
						t.Fatal(err)
					}
					deleting := []string{"open"}
					if one.only {
						deleting = nil
					}
					d.AllowDeleting(deleting)
					return d
				}
				d := begin()
				d.names(t, "open")
				went := false
				c.with(func() {
					c.lose = func(string, string) bool { return true }
					c.fail = func(what, _ string) error {
						if !went && what == "put" && one.byHand == 0 {
							went = true
							return nil
						}
						return ErrOffline
					}
				})
				d.make(t, p, "mine")
				time.Sleep(cmp.Or(one.waits, 5*time.Second))
				if one.moved {
					d.move(t, p, to)
				} else {
					d.delete(t, p)
				}
				if one.byHand > 0 {
					time.Sleep(one.byHand)
					c.with(func() { c.store(p, []byte("mine")) })
				}
				time.Sleep(time.Hour)
				stays := one.told || one.byHand > 0
				if one.restarted {
					stops(t, d)
					d = begin()
					time.Sleep(time.Minute)
				}
				c.with(func() { c.fail, c.lose = nil, nil })
				for i := range 5 {
					names := d.names(t, "open")
					if !stays && slices.Contains(names, "New.txt") {
						t.Errorf("look %d: it is back: %q, and the server has %q", i+1, names, c.names())
					}
					time.Sleep(20 * time.Second)
				}
				d.Rest()
				time.Sleep(time.Hour)
				want := []string{"Plan.txt"}
				if one.moved {
					want = []string{"Final.txt", "Plan.txt"}
				}
				if stays {
					want = slices.Insert(want, len(want)-1, "New.txt")
				}
				expect(t, "the server", c.names(), want)
				expect(t, "the folder", d.names(t, "open"), want)
				mu.Lock()
				said := slices.DeleteFunc(heard, func(one Trouble) bool { return one.Stays == "" })
				mu.Unlock()
				if one.told != (len(said) == 1) {
					t.Errorf("somebody hears %+v", said)
				}
				finish(t, d)
				expect(t, "notes", slices.ContainsFunc(left(t, dir), func(at string) bool { return strings.HasSuffix(at, gone) }), false)
			})
		})
	}
}

// TestDeletedWhileWriting has a program delete old files while it goes on with new ones, as one that keeps the last few reports. Whatever it
// has deleted stays away, also when each new file takes the server longer than the program takes for the next one.
func TestDeletedWhileWriting(t *testing.T) {
	for _, one := range []struct{ every, slow time.Duration }{{time.Second, time.Second}, {2 * time.Second, 3 * time.Second}, {5 * time.Second, 8 * time.Second}, {time.Second, 5 * time.Second}} {
		synctest.Test(t, func(t *testing.T) {
			p := &played{T: t, c: newCabinet()}
			const most = 4
			p.c.with(func() {
				p.c.slow = one.slow
				for i := range most {
					p.c.store(fmt.Sprintf("open/old%d.txt", i), []byte("old"))
				}
			})
			p.d = New(p.c, NewMemory(1<<20), nil, "x")
			p.d.Brake = &counter{most: 1 << 30}
			if err := p.d.Allow([]string{"open"}, t.TempDir(), t.Logf); err != nil {
				t.Fatal(err)
			}
			p.d.AllowDeleting([]string{"open"})
			_, _ = p.d.List(t.Context(), "open")
			over := make(chan struct{})
			go func() {
				for i := 0; ; i++ {
					select {
					case <-over:
						return
					case <-time.After(one.every):
						p.writes(saver, fmt.Sprintf("open/new%d.txt", i), "new")
					}
				}
			}()
			time.Sleep(time.Minute)
			for i := range most {
				if err := p.d.Remove(p.by(saver), fmt.Sprintf("open/old%d.txt", i), nil); err != nil {
					t.Error(err)
				}
				time.Sleep(30 * time.Second)
			}
			close(over)
			time.Sleep(5 * time.Minute)
			for i := range most {
				if at := fmt.Sprintf("open/old%d.txt", i); p.c.has(at) != "nothing" {
					t.Errorf("a file every %v, and %v for each request: %s is back", one.every, one.slow, at)
				}
			}
			stops(t, p.d)
		})
	}
}

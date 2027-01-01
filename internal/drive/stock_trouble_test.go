package drive

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// fickle is a cellar whose answers can be wrong, and that says what it was asked for.
type fickle struct {
	*cellar
	hooks sync.Mutex
	// lists and reads return why a request fails, or nil.
	lists func(p string) error
	reads func(p string, off int64) error
	// ample is whether there is room for requests that nobody waits for, or nil where the server does not say that.
	ample func() bool
}

func (f *fickle) List(ctx context.Context, p string) ([]Entry, error) {
	f.hooks.Lock()
	why := f.lists
	f.hooks.Unlock()
	if why != nil {
		if err := why(p); err != nil {
			f.cellar.List(ctx, p)
			return nil, err
		}
	}
	return f.cellar.List(ctx, p)
}

func (f *fickle) Read(ctx context.Context, p string, off, n int64) ([]byte, Version, error) {
	f.hooks.Lock()
	why := f.reads
	f.hooks.Unlock()
	if why != nil {
		if err := why(p, off); err != nil {
			return nil, Version{}, err
		}
	}
	return f.cellar.Read(ctx, p, off, n)
}

func (f *fickle) Ample() bool {
	f.hooks.Lock()
	defer f.hooks.Unlock()
	return f.ample == nil || f.ample()
}

func (f *fickle) with(do func()) {
	f.hooks.Lock()
	defer f.hooks.Unlock()
	do()
}

// on starts a drive on such a server.
func (k *keeping) on(f *fickle, folders ...Stocked) {
	k.Helper()
	if k.d != nil {
		k.d.Close()
	}
	copies, err := OpenCopies(k.TempDir(), 1<<30)
	if err != nil {
		k.Fatal(err)
	}
	k.d = New(f, NewMemory(8<<20), copies, "x")
	k.keep(folders...)
}

// TestStockOneWrongAnswer has the server say once that a folder is not there. That can be a mistake, and elsewhere the drive waits for the
// second time before it lets go of anything.
func TestStockOneWrongAnswer(t *testing.T) {
	keepingIn(t, func(k *keeping) {
		// Until the last answer is here.
		defer time.Sleep(5 * time.Minute)
		for i := range 20 {
			k.put(fmt.Sprintf("Work/%02d.txt", i), 1<<20)
		}
		time.Sleep(time.Minute)
		f := &fickle{cellar: k.cellar}
		k.on(f, Stocked{Path: "Work"})
		k.until(Here, 5*time.Minute)
		k.took()
		once := false
		f.with(func() {
			f.lists = func(p string) error {
				if p == "Work" && !once {
					once = true
					return ErrNotFound
				}
				return nil
			}
		})
		// Somebody saves something elsewhere in the library, and because of that the folders are looked through.
		k.put("elsewhere.txt", 10)
		gone := time.Duration(0)
		for range 90 * 60 {
			time.Sleep(time.Second)
			if k.d.Stocks()[0].Stage == Lost {
				gone += time.Second
			}
		}
		if reads, bytes := k.took(); reads > 0 || gone > 0 {
			t.Errorf("one wrong answer: %v as gone, and %d MB come again with %d requests", gone, bytes>>20, reads)
		}
	})
}

// TestStockConnectionEndsInBetween loses the connection after somebody else has saved a file and before all of the new version is here.
func TestStockConnectionEndsInBetween(t *testing.T) {
	keepingIn(t, func(k *keeping) {
		// Until the last answer is here.
		defer time.Sleep(5 * time.Minute)
		k.put("Work/film.mp4", 40<<20)
		k.put("Work/a.txt", 1000)
		time.Sleep(time.Minute)
		k.open(Stocked{Path: "Work"})
		k.until(Here, 5*time.Minute)
		old := k.d.blocks.stock.Load().kept()
		k.slow = 20 * time.Second
		k.put("Work/film.mp4", 41<<20)
		k.until(Coming, rounds+time.Minute)
		time.Sleep(30 * time.Second)
		k.broken(ErrOffline)
		time.Sleep(time.Minute)
		has := map[string]bool{}
		for _, id := range k.d.blocks.stock.Load().kept() {
			has[id] = true
		}
		left := 0
		for _, id := range old {
			if has[id] {
				left++
			}
		}
		f, err := k.d.Open(k.Context(), "Work/film.mp4")
		if err == nil && !k.d.Current(k.Context(), "Work/film.mp4", f.Entry()) {
			// The system looks up the name once more then.
			f.Done()
			f, err = k.d.Open(k.Context(), "Work/film.mp4")
		}
		if err != nil {
			t.Fatal(err)
		}
		defer f.Done()
		buf := make([]byte, f.Entry().Size)
		_, err = f.ReadAt(k.Context(), buf, 0)
		if err != nil {
			t.Errorf("the film opens in no version: %v. Of %d pieces from before, %d are left", err, len(old), left)
		}
	})
}

// TestStockPowerCut has a disk that lost the contents of some files when the computer went off, as most do for what was written in the last
// half minute and not synced. Their names are there.
func TestStockPowerCut(t *testing.T) {
	keepingIn(t, func(k *keeping) {
		// Until the last answer is here.
		defer time.Sleep(5 * time.Minute)
		for i := range 5 {
			k.put(fmt.Sprintf("Work/%d.txt", i), 100_000)
		}
		time.Sleep(time.Minute)
		k.open(Stocked{Path: "Work"})
		k.until(Here, time.Minute)
		k.d.Close()
		cut := 0
		filepath.WalkDir(k.dir, func(p string, e fs.DirEntry, err error) error {
			if i, _ := e.Info(); err == nil && !e.IsDir() && i.Size() > 90_000 && cut < 2 {
				cut++
				return os.Truncate(p, 0)
			}
			return err
		})
		if cut != 2 {
			t.Fatalf("%d files were cut", cut)
		}
		k.took()
		k.open(Stocked{Path: "Work"})
		k.until(Here, time.Minute)
		time.Sleep(3 * time.Hour)
		is := k.until(Here, 0)
		k.broken(ErrOffline)
		for i := range 5 {
			if err := k.whole(fmt.Sprintf("Work/%d.txt", i)); err != nil {
				t.Errorf("%d.txt does not open: %v. The drive says: %s, %d of %d files", i, err, is.Stage, is.FilesHere, is.Files)
			}
		}
	})
}

// TestStockNameTakenOver has a folder get another name, and another one that is kept too get the old name, in one change of the settings.
func TestStockNameTakenOver(t *testing.T) {
	keepingIn(t, func(k *keeping) {
		// Until the last answer is here.
		defer time.Sleep(5 * time.Minute)
		k.put("Now/a.txt", 1000)
		k.put("Next/b.txt", 1000)
		k.put("Next/c.txt", 1000)
		k.put("other.txt", 1000)
		time.Sleep(time.Minute)
		id := func(p string) string { return fmt.Sprint(k.items[p].ID) }
		now, next := id("Now"), id("Next")
		k.open(Stocked{Path: "Now", ID: now}, Stocked{Path: "Next", ID: next})
		time.Sleep(time.Minute)
		k.rename("Now", "2026")
		k.rename("Next", "Now")
		k.keep(Stocked{Path: "2026", ID: now}, Stocked{Path: "Now", ID: next})
		k.put("2026/d.txt", 1000)
		time.Sleep(3 * time.Hour)
		all := k.d.Stocks()
		if all[0].Path != "2026" || all[1].Path != "Now" {
			t.Errorf("it says %+v", all)
		}
		k.broken(ErrOffline)
		for _, p := range []string{"2026/a.txt", "2026/d.txt", "Now/b.txt", "Now/c.txt"} {
			if err := k.whole(p); err != nil {
				t.Errorf("%s: %v", p, err)
			}
		}
	})
}

// TestStockTwoLibrariesOneDisk has two libraries of which each alone has room, and both have not.
func TestStockTwoLibrariesOneDisk(t *testing.T) {
	keepingIn(t, func(k *keeping) {
		// Until the last answer is here.
		defer time.Sleep(5 * time.Minute)
		k.put("Work/film.mp4", 40<<20)
		time.Sleep(time.Minute)
		other := t.TempDir()
		used := func() (n int64) {
			for _, dir := range []string{k.dir, other} {
				filepath.WalkDir(dir, func(_ string, e fs.DirEntry, err error) error {
					if err == nil && !e.IsDir() {
						if i, err := e.Info(); err == nil {
							n += i.Size()
						}
					}
					return nil
				})
			}
			return n
		}
		space = func(string) (int64, error) { return reserve + 50<<20 - used(), nil }
		copies, err := OpenCopies(t.TempDir(), 1<<30)
		if err != nil {
			t.Fatal(err)
		}
		memory := NewMemory(8 << 20)
		one, two := New(k.cellar, memory, copies, "one"), New(k.cellar, memory, copies, "two")
		k.d = one
		defer two.Close()
		for d, dir := range map[*Drive]string{one: k.dir, two: other} {
			if err := d.Keeps(dir, []Stocked{{Path: "Work"}}, nil, nil); err != nil {
				t.Fatal(err)
			}
		}
		time.Sleep(time.Hour)
		// One request of each can be on its way at the end.
		if free, _ := space(""); free < reserve-2*together*blockSize {
			t.Errorf("%d MB are free, and 1024 stay free. %+v, %+v", free>>20, one.Stocks(), two.Stocks())
		}
	})
}

// TestStockFileWithoutTag has one file that the server gives no name for its version.
func TestStockFileWithoutTag(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		space = func(string) (int64, error) { return 100 << 30, nil }
		c := newCabinet()
		c.folders["open/a"] = true
		c.save("open/a/1.txt", "one")
		c.save("open/a/2.txt", "two")
		c.save("open/a/3.txt", "three")
		copies, err := OpenCopies(t.TempDir(), 1<<24)
		if err != nil {
			t.Fatal(err)
		}
		d := New(someUntagged{c}, NewMemory(1<<20), copies, "x")
		defer d.Close()
		if err := d.Keeps(t.TempDir(), []Stocked{{Path: "open/a"}}, nil, nil); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Hour)
		if is := d.Stocks()[0]; is.Stage == Full || is.FilesHere != 2 {
			t.Errorf("with 100 GB free it says %+v", is)
		}
	})
}

type someUntagged struct{ *cabinet }

func (c someUntagged) List(ctx context.Context, p string) ([]Entry, error) {
	all, err := c.cabinet.List(ctx, p)
	for i, e := range all {
		if e.Name == "1.txt" {
			all[i].ETag = ""
		}
	}
	return all, err
}

// TestStockSavedWhileItComes has somebody save a file in the middle of its download, with the same size as before.
func TestStockSavedWhileItComes(t *testing.T) {
	keepingIn(t, func(k *keeping) {
		// Until the last answer is here.
		defer time.Sleep(5 * time.Minute)
		k.put("Work/film.mp4", 40<<20)
		time.Sleep(time.Minute)
		k.slow = 10 * time.Second
		k.open(Stocked{Path: "Work"})
		time.Sleep(25 * time.Second)
		k.put("Work/film.mp4", 40<<20)
		is := k.until(Here, 20*time.Minute)
		k.broken(ErrOffline)
		if err := k.whole("Work/film.mp4"); err != nil {
			t.Errorf("it says %+v, and without a connection: %v", is, err)
		}
	})
}

// TestStockHowMuchIsHere looks at what is told of one large file.
func TestStockHowMuchIsHere(t *testing.T) {
	keepingIn(t, func(k *keeping) {
		// Until the last answer is here.
		defer time.Sleep(5 * time.Minute)
		k.put("Work/film.mp4", 400<<20)
		time.Sleep(time.Minute)
		k.slow = 10 * time.Second
		k.open(Stocked{Path: "Work"})
		k.until(Coming, time.Minute)
		time.Sleep(5 * time.Minute)
		has, _ := k.d.blocks.stock.Load().copies.Size()
		if is := k.d.Stocks()[0]; is.BytesHere < has/2 {
			t.Errorf("%d MB are on the disk, and it says %d", has>>20, is.BytesHere>>20)
		}
	})
}

// TestStockOneFolderIsClosed keeps two folders, of which the account may not see one any more. In the other one somebody saves a file again
// and again.
func TestStockOneFolderIsClosed(t *testing.T) {
	keepingIn(t, func(k *keeping) {
		// Until the last answer is here.
		defer time.Sleep(5 * time.Minute)
		k.put("Work/plan.pptx", 10<<20)
		k.put("Closed/a.txt", 1000)
		time.Sleep(time.Minute)
		f := &fickle{cellar: k.cellar}
		k.on(f, Stocked{Path: "Work"}, Stocked{Path: "Closed"})
		time.Sleep(5 * time.Minute)
		f.with(func() {
			f.lists = func(p string) error {
				if p == "Closed" {
					return ErrDenied
				}
				return nil
			}
		})
		for range 20 {
			k.put("Work/plan.pptx", 10<<20)
			time.Sleep(time.Hour)
		}
		if has, _ := k.d.blocks.stock.Load().copies.Size(); has > 25<<20 {
			t.Errorf("for a file of 10 MB there are %d MB on the disk. %+v", has>>20, k.d.Stocks())
		}
	})
}

// TestStockAllIsClosed has somebody work outside of the office for a day, and the company allows its libraries only there.
func TestStockAllIsClosed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := &newsroom{T: t, cabinet: newCabinet(), disk: t.TempDir(), state: t.TempDir()}
		dir := t.TempDir()
		n.folders["open/in"] = true
		n.save(changed, "old")
		n.starts()
		n.keeps(dir, "open/in")
		time.Sleep(time.Minute)
		n.with(func() { n.fail = func(string, string) error { return ErrDenied } })
		time.Sleep(24 * time.Hour)
		n.with(func() { n.fail = func(string, string) error { return ErrOffline } })
		if got := n.d.has(t, changed); got != "old" {
			t.Errorf("without a connection it opens with %q. %+v", got, n.d.Stocks())
		}
		n.with(func() { n.fail = nil })
		n.d.Close()
		finish(t, n.d)
	})
}

// TestStockOneFolderHoldsUpAll has one folder of many that the server does not list.
func TestStockOneFolderHoldsUpAll(t *testing.T) {
	for name, why := range map[string]error{"500": errors.New("the server answered HTTP 500"), "404": ErrNotFound} {
		t.Run(name, func(t *testing.T) {
			keepingIn(t, func(k *keeping) {
				// Until the last answer is here.
				defer time.Sleep(5 * time.Minute)
				for i := range 5 {
					k.put(fmt.Sprintf("Work/%d/a.txt", i), 1000)
				}
				time.Sleep(time.Minute)
				f := &fickle{cellar: k.cellar, lists: func(p string) error {
					if p == "Work/3" {
						return why
					}
					return nil
				}}
				k.on(f, Stocked{Path: "Work"})
				time.Sleep(6 * time.Hour)
				if is := k.d.Stocks()[0]; is.FilesHere != 4 {
					t.Errorf("after 6 hours: %+v", is)
				}
			})
		})
	}
}

// TestStockListingsLeaveRoom has a server that has no room for what nobody waits for.
func TestStockListingsLeaveRoom(t *testing.T) {
	keepingIn(t, func(k *keeping) {
		// Until the last answer is here.
		defer time.Sleep(5 * time.Minute)
		for i := range 300 {
			k.put(fmt.Sprintf("Work/%03d/a.txt", i), 1000)
		}
		// Without an index, as in a library with more than 300,000 items.
		k.noCensus = errors.New("too many")
		time.Sleep(time.Minute)
		f := &fickle{cellar: k.cellar, ample: func() bool { return false }}
		k.on(f, Stocked{Path: "Work"})
		time.Sleep(5 * time.Minute)
		if c := k.counts(); c[0] > 30 {
			t.Errorf("%d folders were listed in 5 minutes without room", c[0])
		}
	})
}

// TestStockNothingAfterTheEnd turns a library off while the first question is on its way.
func TestStockNothingAfterTheEnd(t *testing.T) {
	keepingIn(t, func(k *keeping) {
		// Until the last answer is here.
		defer time.Sleep(5 * time.Minute)
		k.put("Work/a.txt", 1000)
		time.Sleep(time.Minute)
		k.open(Stocked{Path: "Work"})
		time.Sleep(100 * time.Millisecond)
		k.d.Close()
		k.counts()
		time.Sleep(time.Minute)
		k.d.mu.Lock()
		n := len(k.d.folders)
		k.d.mu.Unlock()
		if c := k.counts(); c[0] > 0 || n > 0 {
			t.Errorf("after the library was turned off %d folders were listed, and %d are known", c[0], n)
		}
	})
}

// TestStockNothingIsLeft ends it while a part that somebody has read waits for its turn to be written.
func TestStockNothingIsLeft(t *testing.T) {
	keepingIn(t, func(k *keeping) {
		// Until the last answer is here.
		defer time.Sleep(5 * time.Minute)
		k.put("Work/a.txt", 1000)
		k.put("Work/b.txt", 1000)
		time.Sleep(time.Minute)
		k.open(Stocked{Path: "Work"})
		k.until(Here, time.Minute)
		s := k.d.blocks.stock.Load()
		// The disk is slow: as many write as may.
		for range atOnce {
			s.copies.turns <- struct{}{}
		}
		go k.d.blocks.shelve(blockKey{"x", "Work/a.txt", `"{99},1"`, 1000, 1, 0}, "", make([]byte, 1000))
		synctest.Wait()
		if _, err := k.d.KeepsNoMore(k.dir); err != nil {
			t.Error(err)
		}
		for range atOnce {
			<-s.copies.turns
		}
		time.Sleep(time.Minute)
		if left, _ := filepath.Glob(filepath.Join(k.dir, "??", "*")); len(left) > 0 {
			t.Errorf("%d files are left", len(left))
		}
	})
}

// kept says what stays in a library of somebody who saves, from one start to the next.
func (n *newsroom) keeps(dir string, folders ...string) {
	n.Helper()
	space = func(string) (int64, error) { return 100 << 30, nil }
	var all []Stocked
	for _, p := range folders {
		all = append(all, Stocked{Path: p})
	}
	if err := n.d.Keeps(dir, all, nil, nil); err != nil {
		n.Fatal(err)
	}
}

// TestStockUnseenWithKept has somebody else save a file while the drive is down. Then a program here writes its own version into it, or deletes
// it, and nobody here has seen the other one. Without kept folders that goes beside the file, or is refused.
func TestStockUnseenWithKept(t *testing.T) {
	for _, keeps := range []bool{false, true} {
		for _, what := range []string{"writes", "deletes"} {
			t.Run(fmt.Sprintf("kept %v, %s", keeps, what), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					n := &newsroom{T: t, cabinet: newCabinet(), disk: t.TempDir(), state: t.TempDir()}
					dir := t.TempDir()
					n.folders["open/in"] = true
					n.save(changed, "old")
					n.starts()
					if keeps {
						n.keeps(dir, "open/in")
					}
					n.d.names(t, "open/in")
					time.Sleep(time.Minute)
					n.d.Keep()
					n.d.Close()
					finish(t, n.d)
					time.Sleep(time.Hour)
					n.save(changed, "theirs")
					time.Sleep(8 * time.Hour)
					n.starts()
					if keeps {
						n.keeps(dir, "open/in")
					}
					time.Sleep(time.Minute)
					if what == "writes" {
						if err := saves(t, n.d, changed, "mine", 0, saver); err != nil {
							t.Error(err)
						}
					} else {
						cannot(t, "nobody has seen "+changed, n.d.Remove(By(t.Context(), saver), changed, nil), ErrBusy)
					}
					time.Sleep(time.Minute)
					if n.has(changed) != "theirs" {
						t.Errorf("SharePoint has %q where somebody else has saved, and the files are %q", n.has(changed), n.names())
					}
					n.d.Close()
					finish(t, n.d)
				})
			})
		}
	}
}

// surveyed is a cabinet with a census, as a library of SharePoint has one.
type surveyed struct{ *cabinet }

func (c surveyed) Mark(context.Context) (Mark, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	m := Mark{Items: len(c.files) + len(c.folders), At: time.Now().Truncate(time.Second)}
	for _, f := range c.files {
		if f.modified.After(m.Changed) {
			m.Changed = f.modified
		}
	}
	return m, nil
}

// at is the number of a file or a folder in the list. mu is held.
func (c surveyed) items() (all []Item) {
	for p, f := range c.files {
		all = append(all, Item{ID: int64(f.id), Path: p, Size: int64(len(f.data)), Modified: f.modified, Revision: int64(f.version), Tag: f.etag()})
	}
	for p := range c.folders {
		if p != "" {
			id := int64(0)
			fmt.Sscanf(c.number(p), "f%d", &id)
			all = append(all, Item{ID: id, Path: p, Folder: true, Revision: 1})
		}
	}
	return all
}

func (c surveyed) All(_ context.Context, part func([]Item)) error {
	c.mu.Lock()
	all := c.items()
	c.mu.Unlock()
	for i := range all {
		all[i].Tag = ""
	}
	part(all)
	return nil
}

func (c surveyed) Tags(_ context.Context, first, last int64) (map[int64]Item, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	tags := map[int64]Item{}
	for _, i := range c.items() {
		if i.ID >= first && i.ID <= last && !i.Folder {
			tags[i.ID] = i
		}
	}
	return tags, nil
}

// TestStockUnseenInTheIndex is the same in a folder with many others below it, of which the names come out of the index.
func TestStockUnseenInTheIndex(t *testing.T) {
	for _, keeps := range []bool{false, true} {
		t.Run(fmt.Sprintf("kept %v", keeps), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, disk, state, dir := newCabinet(), t.TempDir(), t.TempDir(), t.TempDir()
				for i := range 30 {
					p := fmt.Sprintf("open/%02d", i)
					c.folders[p] = true
					c.save(p+"/Plan.txt", "old")
				}
				n := &newsroom{T: t, cabinet: c, disk: disk, state: state}
				starts := func() {
					copies, err := OpenCopies(n.disk, 1<<24)
					if err != nil {
						t.Fatal(err)
					}
					n.d = New(surveyed{c}, NewMemory(1<<20), copies, "x")
					n.d.Brake = &counter{}
					if err := n.d.Allow([]string{"open"}, n.state, t.Logf); err != nil {
						t.Fatal(err)
					}
					n.d.AllowDeleting([]string{"open"})
					if keeps {
						n.keeps(dir, "open")
					}
				}
				time.Sleep(time.Minute)
				starts()
				const p = "open/29/Plan.txt"
				n.d.names(t, "open/29")
				time.Sleep(5 * time.Minute)
				// The drive runs on, somebody else saves, and the kept folders are looked through.
				n.save(p, "theirs")
				time.Sleep(30 * time.Minute)
				n.d.Rest()
				n.d.Keep()
				n.d.Close()
				finish(t, n.d)
				time.Sleep(time.Minute)
				starts()
				time.Sleep(time.Second)
				if err := saves(t, n.d, p, "mine", 0, saver); err != nil {
					t.Error(err)
				}
				time.Sleep(time.Minute)
				if n.has(p) != "theirs" {
					var beside []string
					for _, name := range n.names() {
						if strings.HasPrefix(name, "29/") {
							beside = append(beside, name)
						}
					}
					t.Errorf("SharePoint has %q where somebody else has saved, and the files are %q", n.has(p), beside)
				}
				n.d.Close()
				finish(t, n.d)
			})
		})
	}
}

// TestStockSavedHere saves a file in a kept folder. Right after it is on SharePoint the connection ends, and the drive starts again.
func TestStockSavedHere(t *testing.T) {
	for _, soon := range []bool{false, true} {
		t.Run(fmt.Sprintf("at once %v", soon), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				n := &newsroom{T: t, cabinet: newCabinet(), disk: t.TempDir(), state: t.TempDir()}
				dir := t.TempDir()
				n.folders["open/in"] = true
				n.save(changed, "old")
				n.save("open/in/other.txt", "other")
				n.starts()
				n.keeps(dir, "open/in")
				time.Sleep(time.Minute)
				readBy(t, n.d, changed, saver)
				if err := saves(t, n.d, changed, "mine", 0, saver); err != nil {
					t.Fatal(err)
				}
				// Who saves and takes the computer along a minute later has it.
				time.Sleep(time.Minute)
				if soon {
					// The round after the last save has not begun then.
					if err := saves(t, n.d, changed, "mine too", 0, saver); err != nil {
						t.Fatal(err)
					}
					time.Sleep(10 * time.Second)
					if n.has(changed) != "mine too" {
						t.Fatalf("it has %q", n.has(changed))
					}
				}
				n.with(func() { n.fail = func(string, string) error { return ErrOffline } })
				n.d.Keep()
				n.d.Close()
				finish(t, n.d)
				n.starts()
				n.keeps(dir, "open/in")
				time.Sleep(time.Minute)
				if got := n.d.has(t, "open/in/other.txt"); got != "other" {
					t.Errorf("another file in the folder opens with %q without a connection", got)
				}
				// It may take a while until the last one is here. The one before would look as if the last save was lost.
				buf, got := make([]byte, 100), ""
				if f, err := n.d.Open(t.Context(), changed); err == nil {
					size, _ := f.ReadAt(t.Context(), buf, 0)
					got = string(buf[:size])
					f.Done()
				}
				if soon && got != "" && got != "mine too" || !soon && got != "mine" {
					t.Errorf("without a connection it opens with %q", got)
				}
				n.with(func() { n.fail = nil })
				n.d.Close()
				finish(t, n.d)
			})
		})
	}
	for _, again := range []bool{false, true} {
		t.Run(fmt.Sprintf("another start %v", again), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				n := &newsroom{T: t, cabinet: newCabinet(), disk: t.TempDir(), state: t.TempDir()}
				dir := t.TempDir()
				n.folders["open/in"] = true
				n.save(changed, "old")
				n.starts()
				n.keeps(dir, "open/in")
				time.Sleep(time.Minute)
				readBy(t, n.d, changed, saver)
				if err := saves(t, n.d, changed, "mine", 0, saver); err != nil {
					t.Fatal(err)
				}
				time.Sleep(time.Minute)
				if n.has(changed) != "mine" {
					t.Fatalf("it has %q", n.has(changed))
				}
				n.d.Rest()
				synctest.Wait()
				n.with(func() { n.fail = func(string, string) error { return ErrOffline } })
				if again {
					n.d.Keep()
					n.d.Close()
					finish(t, n.d)
					n.starts()
					n.keeps(dir, "open/in")
					time.Sleep(time.Minute)
				}
				if got := n.d.has(t, changed); got != "mine" {
					t.Errorf("without a connection it opens with %q. %+v", got, n.d.Stocks())
				}
				n.with(func() { n.fail = nil })
				n.d.Close()
				finish(t, n.d)
			})
		})
	}
}

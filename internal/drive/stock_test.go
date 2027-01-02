package drive

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// cellar is a town whose files can be read, and whose folders have numbers and can get other names.
type cellar struct {
	*town
	reads int
	bytes int64
	// read are the files of which parts were handed out.
	read []string
	// bad are files that the server does not hand out, and slow is how long it takes for a part of one.
	bad  map[string]error
	slow time.Duration
	// beside is how many items the library has that nobody lists here.
	beside int
	last   struct {
		of string
		is []byte
	}
}

func (c *cellar) Mark(ctx context.Context) (Mark, error) {
	m, err := c.town.Mark(ctx)
	m.Items += c.beside
	return m, err
}

func newCellar() *cellar { return &cellar{town: newTown(), bad: map[string]error{}} }

func (c *cellar) List(ctx context.Context, folder string) ([]Entry, error) {
	all, err := c.town.List(ctx, folder)
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, e := range all {
		if e.Folder {
			all[i].ETag = fmt.Sprintf(`"{%d},1"`, c.items[path.Join(folder, e.Name)].ID)
		}
	}
	return all, err
}

func (c *cellar) Read(ctx context.Context, p string, off, n int64) ([]byte, Version, error) {
	select {
	case <-time.After(c.slow + 300*time.Millisecond):
	case <-ctx.Done():
		return nil, Version{}, ctx.Err()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.fail != nil {
		return nil, Version{}, c.fail
	}
	if err := c.bad[p]; err != nil {
		return nil, Version{}, err
	}
	i, there := c.items[p]
	if !there {
		return nil, Version{}, ErrNotFound
	}
	c.reads++
	c.read = append(c.read, p)
	n = min(n, i.Size-off)
	c.bytes += n
	return slices.Clone(c.text(i)[off : off+n]), Version{c.tag(i), i.Size}, nil
}

// text is what is in a version of a file. mu is held.
func (c *cellar) text(i Item) []byte {
	// A long one takes a while to make, and is read in many parts.
	if of := c.tag(i); c.last.of != of {
		c.last.of, c.last.is = of, content(int(i.Size), byte(i.ID)+byte(c.version[i.ID]))
	}
	return c.last.is
}

func (c *cellar) Whereabouts(_ context.Context, id string, _ bool) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.fail != nil {
		return "", c.fail
	}
	for p, i := range c.items {
		if fmt.Sprint(i.ID) == id {
			return p, nil
		}
	}
	return "", ErrNotFound
}

// rename gives a folder another name, or another place, with all that is in it.
func (c *cellar) rename(from, to string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, p := range slices.Collect(maps.Keys(c.items)) {
		if below(from, p) {
			i := c.items[p]
			i.Path = to + p[len(from):]
			delete(c.items, p)
			c.items[i.Path] = i
		}
	}
	c.changed = time.Now()
}

// took returns how many parts of files were read since the last call, and how many bytes.
func (c *cellar) took() (reads int, bytes int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	reads, bytes = c.reads, c.bytes
	c.reads, c.bytes = 0, 0
	return reads, bytes
}

// keeping is a drive that keeps folders, and what it says about them.
type keeping struct {
	*testing.T
	*cellar
	d     *Drive
	dir   string
	moves []string
}

// open starts a drive with these folders, on the same disk as the one before and without its other copies.
func (k *keeping) open(folders ...Stocked) {
	k.Helper()
	if k.d != nil {
		k.d.Close()
	}
	copies, err := OpenCopies(k.TempDir(), 1<<30)
	if err != nil {
		k.Fatal(err)
	}
	k.d = New(k.cellar, NewMemory(8<<20), copies, "x")
	k.keep(folders...)
}

func (k *keeping) keep(folders ...Stocked) {
	k.Helper()
	if err := k.d.Keeps(k.dir, folders, func(id, now string) {
		k.mu.Lock()
		defer k.mu.Unlock()
		k.moves = append(k.moves, id+" "+now)
	}, func(p, id string) {
		k.mu.Lock()
		defer k.mu.Unlock()
		k.moves = append(k.moves, p+" is "+id)
	}); err != nil {
		k.Error(err)
	}
}

// until waits for a folder to be in some state, and says how long that took.
func (k *keeping) until(what Stage, most time.Duration) Stock {
	k.Helper()
	for began := time.Now(); ; time.Sleep(time.Second) {
		all := k.d.Stocks()
		if len(all) == 1 && all[0].Stage == what {
			return all[0]
		}
		if time.Since(began) > most {
			// Not Fatal: the made-up time would end before this is told.
			k.Errorf("not %s after %v: %+v", what, most, all)
			return Stock{}
		}
	}
}

// reads reads a whole file through the drive.
func (k *keeping) whole(p string) error {
	f, err := k.d.Open(k.Context(), p)
	if err != nil {
		return err
	}
	defer f.Done()
	buf := make([]byte, f.Entry().Size+1)
	n, err := f.ReadAt(k.Context(), buf, 0)
	if !errors.Is(err, io.EOF) {
		return err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if want := k.text(k.items[p]); string(buf[:n]) != string(want) {
		return errors.New("it is another text")
	}
	return nil
}

// keepingIn runs a test with made-up time.
func keepingIn(t *testing.T, test func(k *keeping)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		space = func(string) (int64, error) { return 100 << 30, nil }
		k := &keeping{T: t, cellar: newCellar(), dir: t.TempDir()}
		// Before the made-up time ends, also when the test has failed.
		defer func() { k.d.Close() }()
		test(k)
	})
}

func TestKeepsFolders(t *testing.T) {
	keepingIn(t, func(k *keeping) {
		for i := range 30 {
			k.put(fmt.Sprintf("Work/2027/%02d/notes.txt", i), 1000)
			k.put(fmt.Sprintf("Work/2027/%02d/empty.txt", i), 0)
		}
		k.put("Work/2027/film.mp4", 11<<20)
		k.put("Work/other.txt", 1000)
		k.put("elsewhere.txt", 1000)
		time.Sleep(time.Minute)
		k.open(Stocked{Path: "Work/2027"})
		if all := k.d.Stocks(); len(all) != 1 || all[0].Stage != Counting {
			k.Errorf("at the start: %+v", all)
		}
		is := k.until(Here, 5*time.Minute)
		if want := (Stock{Path: "Work/2027", Stage: Here, Files: 61, Bytes: 30*1000 + 11<<20, FilesHere: 61, BytesHere: 30*1000 + 11<<20, Checked: is.Checked}); is != want {
			k.Errorf("%+v and not\n%+v", is, want)
		}
		// One request for each small file, and two for the 11 MB.
		if reads, bytes := k.took(); reads != 32 || bytes != is.Bytes {
			k.Errorf("%d reads, %d bytes", reads, bytes)
		}
		if c := k.counts(); c[0] > 25 || c[2] > 1 {
			k.Errorf("requests for listings, marks, censuses, tags: %v", c)
		}
		k.mu.Lock()
		moves, number := slices.Clone(k.moves), fmt.Sprint(k.items["Work/2027"].ID)
		k.mu.Unlock()
		if !slices.Equal(moves, []string{"Work/2027 is " + number}) {
			k.Errorf("%q", moves)
		}
		// Somebody else does nothing for a day. One small request every ten minutes, and the folders once an hour.
		time.Sleep(24 * time.Hour)
		if c := k.counts(); c[1] > 24*6+30 || c[0] > 24*15 || c[2] > 24 {
			k.Errorf("in a day without news: %v", c)
		}
		if reads, _ := k.took(); reads != 0 {
			k.Errorf("%d reads without news", reads)
		}
		// Without a connection, and after another start that finds only this on the disk.
		k.broken(ErrOffline)
		k.open(Stocked{Path: "Work/2027", ID: number})
		for p := range maps.Clone(k.items) {
			if !strings.Contains(p, ".") {
				continue
			}
			err := k.whole(p)
			if in := below("Work/2027", p); in && err != nil || !in && err == nil {
				k.Errorf("%s without a connection: %v", p, err)
			}
		}
		if all, err := k.d.List(k.Context(), "Work/2027"); err != nil || len(all) != 31 {
			k.Errorf("%d, %v", len(all), err)
		}
		// It says so, by what the disk knows, and goes on when the server is there again.
		if is := k.until(Here, time.Minute); is.Files != 61 || is.FilesHere != 61 {
			k.Errorf("%+v", is)
		}
		k.mu.Lock()
		k.read = nil
		k.mu.Unlock()
		k.broken(nil)
		// Long enough for a round, and for the end of all that is on its way then.
		time.Sleep(2 * time.Minute)
		k.until(Here, 0)
		// The two files elsewhere can come now, because somebody has tried to open them just before.
		k.mu.Lock()
		defer k.mu.Unlock()
		if slices.ContainsFunc(k.read, func(p string) bool { return below("Work/2027", p) }) {
			k.Errorf("what was there is read again: %q", k.read)
		}
	})
}

func TestKeepsUpWithOthers(t *testing.T) {
	keepingIn(t, func(k *keeping) {
		k.put("Work/a.txt", 1000)
		k.put("Work/b.txt", 1000)
		k.put("Work/in/c.txt", 1000)
		time.Sleep(time.Minute)
		k.open(Stocked{Path: "Work"})
		k.until(Here, time.Minute)
		s := k.d.blocks.stock.Load()
		before := len(s.kept())
		k.took()
		// Somebody saves one, deletes one and makes one.
		k.put("Work/a.txt", 2000)
		k.remove("Work/b.txt")
		k.put("Work/in/d.txt", 3000)
		time.Sleep(rounds + time.Minute)
		if is := k.until(Here, 0); is.Files != 3 || is.Bytes != 6000 {
			k.Errorf("%+v", is)
		}
		if reads, bytes := k.took(); reads != 2 || bytes != 5000 {
			k.Errorf("%d reads of %d bytes", reads, bytes)
		}
		// The version before and the deleted file are gone from the disk: three files, for each of three folders the listing and the record, and the time.
		if after := len(s.kept()); before != 10 || after != 10 {
			k.Errorf("%d and then %d on the disk", before, after)
		}
		k.broken(ErrOffline)
		for _, p := range []string{"Work/a.txt", "Work/in/c.txt", "Work/in/d.txt"} {
			if err := k.whole(p); err != nil {
				k.Errorf("%s: %v", p, err)
			}
		}
		k.broken(nil)
		// A version that somebody here has just read does not come twice, and it stays.
		k.put("Work/a.txt", 2500)
		time.Sleep(fresh + time.Second)
		if _, err := k.d.Look(k.Context(), "Work"); err != nil {
			k.Fatal(err)
		}
		time.Sleep(3 * time.Second)
		k.took()
		if err := k.whole("Work/a.txt"); err != nil {
			k.Fatal(err)
		}
		time.Sleep(rounds + time.Minute)
		if reads, _ := k.took(); reads != 1 {
			k.Errorf("%d reads of a version that somebody has read", reads)
		}
		k.until(Here, 0)
	})
}

func TestKeepsARenamedFolder(t *testing.T) {
	keepingIn(t, func(k *keeping) {
		for i := range 5 {
			k.put(fmt.Sprintf("Work/2027/%d.txt", i), 1000)
		}
		time.Sleep(time.Minute)
		k.open(Stocked{Path: "Work/2027"})
		k.until(Here, time.Minute)
		k.mu.Lock()
		id := fmt.Sprint(k.items["Work/2027"].ID)
		k.moves = nil
		k.mu.Unlock()
		k.keep(Stocked{Path: "Work/2027", ID: id})
		k.until(Here, time.Minute)
		k.took()
		k.rename("Work/2027", "Old/2027, done")
		// Another folder has the name after that, and it is not the one that somebody wanted.
		k.put("Work/2027/new.txt", 5000)
		for range int(rounds/time.Second) + 60 {
			time.Sleep(time.Second)
			k.mu.Lock()
			moves := slices.Clone(k.moves)
			k.moves = nil
			k.mu.Unlock()
			for _, m := range moves {
				if m != id+" Old/2027, done" {
					k.Errorf("%q", m)
				}
				k.keep(Stocked{Path: "Old/2027, done", ID: id})
			}
		}
		if is := k.until(Here, time.Minute); is.Path != "Old/2027, done" || is.Files != 5 {
			k.Errorf("%+v", is)
		}
		if reads, _ := k.took(); reads != 0 {
			k.Errorf("%d reads, although only the name has changed", reads)
		}
		k.broken(ErrOffline)
		if err := k.whole("Old/2027, done/3.txt"); err != nil {
			k.Error(err)
		}
		k.broken(nil)
		// Somebody deletes it.
		k.mu.Lock()
		for p := range k.items {
			if below("Old/2027, done", p) {
				delete(k.items, p)
			}
		}
		k.deleted = time.Now()
		k.mu.Unlock()
		k.until(Lost, rounds+time.Minute)
		// What is left are the listings of the folders above it, their records, and the time.
		time.Sleep(time.Minute)
		if left := k.d.blocks.stock.Load().kept(); len(left) > 5 {
			k.Errorf("%d are left", len(left))
		}
	})
}

// TestKeepsWithTrouble has files that do not come, a disk that is full, and somebody who is signed out.
func TestKeepsWithTrouble(t *testing.T) {
	keepingIn(t, func(k *keeping) {
		for i := range 8 {
			k.put(fmt.Sprintf("Work/%d.txt", i), 1000)
		}
		k.bad["Work/3.txt"] = ErrDenied
		time.Sleep(time.Minute)
		k.open(Stocked{Path: "Work"})
		time.Sleep(time.Minute)
		if is := k.until(Coming, 0); is.FilesHere != 7 || is.Why != "3.txt: "+ErrDenied.Error() {
			k.Errorf("%+v", is)
		}
		k.counts()
		time.Sleep(6 * time.Hour)
		if c := k.counts(); c[0]+c[1] > 6*6*4 {
			k.Errorf("for a file that never comes: %v", c)
		}
		k.mu.Lock()
		delete(k.bad, "Work/3.txt")
		k.mu.Unlock()
		k.until(Here, rounds+time.Minute)

		// In the middle of a large file the sign-in ends.
		k.put("Work/film.mp4", 40<<20)
		k.took()
		k.slow = 20 * time.Second
		k.until(Coming, rounds+time.Minute)
		time.Sleep(45 * time.Second)
		k.broken(ErrSignedOut)
		is := k.until(Waits, time.Minute)
		if is.Why != ErrSignedOut.Error() {
			k.Errorf("%+v", is)
		}
		time.Sleep(time.Hour)
		k.broken(nil)
		k.until(Here, 5*time.Minute)
		if _, bytes := k.took(); bytes > 48<<20 {
			k.Errorf("%d MB for 40", bytes>>20)
		}
		k.slow = 0

		// There is no room for the next one, and the others stay.
		space = func(string) (int64, error) { return reserve + 10<<20, nil }
		k.put("Work/more.mp4", 30<<20)
		if is := k.until(Full, rounds+time.Minute); is.Why != "it needs 30.0 MB more, and 10.0 MB are free beside the 1 GB that stays free" {
			k.Errorf("%+v", is)
		}
		if reads, _ := k.took(); reads != 0 {
			k.Errorf("%d reads without room", reads)
		}
		space = func(string) (int64, error) { return reserve + 50<<20, nil }
		k.until(Here, rounds+time.Minute)
	})
}

// TestKeepsBehindOthers reads a file while a folder is fetched: whoever reads goes first.
func TestKeepsBehindOthers(t *testing.T) {
	keepingIn(t, func(k *keeping) {
		for i := range 20 {
			k.put(fmt.Sprintf("Work/%02d.txt", i), 1000)
		}
		k.put("film.mp4", 100<<20)
		time.Sleep(time.Minute)
		k.slow = 15 * time.Second
		k.open(Stocked{Path: "Work"})
		f, err := k.d.Open(k.Context(), "film.mp4")
		if err != nil {
			k.Fatal(err)
		}
		defer f.Done()
		began, buf := time.Now(), make([]byte, 1<<20)
		for off := int64(0); off < 100<<20; off += 1 << 20 {
			if _, err := f.ReadAt(k.Context(), buf, off); err != nil {
				k.Fatal(err)
			}
		}
		// It does not stand still for as long as that either.
		if is, took := k.d.Stocks()[0], time.Since(began); is.FilesHere < 2 || is.FilesHere > int(took/(yieldsFor+k.slow))+1 {
			k.Errorf("after %v of a film: %+v", took, is)
		}
		k.until(Here, 10*time.Minute)
	})
}

func TestKeepsNoMore(t *testing.T) {
	keepingIn(t, func(k *keeping) {
		k.put("Work/a.txt", 1000)
		k.put("More/b.txt", 1000)
		time.Sleep(time.Minute)
		k.open(Stocked{Path: "Work"}, Stocked{Path: "More"})
		time.Sleep(time.Minute)
		if all := k.d.Stocks(); len(all) != 2 || all[0].Path != "More" || all[0].Stage != Here || all[1].Stage != Here {
			k.Errorf("%+v", all)
		}
		s := k.d.blocks.stock.Load()
		k.keep(Stocked{Path: "Work"})
		time.Sleep(time.Minute)
		k.until(Here, 0)
		// A file, for two folders the listing and the record, and the time.
		if left := s.kept(); len(left) != 6 {
			k.Errorf("%d are left", len(left))
		}
		k.keep()
		if _, err := os.Stat(k.dir); !errors.Is(err, os.ErrNotExist) || len(k.d.Stocks()) != 0 {
			k.Errorf("after the last one: %v, and %v", err, k.d.Stocks())
		}
		// The library itself can be one.
		k.keep(Stocked{})
		if is := k.until(Here, time.Minute); is.Files != 2 {
			k.Errorf("%+v", is)
		}
	})
}

package drive

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"path"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// watchAll lists so many folders and has all of them in view.
func watchAll(t *testing.T, w *town, d *Drive, n int) (all []*Watched) {
	t.Helper()
	for i := range n {
		p := fmt.Sprintf("%03d", i)
		if _, err := d.List(t.Context(), p); err != nil {
			t.Fatal(err)
		}
		all = append(all, d.Watch(p, func(bool) {}))
	}
	return all
}

// TestManyFoldersInView has an editor that listens to every folder of a project while others work in the library. In a small library the
// names of everything tell in which of them something is new, and otherwise they take turns.
func TestManyFoldersInView(t *testing.T) {
	for _, one := range []struct {
		folders int
		census  error
		// most is how long a change may take, and requests are those for listings and names in an hour of changes elsewhere.
		most     time.Duration
		requests int
	}{
		{5, nil, 30 * time.Second, 500},
		{20, nil, time.Minute, 200},
		{100, nil, time.Minute, 200},
		{500, nil, time.Minute, 200},
		{20, errors.New("HTTP 500"), 90 * time.Second, 2000},
		{100, errors.New("HTTP 500"), 5 * time.Minute, 3000},
	} {
		synctest.Test(t, func(t *testing.T) {
			w := folders(one.folders)
			w.put("elsewhere/a", 1)
			w.noCensus = one.census
			time.Sleep(time.Hour)
			d := New(w, NewMemory(1<<20), nil, "x")
			all := watchAll(t, w, d, one.folders)
			var longest time.Duration
			for k := range 10 {
				time.Sleep(5*time.Minute + time.Duration(k)*time.Second)
				// Somebody works in another one of them.
				all[0].Touch()
				i := (k*37 + 3) % one.folders
				p := fmt.Sprintf("%03d", i)
				was, _ := d.Shown(p)
				w.put(fmt.Sprintf("%s/new %d", p, k), 1)
				put := time.Now()
				for now, _ := d.Shown(p); len(now) == len(was) && time.Since(put) < time.Hour; now, _ = d.Shown(p) {
					time.Sleep(time.Second)
				}
				longest = max(longest, time.Since(put))
			}
			w.counts()
			for k := range 360 {
				if k%30 == 0 {
					all[0].Touch()
				}
				w.put("elsewhere/a", 1)
				time.Sleep(10 * time.Second)
			}
			c := w.counts()
			t.Logf("%+v: %v, and %v requests", one, longest, c)
			if longest > one.most || c[0]+c[2] > one.requests || c[3] > 0 || one.census != nil && c[2] > 12 {
				t.Errorf("%d folders: a change took %v, and there were %v requests in an hour", one.folders, longest, c)
			}
			over(all...)
		})
	}
}

// TestManyFoldersKeepUp changes many folders in every way while they are in view. In the end each of them is as on the server.
func TestManyFoldersKeepUp(t *testing.T) {
	for seed := range uint64(20) {
		synctest.Test(t, func(t *testing.T) {
			const many = 40
			r := rand.New(rand.NewPCG(seed, 1))
			w := folders(many)
			time.Sleep(time.Hour)
			c, err := OpenCopies(t.TempDir(), 1<<30)
			if err != nil {
				t.Fatal(err)
			}
			d := New(w, NewMemory(1<<20), c, "x")
			all := watchAll(t, w, d, many)
			for range 100 {
				time.Sleep(time.Duration(r.IntN(40000)) * time.Millisecond)
				p := fmt.Sprintf("%03d/%d", r.IntN(many), r.IntN(4))
				switch r.IntN(8) {
				case 0, 1:
					w.remove(p)
				case 2:
					// A server that has trouble for a moment.
					w.mu.Lock()
					w.noCensus = errors.New("HTTP 500")
					w.mu.Unlock()
				case 3:
					all[r.IntN(many)].Touch()
				default:
					w.put(p, r.Int64N(3))
				}
				if r.IntN(3) == 0 {
					w.mu.Lock()
					w.noCensus = nil
					w.mu.Unlock()
				}
			}
			all[1].Touch()
			time.Sleep(20 * time.Minute)
			for i := range many {
				p := fmt.Sprintf("%03d", i)
				w.mu.Lock()
				want, _ := w.in(p)
				w.mu.Unlock()
				if got, _ := d.Shown(p); !slices.EqualFunc(got, want, same) {
					t.Errorf("seed %d: %s has %v here and %v there", seed, path.Join(p), got, want)
				}
			}
			over(all...)
			time.Sleep(time.Hour)
			// The disk has the last index once nobody needs it any more.
			d.index.mu.Lock()
			d.index.used = time.Time{}
			d.index.mu.Unlock()
			d.index.rest()
			synctest.Wait()
			d.index.mu.Lock()
			defer d.index.mu.Unlock()
			if d.index.unwritten {
				t.Error("the index was not written")
			}
		})
	}
}

// TestManyChangesAtOnce has somebody put a file into most of the folders in view, in a library in which others always work.
func TestManyChangesAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const many, changed = 100, 90
		w := folders(many)
		w.long = 4 * time.Second
		time.Sleep(time.Hour)
		d := New(w, NewMemory(1<<20), nil, "x")
		all := watchAll(t, w, d, many)
		time.Sleep(10 * time.Minute)
		all[0].Touch()
		for i := range changed {
			w.put(fmt.Sprintf("%03d/new.txt", i), 1)
		}
		began := time.Now()
		for left := changed; left > 0; {
			// Meanwhile the next census is too early, and what the last one found is listed all the same.
			w.put("elsewhere/a", 1)
			time.Sleep(5 * time.Second)
			left = 0
			for i := range changed {
				if now, _ := d.Shown(fmt.Sprintf("%03d", i)); len(now) != 2 {
					left++
				}
			}
			if time.Since(began) > 6*time.Minute {
				t.Fatalf("%d folders are old after %v", left, time.Since(began))
			}
		}
		over(all...)
	})
}

// overtakenTown has a file saved by somebody else right before the first answer with tags.
type overtakenTown struct {
	*town
	once atomic.Bool
}

func (w *overtakenTown) Tags(ctx context.Context, first, last int64) (map[int64]Item, error) {
	if w.once.CompareAndSwap(false, true) {
		w.put("050/file.txt", 7)
	}
	return w.town.Tags(ctx, first, last)
}

// TestATagOfAnotherVersion holds each tag that a program sees against the size and the time of that version. With those of the one before,
// what the program saves would go over the new one, and nobody would have seen that.
func TestATagOfAnotherVersion(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := &overtakenTown{town: folders(100)}
		time.Sleep(time.Hour)
		d := New(w, NewMemory(1<<20), nil, "x")
		for range 20 {
			for i := range 100 {
				p := fmt.Sprintf("%03d", i)
				got, err := d.List(t.Context(), p)
				if err != nil {
					t.Fatal(err)
				}
				w.mu.Lock()
				want, _ := w.in(p)
				w.mu.Unlock()
				if got[0].ETag == want[0].ETag && !same(got[0], want[0]) {
					t.Fatalf("%s has %+v, and that version is %+v", p, got[0], want[0])
				}
			}
			time.Sleep(700 * time.Millisecond)
		}
		if !w.once.Load() {
			t.Error("nobody asked for tags")
		}
		time.Sleep(time.Hour)
	})
}

// lateTown has a folder whose listing is on its way for long after it was made.
type lateTown struct {
	*town
	late atomic.Int64
}

func (w *lateTown) List(ctx context.Context, p string) ([]Entry, error) {
	all, err := w.town.List(ctx, p)
	if p == "050" {
		time.Sleep(time.Duration(w.late.Load()))
	}
	return all, err
}

// TestAnAnswerFromBeforeTheCensus has a listing that was made before a census and comes after it. Between the two the file got another tag,
// and kept its size and its time, as when somebody fills in a column.
func TestAnAnswerFromBeforeTheCensus(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := &lateTown{town: folders(100)}
		time.Sleep(time.Hour)
		w.noTags = errors.New("HTTP 500")
		d := New(w, NewMemory(1<<20), nil, "x")
		w.late.Store(int64(25 * time.Second))
		go func() { _, _ = d.List(context.Background(), "050") }()
		time.Sleep(time.Second)
		w.mu.Lock()
		i := w.items["050/file.txt"]
		i.Revision++
		w.items["050/file.txt"], w.changed = i, time.Now()
		w.version[i.ID]++
		w.mu.Unlock()
		time.Sleep(2 * time.Second)
		all := func() {
			for i := range 100 {
				p := fmt.Sprintf("%03d", i)
				got, err := d.List(t.Context(), p)
				w.mu.Lock()
				want, _ := w.in(p)
				w.mu.Unlock()
				if err != nil || w.late.Load() == 0 && !slices.EqualFunc(got, want, same) {
					t.Fatalf("%s has %v here and %v there: %v", p, got, want, err)
				}
			}
		}
		all()
		time.Sleep(time.Minute)
		w.late.Store(0)
		w.mu.Lock()
		w.noTags = nil
		w.mu.Unlock()
		for range 3 {
			time.Sleep(time.Hour)
			all()
		}
		time.Sleep(time.Hour)
	})
}

// TestLooksForWhatJustCame asks for a file that has just come, while the names are read for folders in view or have just been.
func TestLooksForWhatJustCame(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := folders(100)
		w.long = 4 * time.Second
		time.Sleep(time.Hour)
		d := New(w, NewMemory(1<<20), nil, "x")
		all := watchAll(t, w, d, 100)
		time.Sleep(10 * time.Minute)
		for k := range 60 {
			time.Sleep(time.Duration(37+k) * time.Second)
			all[0].Touch()
			name := fmt.Sprintf("found %d.txt", k)
			w.put("050/"+name, 1)
			time.Sleep(time.Duration(k%14) * time.Second)
			if x := index(t, d); len(found(x, Query{Words: []string{name}})) == 0 {
				t.Errorf("%s is not there after %d seconds", name, k%14)
			}
		}
		over(all...)
		time.Sleep(time.Hour)
	})
}

// TestNothingOldAfterARestart has a program go through folders out of an index that is not on the disk yet. Then the computer is switched off,
// and starts again without a network. What the program has seen is still there, and nothing older.
func TestNothingOldAfterARestart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := folders(120)
		for i := range 120 {
			w.put(fmt.Sprintf("%03d/second.txt", i), 5)
		}
		time.Sleep(time.Hour)
		disk := t.TempDir()
		open := func() *Drive {
			copies, err := OpenCopies(disk, 1<<30)
			if err != nil {
				t.Fatal(err)
			}
			return New(w, NewMemory(1<<20), copies, "x")
		}
		d := open()
		all := watchAll(t, w, d, 20)
		// The index is there, with all tags.
		for range 3 {
			for i := range 20 {
				_, _ = d.List(t.Context(), fmt.Sprintf("%03d", i))
			}
			time.Sleep(40 * time.Second)
		}
		for i := 20; i < 120; i++ {
			w.remove(fmt.Sprintf("%03d/second.txt", i))
		}
		for range 3 {
			all[0].Touch()
			time.Sleep(7 * time.Second)
		}
		walk := func(d *Drive) {
			t.Helper()
			for i := 20; i < 120; i++ {
				if got, err := d.List(t.Context(), fmt.Sprintf("%03d", i)); err != nil || len(got) != 1 {
					t.Fatal(i, got, err)
				}
			}
		}
		walk(d)
		time.Sleep(3 * time.Minute)
		w.broken(ErrOffline)
		walk(open())
		over(all...)
		time.Sleep(time.Hour)
	})
}

// askedTown notes who asks for something as if somebody waited for it.
type askedTown struct {
	*town
	attended atomic.Int64
}

func (w *askedTown) Tags(ctx context.Context, first, last int64) (map[int64]Item, error) {
	if !IsUnattended(ctx) {
		w.attended.Add(1)
	}
	return w.town.Tags(ctx, first, last)
}

// TestTagsAreUnattended has a program go through a library and end. Its tags come long after that, and nobody is asked to sign in for them.
func TestTagsAreUnattended(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := &askedTown{town: folders(100)}
		time.Sleep(time.Hour)
		d := New(w, NewMemory(1<<20), nil, "x")
		for i := range 50 {
			if _, err := d.List(t.Context(), fmt.Sprintf("%03d", i)); err != nil {
				t.Fatal(err)
			}
		}
		time.Sleep(time.Hour)
		if c := w.counts(); c[3] == 0 || w.attended.Load() > 0 {
			t.Errorf("%d of %d requests for tags look as if somebody waited", w.attended.Load(), c[3])
		}
	})
}

// TestOthersGoOutToo has a program write a file every three seconds and delete an older one, faster than the connection takes them. What a
// person saves goes out all the same.
func TestOthersGoOutToo(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := play(t, t.TempDir())
		p.c.with(func() { p.c.slow = 10 * time.Second })
		began, saved := time.Now(), time.Time{}
		for i := 0; ; i++ {
			p.writes(saver, fmt.Sprintf("open/log%04d.txt", i), "log")
			if i >= 5 {
				p.removes(saver, fmt.Sprintf("open/log%04d.txt", i-5))
			}
			if saved.IsZero() && time.Since(began) > 10*time.Minute {
				saved = time.Now()
				p.writes(another, "open/Letter.txt", "dear all")
			}
			if !saved.IsZero() && p.c.has("open/Letter.txt") != "nothing" {
				break
			}
			if !saved.IsZero() && time.Since(saved) > 5*time.Minute {
				t.Errorf("the letter waits for %v", time.Since(saved))
				break
			}
			time.Sleep(3 * time.Second)
		}
		time.Sleep(time.Hour)
		stops(t, p.d)
	})
}

// TestWhoWaitsForAnUpload has a file manager copy many files, and somebody change another one and rename it. The uploads of the copies let
// the requests of others go first. That of the other file does not, and neither do those that take its place meanwhile.
func TestWhoWaitsForAnUpload(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := waitsStill(t)
		p.c.with(func() { p.c.slow = 3 * time.Second })
		p.copies(60)
		time.Sleep(20 * time.Second)
		f, _ := p.opens(saver, "open/in/old.txt")
		p.overwrites(f, "changed")
		f.Done()
		early := 0
		p.c.with(func() {
			for at, yields := range p.c.yields {
				if early++; !yields {
					t.Errorf("somebody waits for %s", at)
				}
			}
		})
		if early < 10 {
			t.Errorf("only %d copies have arrived", early)
		}
		began := time.Now()
		p.renames(saver, "open/in/old.txt", "open/in/new.txt")
		took, wanted := time.Since(began), 0
		p.c.with(func() {
			yields, there := p.c.yields["open/in/old.txt"]
			expect(t, "whether it went out while somebody waited", there && !yields, true)
			for _, yields := range p.c.yields {
				if !yields {
					wanted++
				}
			}
		})
		t.Logf("the rename took %v, and somebody waited for %d uploads", took, wanted)
		// That file, and the three that were on their way before it.
		if wanted < 2 || wanted > 4 {
			t.Errorf("somebody waited for %d uploads", wanted)
		}
		stops(t, p.d)
		time.Sleep(time.Hour)
	})
}

// TestSavedAllTheTime has a program save a few files every five seconds, faster than the connection takes them. All of them go out in turn,
// and so does what a person saves meanwhile.
func TestSavedAllTheTime(t *testing.T) {
	for _, one := range []struct {
		name  string
		saves func(p *played, at, data string)
	}{
		{"under another name first", func(p *played, at, data string) {
			p.writes(saver, at+".tmp", data)
			p.renames(saver, at+".tmp", at)
		}},
		{"in place", func(p *played, at, data string) {
			if err := saves(p.T, p.d, at, data, 0, saver); err != nil {
				p.Fatal(err)
			}
		}},
	} {
		t.Run(one.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				const files = 6
				p, saved := play(t, t.TempDir()), time.Time{}
				p.c.with(func() { p.c.slow = 10 * time.Second })
				took := time.Duration(0)
				for i := range 60 {
					for n := range files {
						one.saves(p, fmt.Sprintf("open/state%d.json", n), fmt.Sprint("state ", i))
					}
					if i == 20 {
						saved = time.Now()
						p.writes(another, "open/Letter.txt", "dear all")
					}
					if i > 20 && took == 0 && p.c.has("open/Letter.txt") != "nothing" {
						took = time.Since(saved)
					}
					time.Sleep(5 * time.Second)
				}
				if took == 0 || took > 2*time.Minute {
					t.Errorf("the letter took %v, where 0 is for ever", took)
				}
				// The program still goes on.
				all := p.c.changes()
				for n := range files {
					at, times := fmt.Sprintf("put open/state%d.json", n), 0
					for _, what := range all {
						if what == at {
							times++
						}
					}
					if times < 5 {
						t.Errorf("%s: %d times in 5 minutes", at, times)
					}
				}
				time.Sleep(time.Hour)
				for n := range files {
					expect(t, "in the end", p.c.has(fmt.Sprintf("open/state%d.json", n)), "state 59")
				}
				stops(t, p.d)
			})
		})
	}
}

// TestSomebodyWaitsForWhatIsOnItsWay has a program rename a new file while that goes out. It waits for the end of that.
func TestSomebodyWaitsForWhatIsOnItsWay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := waitsStill(t)
		defer p.over()
		p.c.with(func() { p.c.slow = 10 * time.Second })
		p.writes(saver, "open/out/new.txt", "new")
		time.Sleep(5 * time.Second)
		began := time.Now()
		p.renames(saver, "open/out/new.txt", "open/out/plan.txt")
		t.Logf("the program waited for %v", time.Since(began))
		p.c.with(func() {
			if p.c.yields["open/out/new.txt"] {
				t.Error("the upload lets others go first, and the program waits for it")
			}
		})
	})
}

// TestTwoWaitForWhatIsOnItsWay has a program rename a new file while that goes out, and another one delete what it is a copy of. The first one
// gives up. The other one waits still, and so the upload goes on as one that somebody waits for.
func TestTwoWaitForWhatIsOnItsWay(t *testing.T) {
	const at, to = "open/in/old.txt", "open/out/old.txt"
	synctest.Test(t, func(t *testing.T) {
		p := waitsStill(t)
		defer p.over()
		f, _ := p.shows(saver, at)
		f.Done()
		p.c.with(func() { p.c.slow = 30 * time.Second })
		p.writes(saver, to, "old")
		o := p.d.out.Load()
		going := func() (busy, hurry bool) {
			o.mu.Lock()
			defer o.mu.Unlock()
			d := o.at(to)
			return d != nil && d.to != nil && d.to.busy, d != nil && !Yields(o.sends(d))
		}
		for busy := false; !busy; busy, _ = going() {
			time.Sleep(100 * time.Millisecond)
		}
		ctx, stop := context.WithCancel(p.by(another))
		gaveUp := make(chan error, 1)
		go func() { gaveUp <- p.d.Rename(ctx, to, "open/out/b.txt", false) }()
		time.Sleep(time.Second)
		if _, hurry := going(); !hurry {
			t.Error("one waits for it, and it lets others go first")
		}
		heard := make(chan error, 1)
		go func() { heard <- p.d.Remove(p.by(saver), at, nil) }()
		time.Sleep(time.Second)
		stop()
		<-gaveUp
		time.Sleep(500 * time.Millisecond)
		if busy, hurry := going(); !busy || len(heard) != 0 {
			t.Error("the other one does not wait for it")
		} else if !hurry {
			t.Error("the other one waits for it, and it lets others go first")
		}
		<-heard
	})
}

// seeing is a server that notes whether somebody waits for a listing when it is halfway.
type seeing struct {
	*cabinet
	yields []bool
	slowly time.Duration
}

func (c *seeing) List(ctx context.Context, p string) ([]Entry, error) {
	time.Sleep(c.slowly)
	c.yields = append(c.yields, Yields(ctx))
	return c.cabinet.List(ctx, p)
}

// TestSomebodyWaitsForAListing has a program open a folder while the drive lists it by itself, because it is in view.
func TestSomebodyWaitsForAListing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &seeing{cabinet: newCabinet(), slowly: 10 * time.Second}
		d := New(r, NewMemory(1<<20), nil, "x")
		go d.renew("open")
		time.Sleep(time.Second)
		began := time.Now()
		if _, err := d.List(t.Context(), "open"); err != nil {
			t.Fatal(err)
		}
		t.Logf("the program waited for %v", time.Since(began))
		if r.yields[0] {
			t.Error("the listing lets others go first, and the program waits for it")
		}
	})
}

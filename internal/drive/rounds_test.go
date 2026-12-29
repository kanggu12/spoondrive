package drive

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// busyTown is a town in which something happens while it answers. The test gets each question for the mark with marked, and each listing
// once it is made, but not yet there, with listed.
type busyTown struct {
	*town
	marks atomic.Pointer[func(ctx context.Context)]
	lists atomic.Pointer[func(ctx context.Context, p string)]
}

func (w *busyTown) marked(f func(ctx context.Context))           { w.marks.Store(&f) }
func (w *busyTown) listed(f func(ctx context.Context, p string)) { w.lists.Store(&f) }

func (w *busyTown) Mark(ctx context.Context) (Mark, error) {
	if f := w.marks.Load(); f != nil {
		(*f)(ctx)
	}
	return w.town.Mark(ctx)
}

func (w *busyTown) List(ctx context.Context, p string) ([]Entry, error) {
	all, err := w.town.List(ctx, p)
	if f := w.lists.Load(); f != nil {
		(*f)(ctx, p)
	}
	return all, err
}

// order keeps which folders were listed, and when.
type order struct {
	mu sync.Mutex
	of []string
	at []time.Time
}

func (o *order) add(p string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.of, o.at = append(o.of, p), append(o.at, time.Now())
}

func (o *order) take() (of []string, at []time.Time) {
	o.mu.Lock()
	defer o.mu.Unlock()
	of, at = o.of, o.at
	o.of, o.at = nil, nil
	return of, at
}

// TestRoundsAreUnattended looks at what goes out because of a window. None of that may ask anybody to sign in.
func TestRoundsAreUnattended(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := &busyTown{town: newTown()}
		w.put("a/one", 1)
		time.Sleep(time.Hour)
		d := New(w, NewMemory(1<<20), nil, "x")
		_, _ = d.List(t.Context(), "a")
		var asked order
		is := func(ctx context.Context, what string) {
			if asked.add(what); !IsUnattended(ctx) {
				t.Errorf("%s: somebody seems to wait for that", what)
			}
		}
		w.marked(func(ctx context.Context) { is(ctx, "mark") })
		w.listed(func(ctx context.Context, _ string) { is(ctx, "list") })
		v := d.Watch("a", func(bool) {})
		time.Sleep(time.Minute)
		w.put("a/two", 1)
		time.Sleep(time.Minute)
		if of, _ := asked.take(); !slices.Contains(of, "mark") || !slices.Contains(of, "list") {
			t.Errorf("it asked for %q", of)
		}
		over(v)
	})
}

// TestTwoChangesInOneSecond has a file saved twice in the same second, once before the listing is made and once after it. The server
// counts in seconds, and so its mark is the same after both.
func TestTwoChangesInOneSecond(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := &hastyTown{town: newTown()}
		w.put("a/one", 1)
		time.Sleep(time.Hour)
		d := New(w, NewMemory(1<<20), nil, "x")
		_, _ = d.List(t.Context(), "a")
		v := d.Watch("a", func(bool) {})
		time.Sleep(time.Minute)
		w.hasty.Store(true)
		time.Sleep(5 * time.Minute)
		if w.hasty.Load() {
			t.Fatal("it never came to that")
		}
		if all, _ := d.Shown("a"); len(all) != 1 || all[0].Size != 3 {
			t.Errorf("after five minutes there is %+v", all)
		}
		over(v)
	})
}

// hastyTown answers at once, and has two changes around one of its listings.
type hastyTown struct {
	*town
	hasty atomic.Bool
}

func (w *hastyTown) Mark(context.Context) (Mark, error) {
	if w.hasty.Load() {
		w.put("a/one", 2)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return Mark{len(w.items), w.changed.Truncate(time.Second), w.deleted.Truncate(time.Second), time.Now().Truncate(time.Second)}, nil
}

func (w *hastyTown) List(_ context.Context, p string) ([]Entry, error) {
	w.mu.Lock()
	all, err := w.in(p)
	w.mu.Unlock()
	if w.hasty.CompareAndSwap(true, false) {
		w.put("a/one", 3)
	}
	return all, err
}

// TestAListingFromBefore has a listing on its way that was made before a change and takes its time. The round that finds the change
// must not take that one for the new one.
func TestAListingFromBefore(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := &busyTown{town: newTown()}
		w.put("a/one", 1)
		time.Sleep(time.Hour)
		d := New(w, NewMemory(1<<20), nil, "x")
		_, _ = d.List(t.Context(), "a")
		v := d.Watch("a", func(bool) {})
		time.Sleep(time.Minute)
		var once atomic.Bool
		w.listed(func(context.Context, string) {
			if once.CompareAndSwap(false, true) {
				w.put("a/two", 1)
				time.Sleep(often + 5*time.Second)
			}
		})
		// A program wants the newest one, and does not wait for it that long.
		if _, err := d.Look(t.Context(), "a"); err != nil {
			t.Error(err)
		}
		time.Sleep(3 * often)
		if got := shownIn(t, d, "a"); !slices.Equal(got, []string{"one", "two"}) {
			t.Errorf("there is %q", got)
		}
		over(v)
	})
}

// TestManyWindows has more folders in view than one round lists again. The one that somebody has just touched comes first, and all have
// their turn.
func TestManyWindows(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const many = 3 * mostWatched
		w := &busyTown{town: newTown()}
		// Otherwise the names of everything tell which of them has something new.
		w.noCensus = errors.New("HTTP 500")
		name := func(i int) string { return fmt.Sprintf("many/%02d", i) }
		for i := range many {
			w.put(name(i)+"/file", 1)
		}
		time.Sleep(time.Hour)
		d := New(w, NewMemory(1<<20), nil, "x")
		var all []*Watched
		for i := range many {
			_, _ = d.List(t.Context(), name(i))
			all = append(all, d.Watch(name(i), func(bool) {}))
			time.Sleep(time.Second)
		}
		time.Sleep(3 * time.Minute)
		var asked order
		var rounds order
		w.listed(func(_ context.Context, p string) { asked.add(p) })
		w.marked(func(context.Context) { rounds.add("round") })
		all[5].Touch()
		for i := range many {
			w.put(name(i)+"/new", 1)
		}
		time.Sleep(4 * (often + mostWatched*time.Second))
		of, at := asked.take()
		_, starts := rounds.take()
		if len(of) == 0 || of[0] != name(5) {
			t.Errorf("the first ones are %q", of[:min(3, len(of))])
		}
		for i, start := range starts {
			n := 0
			for _, one := range at {
				if !one.Before(start) && (i+1 == len(starts) || one.Before(starts[i+1])) {
					n++
				}
			}
			if n > mostWatched {
				t.Errorf("round %d has %d listings", i, n)
			}
		}
		for i := range many {
			if got := shownIn(t, d, name(i)); len(got) != 2 {
				t.Errorf("in %s there is %q", name(i), got)
			}
		}
		over(all...)
	})
}

// TestALongListing has a folder in view that takes the server long, in a library in which much is going on.
func TestALongListing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const long = 6 * time.Second
		w := &busyTown{town: newTown()}
		w.put("a/one", 1)
		time.Sleep(time.Hour)
		d := New(w, NewMemory(1<<20), nil, "x")
		var asked order
		w.listed(func(_ context.Context, p string) { time.Sleep(long); asked.add(p) })
		_, _ = d.List(t.Context(), "a")
		v := d.Watch("a", func(bool) {})
		stop := make(chan struct{})
		go func() {
			for i := range 1 << 20 {
				select {
				case <-stop:
					return
				case <-time.After(3 * time.Second):
					// Each listing has something new.
					w.put("a/one", int64(i+2))
				}
			}
		}()
		time.Sleep(2 * time.Minute)
		asked.take()
		time.Sleep(10 * time.Minute)
		// The server works on it for no more than a tenth of the time.
		if of, _ := asked.take(); len(of) > int(10*time.Minute/(share*long)) {
			t.Errorf("in ten minutes it was listed %d times", len(of))
		}
		close(stop)
		over(v)
	})
}

// TestHeardAtOnce changes a folder from here while it is in view. The window hears of that when it happens, and not a round later.
func TestHeardAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		c.save("open/Other.txt", "other")
		d, _ := bench(t, c, t.TempDir())
		d.names(t, "open")
		time.Sleep(time.Minute)
		d.names(t, "open")
		time.Sleep(time.Second)
		d.names(t, "open")
		var e ear
		v := d.Watch("open", e.hear)
		time.Sleep(time.Second)
		for _, one := range []struct {
			what string
			do   func() error
		}{
			{"deleted", func() error { return d.Remove(t.Context(), "open/Plan.txt", nil) }},
			{"moved", func() error { return d.Rename(t.Context(), "open/Other.txt", "open/New name.txt", false) }},
		} {
			e.heard()
			if err := one.do(); err != nil {
				t.Fatal(err)
			}
			if times, _ := e.heard(); times == 0 {
				t.Errorf("%s: nobody heard of it", one.what)
			}
		}
		if got := shownIn(t, d, "open"); !slices.Equal(got, []string{"New name.txt"}) {
			t.Errorf("there is %q", got)
		}
		over(v)
		finish(t, d)
	})
}

// TestAFolderThatWaitsInView has a window on a folder that was made here, while the server does not have it yet.
func TestAFolderThatWaitsInView(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		d := desk(t, c, t.TempDir())
		d.names(t, "open")
		c.with(func() {
			c.fail = func(what, _ string) error {
				if what == "folder" {
					return ErrOffline
				}
				return nil
			}
		})
		if _, err := d.Mkdir(t.Context(), "open/in"); err != nil {
			t.Fatal(err)
		}
		var e ear
		v := d.Watch("open/in", e.hear)
		time.Sleep(5 * time.Minute)
		if _, gone := e.heard(); gone != 0 {
			t.Error("the window hears that the folder is gone")
		}
		if got := shownIn(t, d, "open/in"); len(got) != 0 {
			t.Errorf("there is %q", got)
		}
		c.with(func() { c.fail = nil })
		time.Sleep(2 * time.Minute)
		c.save("open/in/New.txt", "new")
		time.Sleep(time.Minute)
		if got := shownIn(t, d, "open/in"); !slices.Equal(got, []string{"New.txt"}) {
			t.Errorf("there is %q", got)
		}
		over(v)
		finish(t, d)
	})
}

// TestLookBesideAnotherProgram has a person list a folder while another program goes through many others.
func TestLookBesideAnotherProgram(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const walker, person = 1, 2
		w := newTown()
		w.put("a/one", 1)
		name := func(i int) string { return fmt.Sprintf("many/%02d", i) }
		for i := range 60 {
			w.put(name(i)+"/file", 1)
		}
		d := New(w, NewMemory(1<<20), nil, "x")
		all := func(who func(i int) int) time.Duration {
			began := time.Now()
			for i := range 60 {
				if _, err := d.Look(By(t.Context(), who(i)), name(i)); err != nil {
					t.Error(err)
				}
			}
			return time.Since(began)
		}
		_, _ = d.Look(t.Context(), "a")
		all(func(int) int { return walker })
		time.Sleep(5 * time.Minute)
		w.put("a/two", 1)
		time.Sleep(time.Second)
		all(func(int) int { return walker })
		if got, err := d.Look(By(t.Context(), person), "a"); err != nil || len(got) != 2 {
			t.Errorf("there is %v %v", got, err)
		}
		time.Sleep(5 * time.Minute)
		// A script that starts another program for each folder does not wait 60 times.
		if took := all(func(i int) int { return 100 + i }); took > mostWait*time.Second {
			t.Errorf("60 programs took %s", took)
		}
		time.Sleep(time.Minute)
	})
}

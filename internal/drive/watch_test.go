package drive

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// ear hears what is said about a folder.
type ear struct {
	mu   sync.Mutex
	at   []time.Time
	gone int
}

func (e *ear) hear(gone bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if gone {
		e.gone++
		return
	}
	e.at = append(e.at, time.Now())
}

// heard returns how often it heard something since the last call, and how often that a folder is gone.
func (e *ear) heard() (times, gone int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	times, gone = len(e.at), e.gone
	e.at, e.gone = nil, 0
	return times, gone
}

// over stops looking, and waits for what is under way.
func over(all ...*Watched) {
	for _, v := range all {
		v.Stop()
	}
	time.Sleep(10 * time.Second)
}

func shownIn(t *testing.T, d *Drive, p string) (names []string) {
	t.Helper()
	all, there := d.Shown(p)
	if !there {
		return []string{"(unknown)"}
	}
	for _, e := range all {
		names = append(names, e.Name)
	}
	slices.Sort(names)
	return names
}

// TestWatch has a folder in view while others change the library.
func TestWatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newTown()
		w.put("a/one", 1)
		w.put("b/two", 2)
		time.Sleep(time.Hour)
		d := New(w, NewMemory(1<<20), nil, "x")
		if _, err := d.List(t.Context(), "a"); err != nil {
			t.Fatal(err)
		}
		var e ear
		v := d.Watch("a", e.hear)
		time.Sleep(time.Minute)
		// How the library stood when the folder was listed is not known, and so it is listed once more.
		if got := w.counts(); got != [4]int{2, 5, 0, 0} {
			t.Errorf("in the first minute it asked %v", got)
		}
		e.heard()

		w.put("a/three", 3)
		began := time.Now()
		time.Sleep(12 * time.Second)
		if got := shownIn(t, d, "a"); !slices.Equal(got, []string{"one", "three"}) {
			t.Errorf("after 12 seconds there is %q", got)
		}
		e.mu.Lock()
		if len(e.at) == 0 || e.at[0].Sub(began) > 12*time.Second {
			t.Errorf("heard at %v", e.at)
		}
		e.mu.Unlock()
		w.remove("a/one")
		time.Sleep(12 * time.Second)
		if got := shownIn(t, d, "a"); !slices.Equal(got, []string{"three"}) {
			t.Errorf("after it was deleted there is %q", got)
		}
		time.Sleep(time.Minute)
		e.heard()
		w.counts()

		// While nothing changes nobody lists anything, and nobody ever reads the names of the whole library.
		time.Sleep(5 * time.Minute)
		if got := w.counts(); got[0] != 0 || got[1] < 25 || got[1] > 31 || got[2] != 0 || got[3] != 0 {
			t.Errorf("in five quiet minutes it asked %v", got)
		}
		if times, gone := e.heard(); times != 0 || gone != 0 {
			t.Errorf("nothing changed, and it said so %d times, and %d times that it is gone", times, gone)
		}
		v.Stop()
		time.Sleep(time.Minute)
		if got := w.counts(); got != [4]int{} {
			t.Errorf("nobody looks, and it asked %v", got)
		}
	})
}

// TestWatchSoon has somebody else save files at any moment after a folder was opened. All of them are there soon.
func TestWatchSoon(t *testing.T) {
	for after := range 45 {
		synctest.Test(t, func(t *testing.T) {
			w := newTown()
			w.put("a/one", 1)
			time.Sleep(time.Hour)
			d := New(w, NewMemory(1<<20), nil, "x")
			_, _ = d.List(t.Context(), "a")
			var e ear
			v := d.Watch("a", e.hear)
			defer over(v)
			time.Sleep(time.Duration(after)*time.Second + 300*time.Millisecond)
			w.put("a/two", 1)
			for began := time.Now(); !slices.Contains(shownIn(t, d, "a"), "two"); time.Sleep(100 * time.Millisecond) {
				if time.Since(began) > 21*time.Second {
					t.Fatalf("saved after %d seconds, and 21 seconds later it is not there", after)
				}
			}
		})
	}
}

// TestWatchCalm leaves a window open for a day.
func TestWatchCalm(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newTown()
		w.put("a/one", 1)
		time.Sleep(time.Hour)
		d := New(w, NewMemory(1<<20), nil, "x")
		var e ear
		v := d.Watch("a", e.hear)
		defer over(v)
		time.Sleep(4 * time.Hour)
		w.counts()
		time.Sleep(20 * time.Hour)
		if got := w.counts(); got[0] != 0 || got[1] > 20*13 {
			t.Errorf("in the 20 hours after that it asked %v", got)
		}
		// Somebody comes back, and need not wait for five minutes.
		w.put("a/new", 1)
		v.Touch()
		time.Sleep(3 * time.Second)
		if got := shownIn(t, d, "a"); !slices.Equal(got, []string{"new", "one"}) {
			t.Errorf("3 seconds after somebody came back there is %q", got)
		}
	})
}

// TestWatchBusy has a library in which somebody always changes something, but not in the folder.
func TestWatchBusy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newTown()
		w.put("a/one", 1)
		time.Sleep(time.Hour)
		d := New(w, NewMemory(1<<20), nil, "x")
		var e ear
		var all []*Watched
		for i := range 20 {
			w.put(fmt.Sprintf("many/%02d/file", i), 1)
			all = append(all, d.Watch(fmt.Sprintf("many/%02d", i), e.hear))
		}
		v := d.Watch("a", e.hear)
		stop := make(chan struct{})
		go func() {
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				case <-time.After(3 * time.Second):
					w.put("elsewhere/x", int64(i))
				}
			}
		}()
		time.Sleep(5 * time.Minute)
		w.counts()
		time.Sleep(5 * time.Minute)
		// The names of everything say that nothing is new in the folders, and nobody asks for them more often than twice in a minute.
		if got := w.counts(); got[0] > 20 || got[2] > 10 {
			t.Errorf("in five busy minutes it asked %v", got)
		}
		w.put("a/two", 1)
		// A folder in which nothing was new for long waits up to 80 seconds for its turn, and nobody has touched this one for ten minutes: then
		// there are 30 more between two questions.
		for began := time.Now(); !slices.Equal(shownIn(t, d, "a"), []string{"one", "two"}); time.Sleep(time.Second) {
			if time.Since(began) > 2*time.Minute {
				t.Errorf("after two minutes there is %q", shownIn(t, d, "a"))
				break
			}
		}
		// The one in front does not wait for its turn.
		w.put("a/three", 1)
		v.Touch()
		time.Sleep(20 * time.Second)
		if got := shownIn(t, d, "a"); !slices.Equal(got, []string{"one", "three", "two"}) {
			t.Errorf("in the folder in front there is %q", got)
		}
		close(stop)
		over(append(all, v)...)
	})
}

// TestWatchSignedOut leaves a window open while nobody is signed in, or the server is away.
func TestWatchSignedOut(t *testing.T) {
	for _, why := range []error{ErrSignedOut, ErrOffline} {
		synctest.Test(t, func(t *testing.T) {
			w := newTown()
			w.put("a/one", 1)
			time.Sleep(time.Hour)
			d := New(w, NewMemory(1<<20), nil, "x")
			var e ear
			v := d.Watch("a", e.hear)
			defer over(v)
			time.Sleep(time.Minute)
			w.counts()
			e.heard()
			w.broken(why)
			w.put("a/two", 1)
			time.Sleep(5 * time.Minute)
			if got := w.counts(); got[0] != 0 || got[1] > 11 {
				t.Errorf("%v: in five minutes it asked %v", why, got)
			}
			if times, gone := e.heard(); times != 0 || gone != 0 {
				t.Errorf("%v: it said %d times that something is new, and %d times that it is gone", why, times, gone)
			}
			w.broken(nil)
			time.Sleep(35 * time.Second)
			if got := shownIn(t, d, "a"); !slices.Equal(got, []string{"one", "two"}) {
				t.Errorf("%v: half a minute after it came back there is %q", why, got)
			}
		})
	}
}

// TestWatchGone deletes the folder that somebody has in view.
func TestWatchGone(t *testing.T) {
	// A program finds the folder at any moment between two rounds.
	for after := range 12 {
		t.Run(fmt.Sprint(after), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) { goneTwice(t, time.Duration(after)*7*time.Second) })
		})
	}
}

func goneTwice(t *testing.T, after time.Duration) {
	w := newTown()
	w.put("a/one", 1)
	time.Sleep(time.Hour)
	d := New(w, NewMemory(1<<20), nil, "x")
	var e ear
	v := d.Watch("a", e.hear)
	defer over(v)
	time.Sleep(time.Minute)
	e.heard()
	w.remove("a/one")
	w.remove("a")
	time.Sleep(12 * time.Second)
	if _, gone := e.heard(); gone != 0 {
		t.Error("it was missing once, and that can be a mistake")
	}
	time.Sleep(5*time.Minute + after)
	if _, gone := e.heard(); gone != 1 {
		t.Errorf("it said %d times that the folder is gone", gone)
	}
	// A program finds it again before the next round does, and a little later it is gone once more.
	w.put("a/one", 1)
	if all, err := d.List(t.Context(), "a"); err != nil || len(all) != 1 {
		t.Errorf("there is %v %v again", all, err)
	}
	w.remove("a/one")
	w.remove("a")
	time.Sleep(5 * time.Minute)
	if _, gone := e.heard(); gone != 1 {
		t.Errorf("the second time it said %d times that the folder is gone", gone)
	}
}

// TestPicture has a program that shows a folder and lists it again when it hears of news, as Explorer does.
func TestPicture(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newTown()
		w.put("a/one", 1)
		d := New(w, NewMemory(1<<20), nil, "x")
		var mu sync.Mutex
		began := time.Now()
		var told []string
		x := d.Picture("a", time.Second, func(n News) Heard {
			mu.Lock()
			defer mu.Unlock()
			told = append(told, fmt.Sprintf("%d gone, %d came, %d changed, all %v after %s", len(n.Gone), len(n.Came), len(n.Changed), n.All, time.Since(began)))
			return Heard{Seen: true}
		})
		heard := func(want ...string) {
			t.Helper()
			synctest.Wait()
			mu.Lock()
			defer mu.Unlock()
			if !slices.Equal(told, want) {
				t.Errorf("it was told %q, and not %q", told, want)
			}
			told = nil
		}
		inView := false
		gave := func() bool {
			all, _ := d.List(t.Context(), "a")
			mu.Lock()
			defer mu.Unlock()
			began = time.Now()
			return x.Gave(all, inView)
		}
		if !gave() {
			t.Error("nobody has told it to look")
		}
		x.Look()
		time.Sleep(time.Minute)
		heard()

		// The news come while the program could still get the old listing, and once more meanwhile.
		w.put("a/two", 1)
		w.put("a/one", 2)
		gave()
		d.renew("a")
		x.Look()
		time.Sleep(100 * time.Millisecond)
		x.Look()
		heard()
		time.Sleep(time.Second)
		heard("0 gone, 1 came, 1 changed, all false after 1s")
		if gave() {
			t.Error("it has listed the folder because it was told to")
		}
		time.Sleep(time.Minute)
		if x.Look(); !gave() {
			t.Error("a person has it listed again after a minute")
		}
		time.Sleep(time.Minute)
		heard()

		// Another window of the same program gets the new listing, and this one has to hear of it all the same.
		w.put("a/two", 5)
		d.renew("a")
		inView = true
		gave()
		x.Look()
		time.Sleep(time.Minute)
		heard("0 gone, 0 came, 1 changed, all false after 1s")

		x.Gone(func(was []Entry) {
			if len(was) != 2 {
				t.Errorf("%d things went with the folder", len(was))
			}
		})
		// It was a mistake, and all of it is there.
		began = time.Now()
		x.Look()
		time.Sleep(time.Minute)
		heard("0 gone, 2 came, 0 changed, all false after 0s")

		// Windows answered a program out of what another one had asked for, and nobody here knows with what.
		x = d.Picture("a", time.Second, x.tell)
		began = time.Now()
		x.Look()
		time.Sleep(time.Minute)
		heard("0 gone, 0 came, 0 changed, all true after 1s")
		x.Look()
		time.Sleep(time.Minute)
		heard()
	})
}

// TestWatchOld opens a folder that was listed some minutes ago. The old listing comes at once, and the news of the new one after it,
// with no question more than without anybody who looks.
func TestWatchOld(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newTown()
		w.put("a/one", 1)
		d := New(w, NewMemory(1<<20), nil, "x")
		_, _ = d.List(t.Context(), "a")
		time.Sleep(5 * time.Minute)
		w.put("a/two", 1)
		var e ear
		v := d.Watch("a", e.hear)
		defer over(v)
		w.counts()
		if all, err := d.List(t.Context(), "a"); err != nil || len(all) != 1 {
			t.Errorf("at once there is %v %v", all, err)
		}
		time.Sleep(2 * time.Second)
		if got := shownIn(t, d, "a"); !slices.Equal(got, []string{"one", "two"}) {
			t.Errorf("2 seconds later there is %q", got)
		}
		if times, _ := e.heard(); times != 1 {
			t.Errorf("it was told %d times", times)
		}
		if got := w.counts(); got != [4]int{1, 0, 0, 0} {
			t.Errorf("it asked %v", got)
		}
	})
}

// TestUnattended is what tells the server's side that nobody waits.
func TestUnattended(t *testing.T) {
	if IsUnattended(t.Context()) || !IsUnattended(Unattended(context.Background())) {
		t.Error("it is not told apart")
	}
}

// TestDifference compares two listings as a person does.
func TestDifference(t *testing.T) {
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	was := []Entry{{Name: "stays", Size: 1, Modified: at, ETag: "1"}, {Name: "goes"}, {Name: "grows", Size: 1, Modified: at}, {Name: "turns"}, {Name: "sub", Folder: true, Modified: at}, {Name: "case.txt"}}
	now := []Entry{{Name: "stays", Size: 1, Modified: at.In(time.FixedZone("", 3600)), ETag: "2"}, {Name: "grows", Size: 2, Modified: at}, {Name: "turns", Folder: true}, {Name: "sub", Folder: true}, {Name: "Case.txt"}, {Name: "new"}}
	gone, came, changed := Difference(was, now)
	names := func(all []Entry) (n []string) {
		for _, e := range all {
			n = append(n, e.Name)
		}
		slices.Sort(n)
		return n
	}
	if got := names(gone); !slices.Equal(got, []string{"case.txt", "goes", "turns"}) {
		t.Errorf("gone: %q", got)
	}
	if got := names(came); !slices.Equal(got, []string{"Case.txt", "new", "turns"}) {
		t.Errorf("came: %q", got)
	}
	if got := names(changed); !slices.Equal(got, []string{"grows"}) {
		t.Errorf("changed: %q", got)
	}
	if a, b, c := Difference(now, now); a != nil || b != nil || c != nil {
		t.Errorf("the same twice: %v %v %v", a, b, c)
	}
}

// TestLook lists a folder that was listed some minutes ago, for a program that hears no news.
func TestLook(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newTown()
		w.put("a/one", 1)
		for i := range 20 {
			w.put(fmt.Sprintf("many/%02d/file", i), 1)
		}
		d := New(w, NewMemory(1<<20), nil, "x")
		all := func(d *Drive) {
			_, _ = d.Look(t.Context(), "a")
			for i := range 20 {
				_, _ = d.Look(t.Context(), fmt.Sprintf("many/%02d", i))
			}
		}
		all(d)
		time.Sleep(5 * time.Minute)
		w.put("a/two", 1)
		began := time.Now()
		if got, err := d.Look(t.Context(), "a"); err != nil || len(got) != 2 {
			t.Errorf("there is %v %v", got, err)
		}
		if took := time.Since(began); took > time.Second {
			t.Errorf("it took %s", took)
		}
		time.Sleep(3 * time.Minute)
		// Whoever goes through all of them waits once.
		began = time.Now()
		all(d)
		if took := time.Since(began); took > time.Second {
			t.Errorf("21 folders took %s", took)
		}
		time.Sleep(time.Minute)
		// Without a server the old one does, and nobody waits for long.
		w.broken(ErrOffline)
		began = time.Now()
		if got, err := d.Look(t.Context(), "a"); err != nil || len(got) != 2 {
			t.Errorf("with the server away there is %v %v", got, err)
		}
		if took := time.Since(began); took > enough {
			t.Errorf("with the server away it took %s", took)
		}
		time.Sleep(10 * time.Second)
	})
}

// TestNobodyHasSeenTheNewVersion deletes a file that somebody else has saved long ago, by the clock of the drive. No program here has
// got to know that, because the listing with it came behind the scenes. Whoever hears of it and tries again means that version.
func TestNobodyHasSeenTheNewVersion(t *testing.T) {
	const p = "open/Plan.txt"
	for _, how := range []string{"in view", "listed", "told"} {
		t.Run(how, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := newCabinet()
				d, _ := bench(t, c, t.TempDir())
				all, err := d.Look(t.Context(), "open")
				if err != nil {
					t.Fatal(err)
				}
				tell := func(News) Heard { return Heard{Seen: how == "told"} }
				x := d.Picture("open", time.Second, tell)
				x.Gave(all, false)
				var w *Watched
				if how != "listed" {
					w = d.Watch("open", func(bool) { x.Look() })
				}
				time.Sleep(time.Minute)
				c.save(p, "the second plan")
				if how == "listed" {
					// This one still gets the old listing, and the new one comes a moment later.
					if _, err := d.List(t.Context(), "open"); err != nil {
						t.Fatal(err)
					}
				}
				time.Sleep(25 * time.Second)
				del := func() error {
					e, err := d.MayRemove(t.Context(), p)
					if err != nil {
						return err
					}
					return d.Remove(t.Context(), p, &e)
				}
				if how != "told" {
					if n, there := d.latest(p); !there || !n.at.IsZero() {
						t.Errorf("it is news since %s, %v", n.at, there)
					}
					cannot(t, "nobody has seen it", del(), ErrBusy)
					expect(t, "the bin", c.thrown(), []string{})
					time.Sleep(justNow)
				}
				if err := del(); err != nil {
					t.Error(err)
				}
				expect(t, "the bin after that", c.thrown(), []string{p + ": the second plan"})
				if w != nil {
					over(w)
				}
				finish(t, d)
			})
		})
	}
}

// TestSeveralNewVersions has two versions come behind the scenes. A program that has read the first one of all is not asked about the
// second: neither is what it has on the screen. A file that went and came again is another one.
func TestSeveralNewVersions(t *testing.T) {
	entry := func(id, version int, size int64) Entry {
		return Entry{Name: "a", Size: size, ETag: fmt.Sprintf(`"{%d},%d"`, id, version), Modified: time.Unix(int64(version), 0)}
	}
	listing := func(before *folder, all ...Entry) *folder {
		f := &folder{}
		f.fill(all)
		f.compare(before)
		return f
	}
	first := listing(nil, entry(1, 1, 1))
	third := listing(listing(first, entry(1, 2, 2)), entry(1, 3, 3))
	if n, there := third.news["a"]; !there || !n.at.IsZero() || !alike(n.was, entry(1, 1, 1)) {
		t.Errorf("the third is news after %+v, %v", n.was, there)
	}
	again := listing(listing(first), entry(2, 1, 1))
	if n, there := again.news["a"]; !there || !alike(n.was, entry(1, 1, 1)) {
		t.Errorf("another file with the name is news after %+v, %v", n.was, there)
	}
	if n, there := listing(first, entry(1, 1, 1)).news["a"]; there {
		t.Errorf("the same is news after %+v", n.was)
	}
}

// TestLookIsSlow goes through many folders on a server that takes its time.
func TestLookIsSlow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := &slowTown{town: newTown()}
		for i := range 60 {
			w.put(fmt.Sprintf("many/%02d/file", i), 1)
		}
		d := New(w, NewMemory(1<<20), nil, "x")
		const work = lone + 100*time.Millisecond
		all := func() time.Duration {
			began := time.Now()
			for i := range 60 {
				if _, err := d.Look(t.Context(), fmt.Sprintf("many/%02d", i)); err != nil {
					t.Error(err)
				}
				// The program does something with what is in there.
				time.Sleep(work)
			}
			return time.Since(began) - 60*work
		}
		all()
		time.Sleep(3 * time.Minute)
		w.takes = time.Minute
		// It tries again now and then on this way of more than a minute.
		if took := all(); took > 4*enough {
			t.Errorf("60 folders took %s", took)
		}
		time.Sleep(5 * time.Minute)
	})
}

// slowTown answers a listing after a while.
type slowTown struct {
	*town
	takes time.Duration
}

func (w *slowTown) List(ctx context.Context, p string) ([]Entry, error) {
	time.Sleep(w.takes)
	return w.town.List(ctx, p)
}

// TestWatchFails looks at a folder that the server does not show any more.
func TestWatchFails(t *testing.T) {
	for _, why := range []error{ErrDenied, ErrNotFound, errors.New("the server answered HTTP 500")} {
		t.Run(why.Error(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := &closedTown{town: newTown()}
				w.put("a/one", 1)
				time.Sleep(time.Hour)
				d := New(w, NewMemory(1<<20), nil, "x")
				_, _ = d.List(t.Context(), "a")
				v := d.Watch("a", func(bool) {})
				time.Sleep(time.Minute)
				w.why.Store(&why)
				w.put("elsewhere/x", 1)
				time.Sleep(8 * time.Minute)
				if n := w.refused.Load(); n < 2 || n > 10 {
					t.Errorf("in 8 minutes it asked %d times", n)
				}
				over(v)
			})
		})
	}
}

// closedTown refuses all listings once why is set.
type closedTown struct {
	*town
	why     atomic.Pointer[error]
	refused atomic.Int32
}

func (w *closedTown) List(ctx context.Context, p string) ([]Entry, error) {
	if why := w.why.Load(); why != nil {
		w.refused.Add(1)
		return nil, *why
	}
	return w.town.List(ctx, p)
}

// TestWatchClosed turns a library off while its folders are being listed. Nothing of it stays here.
func TestWatchClosed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newTown()
		var all []*Watched
		for i := range 6 {
			w.put(fmt.Sprintf("many/%02d/file", i), 1)
		}
		time.Sleep(time.Hour)
		copies, err := OpenCopies(t.TempDir(), 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		d := New(w, NewMemory(1<<20), copies, "x")
		for i := range 6 {
			all = append(all, d.Watch(fmt.Sprintf("many/%02d", i), func(bool) {}))
		}
		// In the middle of the first round.
		time.Sleep(often + 1500*time.Millisecond)
		d.Close()
		copies.Clear()
		w.counts()
		time.Sleep(20 * time.Second)
		// One was on its way.
		if got := w.counts(); got[0] > 1 {
			t.Errorf("it asked for %d listings after that", got[0])
		}
		for i := range 6 {
			if p := fmt.Sprintf("many/%02d", i); copies.Has(d.listing(p)) || d.known(p) != nil {
				t.Errorf("%s is still here", p)
			}
		}
		over(all...)
	})
}

// TestWatchJoined has a program want the listing that was asked for only because of a window. The sign-in has ended.
func TestWatchJoined(t *testing.T) {
	for _, after := range []time.Duration{100 * time.Millisecond, 590 * time.Millisecond, 690 * time.Millisecond, time.Second} {
		t.Run(after.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := &signedOutTown{town: newTown()}
				w.put("a/one", 1)
				time.Sleep(time.Hour)
				d := New(w, NewMemory(1<<20), nil, "x")
				w.out.Store(true)
				v := d.Watch("a", func(bool) {})
				// The first question takes 0.2 seconds, and the listing 0.5 after that.
				time.Sleep(often + 200*time.Millisecond + after)
				if all, err := d.List(t.Context(), "a"); err != nil || len(all) != 1 {
					t.Errorf("a program that waits gets %v %v", all, err)
				}
				over(v)
			})
		})
	}
}

// signedOutTown has a sign-in that has ended, and gets a new one when somebody waits.
type signedOutTown struct {
	*town
	out atomic.Bool
}

func (w *signedOutTown) List(ctx context.Context, p string) ([]Entry, error) {
	time.Sleep(500 * time.Millisecond)
	if w.out.Load() {
		if IsUnattended(ctx) {
			// It is over, and the answer is still on its way.
			time.Sleep(200 * time.Millisecond)
			return nil, ErrSignedOut
		}
		w.out.Store(false)
	}
	return w.town.List(ctx, p)
}

// TestWatchIsNoAttempt has a question that went out because of a window end without an answer, as the sign-in is over. A program that
// comes a moment later is asked for a new one all the same.
func TestWatchIsNoAttempt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := &signedOutTown{town: newTown()}
		w.put("a/one", 1)
		time.Sleep(time.Hour)
		d := New(w, NewMemory(1<<20), nil, "x")
		_, _ = d.List(t.Context(), "a")
		time.Sleep(recent + time.Minute)
		w.out.Store(true)
		v := d.Watch("a", func(bool) {})
		time.Sleep(often + 2*time.Second)
		if !w.out.Load() {
			t.Error("somebody was asked to sign in because of a window")
		}
		if _, err := d.List(t.Context(), "a"); err != nil || w.out.Load() {
			t.Errorf("the program gets %v, and the sign-in is over: %v", err, w.out.Load())
		}
		over(v)
	})
}

// TestNewsInTheMiddleOfAMove saves as an editor does, and looks at the folder at each piece of news. The clock is the real one, since
// what counts here is what happens at the same time.
func TestNewsInTheMiddleOfAMove(t *testing.T) {
	const p, old = "open/Plan.txt", "open/Plan.old"
	for n := range 150 {
		c := newCabinet()
		copies, err := OpenCopies(t.TempDir(), 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		d := New(c, NewMemory(1<<20), copies, "x")
		if err := d.Allow([]string{"open"}, t.TempDir(), func(string, ...any) {}); err != nil {
			t.Fatal(err)
		}
		d.AllowDeleting([]string{"open"})
		_, _ = d.List(t.Context(), "open")
		w := d.Watch("open", func(bool) { go d.Shown("open") })
		if err := d.Rename(By(t.Context(), another), p, old, true); err != nil {
			t.Fatal(err)
		}
		// The next listing, as it comes for a window.
		d.mu.Lock()
		next := d.start("open")
		d.mu.Unlock()
		<-next.done
		f, err := d.Create(By(t.Context(), saver), "open/~WRD0000.tmp", true)
		if err != nil {
			t.Fatal(err)
		}
		put(t, f, "edited")
		shut(t, f)
		err = d.Rename(By(t.Context(), saver), old, "open/~WRL0001.tmp", true)
		w.Stop()
		_ = d.Allow(nil, "", t.Logf)
		if err != nil {
			t.Fatalf("round %d: the backup cannot be put away: %v", n, err)
		}
	}
}

// TestAwake has a window stand open overnight while the computer sleeps. The next question would come after minutes.
func TestAwake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newTown()
		w.put("a/one", 1)
		d := New(w, NewMemory(1<<20), nil, "x")
		if _, err := d.List(t.Context(), "a"); err != nil {
			t.Fatal(err)
		}
		var e ear
		v := d.Watch("a", e.hear)
		// Nobody touches it, and the server is asked every 5 minutes by then. In the end it is away.
		time.Sleep(4*time.Hour + time.Minute)
		w.broken(ErrOffline)
		time.Sleep(6 * time.Minute)
		w.broken(nil)
		w.put("a/two", 2)
		d.Awake()
		time.Sleep(3 * time.Second)
		if got := shownIn(t, d, "a"); !slices.Equal(got, []string{"one", "two"}) {
			t.Errorf("3 seconds after it woke there is %q", got)
		}
		over(v)
		// With nobody looking there is nothing to do.
		w.counts()
		d.Awake()
		time.Sleep(time.Minute)
		if got := w.counts(); got != [4]int{} {
			t.Errorf("nobody looks, and it asked %v", got)
		}
	})
}

// TestPictureThatMissesSome has some of the news not arrive. They come again until they do, and only what has arrived counts as seen.
func TestPictureThatMissesSome(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, d, _ := inOffice(t)
		defer finish(t, d)
		d.Brake = &counter{}
		d.AllowDeleting([]string{"open"})
		for _, name := range []string{"gone", "told", "missed"} {
			c.save("open/"+name, "one")
		}
		var mu sync.Mutex
		var told []string
		misses := map[string]bool{"gone": true, "missed": true, "new": true}
		x := d.Picture("open", 0, func(n News) Heard {
			mu.Lock()
			defer mu.Unlock()
			for _, e := range slices.Concat(n.Gone, n.Came, n.Changed) {
				told = append(told, e.Name)
			}
			return Heard{Seen: true, Missed: maps.Clone(misses)}
		})
		hears := func(want ...string) {
			t.Helper()
			x.Look()
			synctest.Wait()
			mu.Lock()
			defer mu.Unlock()
			if slices.Sort(told); !slices.Equal(told, want) {
				t.Errorf("it was told %q, and not %q", told, want)
			}
			told = nil
		}
		all, _ := d.List(t.Context(), "open")
		x.Gave(all, false)
		hears()
		c.remove("open/gone")
		c.save("open/told", "another")
		c.save("open/missed", "another")
		c.save("open/new", "one")
		time.Sleep(time.Minute)
		_, _ = d.renew("open")
		hears("gone", "missed", "new", "told")
		hears("gone", "missed", "new")
		// What a person has seen only now is not what they delete.
		time.Sleep(justNow + time.Second)
		if err := d.Remove(t.Context(), "open/told", nil); err != nil {
			t.Errorf("a version that a person has heard of: %v", err)
		}
		if err := d.Remove(t.Context(), "open/missed", nil); err == nil {
			t.Error("a version that nobody has heard of was deleted")
		}
		x.Did("told")
		mu.Lock()
		clear(misses)
		mu.Unlock()
		hears("gone", "missed", "new")
		hears()
	})
}

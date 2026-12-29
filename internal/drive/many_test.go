package drive

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"path"
	"slices"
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
			if longest > one.most || c[0]+c[2] > one.requests || c[3] > 0 {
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

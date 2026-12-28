package drive

import (
	"errors"
	"fmt"
	"testing"
	"testing/synctest"
	"time"
)

// TestLookupOfANewFile has a program ask for a file by its path that somebody else has just saved.
func TestLookupOfANewFile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newTown()
		w.put("a/one", 1)
		d := New(w, NewMemory(1<<20), nil, "x")
		if _, err := d.List(t.Context(), "a"); err != nil {
			t.Fatal(err)
		}
		for i, ago := range []time.Duration{31 * time.Second, 5 * time.Minute, 20 * time.Minute, 9 * time.Hour} {
			time.Sleep(ago)
			name := fmt.Sprintf("a/new %d", i)
			w.put(name, 7)
			w.counts()
			began := time.Now()
			if e, err := d.Lookup(t.Context(), name); err != nil || e.Size != 7 {
				t.Errorf("%s after the listing: %v %v", ago, e, err)
			}
			if took := time.Since(began); took > time.Second {
				t.Errorf("%s after the listing it took %s", ago, took)
			}
			// One request finds it, and the next name costs none.
			_, _ = d.Lookup(t.Context(), "a/missing")
			synctest.Wait()
			if got := w.counts(); got[0] != 1 {
				t.Errorf("%s after the listing it asked %v", ago, got)
			}
		}
		// What is known comes at once, however old it is.
		time.Sleep(5 * time.Minute)
		began := time.Now()
		if _, err := d.Lookup(t.Context(), "a/one"); err != nil || time.Since(began) != 0 {
			t.Errorf("%v after %s", err, time.Since(began))
		}
		time.Sleep(time.Minute)
		// So does the answer about names that programs ask for everywhere, and about one that is written in another way.
		for _, name := range []string{"a/desktop.ini", "a/Thumbs.db", "a/.git", "a/~$one", "a/ONE", "a/~WRD0001.tmp", "a/7B3C1A00", "a/one~", "a/#one#"} {
			began := time.Now()
			if _, err := d.Lookup(t.Context(), name); !errors.Is(err, ErrNotFound) || time.Since(began) != 0 {
				t.Errorf("%s: %v after %s", name, err, time.Since(began))
			}
			time.Sleep(time.Minute)
		}
		time.Sleep(time.Minute)
	})
}

// TestLookupWithoutAServer has nobody wait for each name while the server is slow or away.
func TestLookupWithoutAServer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newTown()
		for i := range 40 {
			w.put(fmt.Sprintf("%d/one", i), 1)
		}
		d := New(w, NewMemory(1<<20), nil, "x")
		for i := range 40 {
			if _, err := d.List(t.Context(), fmt.Sprint(i)); err != nil {
				t.Fatal(err)
			}
		}
		time.Sleep(5 * time.Minute)
		w.broken(ErrOffline)
		began := time.Now()
		for i := range 40 {
			if _, err := d.Lookup(t.Context(), fmt.Sprintf("%d/missing", i)); !errors.Is(err, ErrNotFound) {
				t.Error(err)
			}
		}
		if took := time.Since(began); took > mostWait*time.Second {
			t.Errorf("40 names took %s while the server was away", took)
		}
		w.broken(nil)
		time.Sleep(5 * time.Minute)
		// The same with one that answers.
		began = time.Now()
		for i := range 40 {
			_, _ = d.Lookup(t.Context(), fmt.Sprintf("%d/missing", i))
		}
		if took := time.Since(began); took > mostWait*time.Second {
			t.Errorf("40 names took %s", took)
		}
		time.Sleep(time.Minute)
	})
}

package drive

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestKeepsAnotherAtOnce adds one folder after the other. None of them waits for the pause after the one before.
func TestKeepsAnotherAtOnce(t *testing.T) {
	keepingIn(t, func(k *keeping) {
		var all []Stocked
		for i := range 12 {
			k.put(fmt.Sprintf("Work %02d/a.txt", i), 1000)
		}
		time.Sleep(time.Minute)
		k.open()
		for i := range 12 {
			all = append(all, Stocked{Path: fmt.Sprintf("Work %02d", i)})
			k.keep(all...)
			// The server needs 0.8 s for each listing here, so that the last ones take ten seconds. The pause is 30.
			began := time.Now()
			for is := k.d.Stocks()[i]; is.Stage != Here; is = k.d.Stocks()[i] {
				if time.Sleep(time.Second); time.Since(began) > 20*time.Second {
					k.Errorf("folder %d is %s after 20 s", i, is.Stage)
					break
				}
			}
			// What is known of the one before, its number, comes back from the settings at some time.
			k.keep(append([]Stocked{}, all...)...)
			time.Sleep(3 * time.Second)
		}
	})
}

// TestKeepsLetsGoWithoutAConnection gives up one of two folders while the server does not answer. Its files leave the disk at once.
func TestKeepsLetsGoWithoutAConnection(t *testing.T) {
	keepingIn(t, func(k *keeping) {
		k.put("Work/a.txt", 1000)
		k.put("More/b.txt", 1000)
		k.put("More/Below/film.mp4", 9<<20)
		time.Sleep(time.Minute)
		k.open(Stocked{Path: "Work"}, Stocked{Path: "More"})
		time.Sleep(2 * time.Minute)
		s := k.d.blocks.stock.Load()
		k.broken(ErrOffline)
		k.keep(Stocked{Path: "Work"})
		// A file, for two folders the listing and the record, and the time.
		if left := s.kept(); len(left) != 6 {
			k.Errorf("%d are left", len(left))
		}
		if err := k.whole("Work/a.txt"); err != nil {
			k.Error(err)
		}
		// What is on its way ends before the made-up time does.
		time.Sleep(time.Minute)
	})
}

// TestKeepsStopsInTheMiddle gives up a large folder that is on its way, while another one stays.
func TestKeepsStopsInTheMiddle(t *testing.T) {
	keepingIn(t, func(k *keeping) {
		k.put("Work/a.txt", 1000)
		for i := range 50 {
			k.put(fmt.Sprintf("Films/%02d.mp4", i), 8<<20)
		}
		time.Sleep(time.Minute)
		k.open(Stocked{Path: "Work"})
		k.until(Here, time.Minute)
		k.slow = 5 * time.Second
		k.keep(Stocked{Path: "Work"}, Stocked{Path: "Films"})
		time.Sleep(time.Minute)
		k.took()
		k.keep(Stocked{Path: "Work"})
		time.Sleep(10 * time.Minute)
		if reads, bytes := k.took(); reads > 1 {
			k.Errorf("%d more requests with %d MB after it was given up", reads, bytes>>20)
		}
	})
}

// TestKeepsAfterTheCacheIsEmptied has another program delete the folder of the copies.
func TestKeepsAfterTheCacheIsEmptied(t *testing.T) {
	keepingIn(t, func(k *keeping) {
		k.put("Work/a.txt", 1000)
		k.put("Work/b.txt", 1000)
		time.Sleep(time.Minute)
		k.open(Stocked{Path: "Work"})
		k.until(Here, time.Minute)
		if err := os.RemoveAll(k.dir); err != nil {
			k.Fatal(err)
		}
		time.Sleep(2 * rounds)
		is := k.until(Here, 0)
		if all, _ := filepath.Glob(k.dir + "/*/*"); len(all) != 7 {
			k.Errorf("it says %+v, and there are %d parts on the disk", is, len(all))
		}
	})
}

// TestKeepsKnowsWithoutAConnection starts without one, with a folder of which a part is here.
func TestKeepsKnowsWithoutAConnection(t *testing.T) {
	keepingIn(t, func(k *keeping) {
		k.put("Work/a.txt", 1000)
		k.put("Work/Below/b.txt", 1000)
		k.bad["Work/Below/b.txt"] = ErrDenied
		time.Sleep(time.Minute)
		k.open(Stocked{Path: "Work"})
		k.until(Coming, time.Minute)
		time.Sleep(time.Minute)
		k.broken(ErrOffline)
		k.open(Stocked{Path: "Work"})
		if is := k.until(Waits, time.Minute); is.Files != 2 || is.FilesHere != 1 || is.Bytes != 2000 || is.BytesHere != 1000 || is.Why != ErrOffline.Error() {
			k.Errorf("%+v", is)
		}
	})
}

// TestKeepsMoreWithoutAConnection chooses the folder above one that is here already, while the server does not answer. What else is in it is not here.
func TestKeepsMoreWithoutAConnection(t *testing.T) {
	keepingIn(t, func(k *keeping) {
		k.put("Work/Plans/a.txt", 1000)
		k.put("Work/film.mp4", 9<<20)
		time.Sleep(time.Minute)
		k.open(Stocked{Path: "Work/Plans"})
		k.until(Here, time.Minute)
		for _, why := range []error{ErrOffline, ErrSignedOut} {
			k.broken(why)
			k.keep(Stocked{Path: "Work"})
			if is := k.until(Waits, time.Minute); is.Why != why.Error() {
				k.Errorf("%+v", is)
			}
			k.keep(Stocked{Path: "Work/Plans"})
			time.Sleep(time.Minute)
		}
		k.keep(Stocked{Path: "Work"})
		k.broken(nil)
		if is := k.until(Here, 2*time.Minute); is.Files != 2 {
			k.Errorf("%+v", is)
		}
	})
}

// TestKeepsWhatIsRenamedHere gives a kept folder another name from here, and then one that is in it. A minute later the connection is gone.
func TestKeepsWhatIsRenamedHere(t *testing.T) {
	for _, c := range []struct{ from, to, kept string }{{"Work", "Work 2027", "Work 2027"}, {"Work/Below", "Work/Done", "Work"}} {
		keepingIn(t, func(k *keeping) {
			k.put("Work/Below/a.txt", 1000)
			time.Sleep(time.Minute)
			k.open(Stocked{Path: "Work"})
			k.until(Here, time.Minute)
			k.mu.Lock()
			id, moving := fmt.Sprint(k.items["Work"].ID), fmt.Sprint(k.items[c.from].ID)
			k.mu.Unlock()
			k.keep(Stocked{Path: "Work", ID: id})
			// Long after the last round, and long before the next one.
			time.Sleep(3 * time.Minute)
			k.rename(c.from, c.to)
			k.d.moved(c.from, c.to, movedFolder(c.to, moving), true)
			for range 20 {
				time.Sleep(time.Second)
				k.mu.Lock()
				heard := slices.Contains(k.moves, id+" "+c.kept)
				k.mu.Unlock()
				if heard {
					k.keep(Stocked{Path: c.kept, ID: id})
				}
			}
			time.Sleep(40 * time.Second)
			k.took()
			k.broken(ErrOffline)
			if err := k.whole(c.to + "/" + strings.TrimPrefix("Work/Below/a.txt", c.from+"/")); err != nil {
				k.Errorf("%s is %s: %v", c.from, c.to, err)
			}
			if is := k.d.Stocks()[0]; is.Path != c.kept || is.Stage != Here {
				k.Errorf("%+v", is)
			}
			// What is on its way ends before the made-up time does.
			k.d.Close()
			time.Sleep(time.Minute)
		})
	}
}

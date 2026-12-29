package drive

import (
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

// TestWhatProgramsLeaveBehind has a program break off its downloads. In a folder that is there a person sees them, and in one that somebody
// deletes elsewhere nobody can delete them any more.
func TestWhatProgramsLeaveBehind(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		p := play(t, dir)
		p.c.with(func() { p.c.folders["open/old"] = true })
		looks(t, p.d)
		for _, at := range []string{"open/film.mkv.crdownload", "open/old/film.mkv.crdownload", "open/old/used.tmp"} {
			p.writes(saver, at, "half of it")
		}
		in := func() (n int) {
			o := p.d.out.Load()
			o.mu.Lock()
			defer o.mu.Unlock()
			for _, some := range o.in {
				n += len(some)
			}
			return n
		}
		days := func(n int) {
			for range n * 24 {
				time.Sleep(time.Hour)
				p.d.Rest()
			}
			synctest.Wait()
		}
		f, _ := p.opens(saver, "open/old/used.tmp")
		days(10)
		if n := in(); n != 3 {
			t.Fatalf("%d of 3 are left while their folders are there", n)
		}
		p.c.with(func() { delete(p.c.folders, "open/old") })
		days(2)
		if n := in(); n != 2 {
			t.Errorf("there are %d, and not the one in a folder that is there and the one that a program has open", n)
		}
		f.Done()
		days(6)
		if n := in(); n != 2 {
			t.Errorf("one that was in use some days ago is gone")
		}
		days(3)
		if got := p.d.names(t, "open"); in() != 1 || !slices.Contains(got, "film.mkv.crdownload") {
			t.Errorf("there are %d, and the folder has %q", in(), got)
		}
		stops(t, p.d)
	})
}

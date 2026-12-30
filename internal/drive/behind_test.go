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
		// It has ended. While it runs, a folder in which it works stays for it.
		runsHere(p.d, func(int) bool { return false })
		for _, at := range []string{"open/film.mkv.crdownload", "open/old/film.mkv.crdownload", "open/old/used.tmp"} {
			p.writes(saver, at, "half of it")
		}
		// A person saves a report that cannot go out, and an editor puts it aside to save it again and ends before that. The report is
		// nowhere else.
		p.c.with(func() { p.c.fail = func(what, _ string) error { return map[string]error{"put": ErrOffline}[what] } })
		p.writes(saver, "open/old/Report.txt", "of a person")
		p.renames(saver, "open/old/Report.txt", "open/old/Report.txt~")
		p.c.with(func() { p.c.fail = nil })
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
		if n := in(); n != 4 {
			t.Fatalf("%d of 4 are left while their folders are there", n)
		}
		// The server says once that the folder is not there, which is a mistake.
		p.c.with(func() {
			p.c.fail = func(what, at string) error {
				if what != "put" && at != "" {
					return ErrNotFound
				}
				return nil
			}
		})
		time.Sleep(time.Hour)
		p.d.Rest()
		synctest.Wait()
		p.c.with(func() { p.c.fail = nil })
		if days(1); in() != 4 {
			t.Fatalf("%d of 4 are left after one mistake of the server", in())
		}
		p.c.with(func() { delete(p.c.folders, "open/old") })
		days(2)
		if n := in(); n != 3 {
			t.Errorf("there are %d, and not the one in a folder that is there, the one that a program has open, and the one of a person", n)
		}
		f.Done()
		days(6)
		if n := in(); n != 3 {
			t.Errorf("one that was in use some days ago is gone")
		}
		days(3)
		if got := p.d.names(t, "open"); in() != 2 || !slices.Contains(got, "film.mkv.crdownload") {
			t.Errorf("there are %d, and the folder has %q", in(), got)
		}
		if left := p.d.Changes(); len(left) != 1 || left[0].Path != "open/old/Report.txt~" {
			t.Errorf("the status has %+v", left)
		}
		stops(t, p.d)
	})
}

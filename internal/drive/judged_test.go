package drive

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// A deletion that a program has heard of as done waits for the new files of that program, for minutes if it has to. These tests are about
// what happens meanwhile.

// packs has a program pack a file into an archive, write a list, and delete the file. The list may be the next version of the file, and the
// archive may have been made of it, so that the deletion waits for both.
func (p *played) packs(at string) {
	p.Helper()
	f, _ := p.opens(saver, at)
	p.reads(f)
	f.Done()
	p.writes(saver, "open/pack.zip", "all of it")
	time.Sleep(time.Second)
	p.writes(saver, parent(at)+"/list.txt", "a list")
	p.removes(saver, at)
}

// slowly makes uploads of the archive take that long, and all others a second.
func (p *played) slowly(archive time.Duration) {
	p.c.with(func() {
		p.c.arrives = func(what, at string) {
			switch {
			case what != "put":
			case at == "open/pack.zip":
				time.Sleep(archive)
			default:
				time.Sleep(time.Second)
			}
		}
	})
}

// TestSavedAnewWhileItIsDeleted saves a new file under the name of the one whose deletion waits. It arrives, and the server gives it another
// tag by itself, so that the drive lets go of its own copy. Then the archive is there, and what goes on is no deletion any more.
func TestSavedAnewWhileItIsDeleted(t *testing.T) {
	for _, who := range []int{saver, another} {
		for _, touched := range []bool{false, true} {
			t.Run(fmt.Sprintf("by %d, another tag %v", who, touched), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					p := play(t, t.TempDir())
					p.c.save("open/old.txt", "old")
					looks(t, p.d)
					p.slowly(4 * time.Minute)
					p.packs("open/old.txt")
					time.Sleep(30 * time.Second)
					if err := saves(t, p.d, "open/old.txt", "the work of a day", 0, who); err != nil {
						t.Fatal(err)
					}
					time.Sleep(30 * time.Second)
					expect(t, "the new one", p.c.has("open/old.txt"), "the work of a day")
					if touched {
						p.c.touch("open/old.txt")
					}
					for range 10 {
						time.Sleep(time.Minute)
						p.d.Rest()
						p.d.names(t, "open")
					}
					expect(t, "the new one, in the end", p.c.has("open/old.txt"), "the work of a day")
					stops(t, p.d)
				})
			})
		}
	}
}

// TestTheArchiveIsRefused has SharePoint not take the archive, while other files are in front of it. The file that is in it has to stay.
func TestTheArchiveIsRefused(t *testing.T) {
	for _, others := range []int{0, 3, 9} {
		t.Run(fmt.Sprint(others, " in front of it"), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := play(t, t.TempDir())
				p.c.save("open/old.txt", "old")
				looks(t, p.d)
				p.c.with(func() {
					p.c.slow = 40 * time.Second
					p.c.fail = func(what, at string) error {
						if what == "put" && at == "open/pack.zip" {
							return ErrRefused
						}
						return nil
					}
				})
				for i := range others {
					p.writes(another, fmt.Sprintf("open/other%d.txt", i), "other")
				}
				time.Sleep(3 * time.Second)
				p.packs("open/old.txt")
				time.Sleep(20 * time.Minute)
				expect(t, "the file in the archive", p.c.has("open/old.txt"), "old")
				p.mu.Lock()
				if !slices.ContainsFunc(p.heard, func(one Trouble) bool { return one.Path == "open/old.txt" && one.Stays != "" }) {
					t.Errorf("a person heard %+v", p.heard)
				}
				p.mu.Unlock()
				stops(t, p.d)
			})
		})
	}
}

// TestTheArchiveIsWrittenAnew has the program write the archive once more while the deletion waits for the first one, and SharePoint refuses
// what comes of it.
func TestTheArchiveIsWrittenAnew(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := play(t, t.TempDir())
		p.c.save("open/old.txt", "old")
		looks(t, p.d)
		p.c.with(func() {
			p.c.slow = 25 * time.Second
			p.c.fail = func(what, at string) error {
				if what == "put" && at == "open/pack.zip" {
					return ErrRefused
				}
				return nil
			}
		})
		// The archive is behind these, and does not go out before the program has the next one.
		for i := range 12 {
			p.writes(another, fmt.Sprintf("open/other%02d.txt", i), "other")
		}
		p.packs("open/old.txt")
		time.Sleep(20 * time.Second)
		p.writes(saver, "open/pack.zip.tmp", "all of it, and more")
		p.renames(saver, "open/pack.zip.tmp", "open/pack.zip")
		time.Sleep(20 * time.Minute)
		expect(t, "the file in the archive", p.c.has("open/old.txt"), "old")
		stops(t, p.d)
	})
}

// TestOneFailureWhileADeletionWaits has one upload of many fail once. It goes out with the next try, and so the deletion does too.
func TestOneFailureWhileADeletionWaits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, failed := play(t, t.TempDir()), false
		p.c.save("open/old.txt", "old")
		looks(t, p.d)
		p.c.with(func() {
			p.c.slow = 10 * time.Second
			p.c.fail = func(what, at string) error {
				if what == "put" && at == "open/new30.txt" && !failed {
					failed = true
					return ErrOffline
				}
				return nil
			}
		})
		f, _ := p.opens(saver, "open/old.txt")
		p.reads(f)
		f.Done()
		for i := range 40 {
			time.Sleep(10 * time.Millisecond)
			p.writes(saver, fmt.Sprintf("open/new%02d.txt", i), "new")
		}
		p.removes(saver, "open/old.txt")
		time.Sleep(30 * time.Minute)
		p.mu.Lock()
		if len(p.heard) > 0 || p.c.has("open/old.txt") != "nothing" {
			t.Errorf("the deleted file is there again: %+v", p.heard)
		}
		p.mu.Unlock()
		stops(t, p.d)
	})
}

// TestAFolderWhileADeletionInItWaits gives a folder another name meanwhile. That works after ten minutes at the latest, also if the archive
// takes an hour, and until then the reason says what it waits for.
func TestAFolderWhileADeletionInItWaits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := play(t, t.TempDir())
		p.c.with(func() { p.c.folders["open/in"] = true })
		p.c.save("open/in/old.txt", "old")
		looks(t, p.d)
		p.slowly(time.Hour)
		p.packs("open/in/old.txt")
		time.Sleep(2 * time.Second)
		began := time.Now()
		for {
			err := p.d.Rename(p.by(another), "open/in", "open/out", false)
			if err == nil {
				break
			}
			if time.Since(began) > 11*time.Minute {
				t.Errorf("after %v: %v", time.Since(began), err)
				time.Sleep(time.Hour)
				break
			}
			if !errors.Is(err, ErrBusy) {
				t.Fatal(err)
			}
			if time.Since(began) < time.Minute && !strings.Contains(err.Error(), "as soon as") {
				t.Errorf("the reason is %q", err)
			}
			time.Sleep(5 * time.Second)
		}
		// The archive is still on its way, and so the file is there again.
		expect(t, "the file in the archive", p.c.has("open/out/old.txt"), "old")
		time.Sleep(time.Hour)
		stops(t, p.d)
	})
}

// TestTheEndWithoutANetwork ends while a deletion waits for a file that cannot go out. Nothing changes that, and so nobody waits for it.
func TestTheEndWithoutANetwork(t *testing.T) {
	for _, one := range []struct {
		name string
		// arrived is whether the list has arrived before the network went away, so that only the archive holds up the deletion.
		arrived bool
		// folder is whether the program has made a folder too, with a file in it.
		folder bool
	}{{"at once", false, false}, {"after the first file", true, false}, {"with a new folder", false, true}} {
		t.Run(one.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p, away := play(t, t.TempDir()), !one.arrived
				p.c.save("open/old.txt", "old")
				looks(t, p.d)
				p.c.with(func() {
					p.c.fail = func(what, at string) error {
						// The program reads the file while the network is still there.
						if away && what != "read" || what == "put" && at == "open/pack.zip" {
							return ErrOffline
						}
						return nil
					}
				})
				if one.folder {
					if _, err := p.d.Mkdir(p.by(saver), "open/new"); err != nil {
						t.Fatal(err)
					}
					p.writes(saver, "open/new/first.txt", "in a new folder")
				}
				p.packs("open/old.txt")
				if one.arrived {
					time.Sleep(30 * time.Second)
					expect(t, "the list", p.c.has("open/list.txt"), "a list")
					p.c.with(func() { away = true })
				}
				began := time.Now()
				p.d.Settle(t.Context())
				if took := time.Since(began); took > time.Minute {
					t.Errorf("it waited for %v", took)
				}
				p.c.with(func() { p.c.fail = nil })
				// With the network there again, it goes on where it was.
				p.d.Awake()
				time.Sleep(5 * time.Minute)
				expect(t, "the deleted file", p.c.has("open/old.txt"), "nothing")
				if one.folder {
					expect(t, "the file in the new folder", p.c.has("open/new/first.txt"), "in a new folder")
				}
				stops(t, p.d)
			})
		})
	}
}

package drive

import (
	"errors"
	"fmt"
	"os"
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

// copies has a program save so many files one after the other, as a file manager does that copies a folder. The server takes two seconds
// for each.
func (p *played) copies(n int) {
	p.Helper()
	p.c.with(func() { p.c.slow = 2 * time.Second })
	for i := range n {
		time.Sleep(50 * time.Millisecond)
		p.writes(saver, fmt.Sprintf("open/out/photo%03d.jpg", i), "a photo")
	}
}

// TestDeletedWhileManyGoOut has a file manager delete files while many go out that it has just copied. That takes longer than anybody
// waits. The files are hidden after a moment, and go once the copies are there.
func TestDeletedWhileManyGoOut(t *testing.T) {
	const many, old = 60, mostPutOff + 2
	begin := func(t *testing.T) *played {
		p := play(t, t.TempDir())
		p.c.with(func() { p.c.folders["open/in"], p.c.folders["open/out"] = true, true })
		for i := range old {
			p.c.save(fmt.Sprintf("open/in/old%02d.txt", i), "old")
		}
		looks(t, p.d)
		if _, err := p.d.List(t.Context(), "open/in"); err != nil {
			t.Fatal(err)
		}
		return p
	}
	one := func(i int) string { return fmt.Sprintf("open/in/old%02d.txt", i) }

	t.Run("they arrive", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			p := begin(t)
			p.copies(many)
			for i, most := range []time.Duration{brief, 0, 0} {
				began := time.Now()
				if err := p.d.Remove(p.by(saver), one(i), nil); err != nil {
					t.Fatal(err)
				}
				if took := time.Since(began); took > most {
					t.Errorf("deletion %d took %v", i, took)
				}
				if _, err := p.d.Lookup(t.Context(), one(i)); !errors.Is(err, ErrNotFound) {
					t.Errorf("it is still shown: %v", err)
				}
				expect(t, "the server meanwhile", p.c.has(one(i)), "old")
			}
			// Another program has nothing to do with that.
			began := time.Now()
			if err := p.d.Remove(p.by(another), one(3), nil); err != nil {
				t.Error(err)
			}
			if took := time.Since(began); took > 10*time.Second {
				t.Errorf("another program waited for %v", took)
			}
			expect(t, "what another program deleted", p.c.has(one(3)), "nothing")
			// The end waits for all of it.
			if left := p.d.Settle(t.Context()); left != 0 {
				t.Errorf("%d are left", left)
			}
			for i := range 4 {
				expect(t, "the server in the end", p.c.has(one(i)), "nothing")
			}
			// None went before the last copy was there.
			last, first := -1, -1
			for i, what := range p.c.changes() {
				if strings.HasPrefix(what, "put open/out/photo") {
					last = i
				} else if strings.HasSuffix(what, one(0)) && first < 0 {
					first = i
				}
			}
			if first < last {
				t.Errorf("deleted as change %d, and the last copy was change %d", first, last)
			}
			p.mu.Lock()
			if len(p.heard) > 0 {
				t.Errorf("heard %+v", p.heard)
			}
			p.mu.Unlock()
			stops(t, p.d)
		})
	})

	// A copy may have been made of a file that the program has read, and so that one waits for all of them. Any other one waits for a minute.
	for _, read := range []bool{false, true} {
		t.Run(fmt.Sprintf("they take minutes, and it has read the file: %v", read), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := begin(t)
				if read {
					f, _ := p.opens(saver, one(0))
					p.reads(f)
					f.Done()
				}
				p.copies(5 * many)
				p.removes(saver, one(0))
				time.Sleep(time.Minute + 10*time.Second)
				there := p.c.has("open/out/photo299.jpg")
				if read {
					expect(t, "after a minute", p.c.has(one(0)), "old")
				} else {
					expect(t, "after a minute", p.c.has(one(0)), "nothing")
				}
				expect(t, "the last copy after a minute", there, "nothing")
				time.Sleep(5 * time.Minute)
				expect(t, "in the end", p.c.has(one(0)), "nothing")
				expect(t, "the last copy in the end", p.c.has("open/out/photo299.jpg"), "a photo")
				all := p.c.changes()
				gone := slices.IndexFunc(all, func(what string) bool { return strings.HasSuffix(what, one(0)) })
				if read && gone != len(all)-1 {
					t.Errorf("it went as change %d of %d", gone+1, len(all))
				}
				stops(t, p.d)
			})
		})
	}

	t.Run("one is refused", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			p := begin(t)
			p.copies(many)
			if err := p.d.Remove(p.by(saver), one(0), nil); err != nil {
				t.Fatal(err)
			}
			p.c.with(func() {
				p.c.fail = func(what, at string) error {
					if what == "put" {
						return ErrFull
					}
					return nil
				}
			})
			time.Sleep(10 * time.Second)
			expect(t, "the server", p.c.has(one(0)), "old")
			if _, err := p.d.Lookup(t.Context(), one(0)); err != nil {
				t.Errorf("it is not there again: %v", err)
			}
			p.mu.Lock()
			if !slices.ContainsFunc(p.heard, func(h Trouble) bool { return h.Path == one(0) && h.Stays != "" }) {
				t.Errorf("nobody heard of it: %+v", p.heard)
			}
			p.mu.Unlock()
			// From now on the program hears it itself.
			cannot(t, "the next one", p.d.Remove(p.by(saver), one(1), nil), ErrBusy)
			expect(t, "the server", p.c.has(one(1)), "old")
			p.c.with(func() { p.c.fail = nil })
			stops(t, p.d)
			// What is on its way gets there.
			time.Sleep(time.Minute)
		})
	})

	t.Run("too many", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			p := begin(t)
			p.copies(many)
			for i := range mostPutOff {
				if err := p.d.Remove(p.by(saver), one(i), nil); err != nil {
					t.Fatal(i, err)
				}
			}
			cannot(t, "one more", p.d.Remove(p.by(saver), one(mostPutOff), nil), ErrBusy)
			time.Sleep(5 * time.Minute)
			expect(t, "the last of them", p.c.has(one(mostPutOff-1)), "nothing")
			expect(t, "the one that was refused", p.c.has(one(mostPutOff)), "old")
			if err := p.d.Remove(p.by(saver), one(mostPutOff), nil); err != nil {
				t.Error(err)
			}
			stops(t, p.d)
		})
	})

	t.Run("the drive ends", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			p := begin(t)
			p.copies(many)
			if err := p.d.Remove(p.by(saver), one(0), nil); err != nil {
				t.Fatal(err)
			}
			stops(t, p.d)
			time.Sleep(time.Hour)
			expect(t, "the server", p.c.has(one(0)), "old")
		})
	})
}

// TestSavedAnewWhileItGoes has a program save a file anew right when its deletion has gone out at last, and the drive ends in the seconds
// after that. The new version is on the disk, and arrives after the next start, whether the server deletes the old one before or after that.
func TestSavedAnewWhileItGoes(t *testing.T) {
	for _, takes := range []time.Duration{time.Second, 6 * time.Second, 20 * time.Second} {
		for after := time.Duration(0); after <= 8*time.Second; after += time.Second {
			t.Run(fmt.Sprintf("it takes %v, and the drive ends after %v", takes, after), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					dir := t.TempDir()
					p := play(t, dir)
					p.c.with(func() { p.c.folders["open/in"], p.c.folders["open/out"] = true, true })
					p.c.save("open/in/old.txt", "old")
					looks(t, p.d)
					p.copies(20)
					p.removes(saver, "open/in/old.txt")
					goes := make(chan bool)
					p.c.with(func() {
						p.c.delays = func(what, _ string) time.Duration {
							if what == "recycle" {
								close(goes)
								return takes
							}
							return 0
						}
					})
					<-goes
					p.c.with(func() { p.c.delays = nil })
					if err := saves(t, p.d, "open/in/old.txt", "the work of a day", 0, saver); err != nil {
						t.Fatal(err)
					}
					time.Sleep(after)
					synctest.Wait()
					was := map[string][]byte{}
					for _, at := range left(t, dir) {
						was[at], _ = os.ReadFile(at)
					}
					// Whatever it does after this moment does not count, but for what the server has got already.
					old := p.d
					p.c.with(func() { p.c.fail = func(string, string) error { return ErrOffline } })
					stops(t, old)
					for _, at := range left(t, dir) {
						os.Remove(at)
					}
					for at, data := range was {
						if err := os.WriteFile(at, data, 0o600); err != nil {
							t.Fatal(err)
						}
					}
					p.c.with(func() { p.c.fail = nil })
					p.start(dir)
					time.Sleep(time.Hour)
					// If the server deletes the old one only after the next start, the new one has gone beside it by then.
					found := 0
					p.c.with(func() {
						for at, f := range p.c.files {
							if strings.HasPrefix(at, "open/in/old") && string(f.data) == "the work of a day" {
								found++
							}
						}
					})
					expect(t, "how often the server has what was saved", found, 1)
					stops(t, p.d)
					time.Sleep(time.Minute)
				})
			})
		}
	}
}

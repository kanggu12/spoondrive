package drive

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// What is here is about rare moments. In each of them, something that was saved could have got lost, a version could have been deleted
// that nobody here had seen, or a program could have heard something that was not so.

// asksFor is what the system does before unlink: it looks the name up, and hands on what it found.
func asksFor(t *testing.T, d *Drive, program int, p string) error {
	t.Helper()
	shown, err := d.Lookup(t.Context(), p)
	if err != nil {
		return err
	}
	return d.Remove(By(t.Context(), program), p, &shown)
}

// TestAskedOnceMoreAfterARefusal is a program that repeats a delete because the file was in use. Somebody else has just saved that file,
// and a second later nobody here has seen it either.
func TestAskedOnceMoreAfterARefusal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		d, _ := bench(t, c, t.TempDir())
		looks(t, d)
		c.save("open/Plan.txt", "of a colleague")
		cannot(t, "the first try", asksFor(t, d, saver, "open/Plan.txt"), ErrBusy)
		time.Sleep(1100 * time.Millisecond)
		cannot(t, "the next one, a second later", asksFor(t, d, saver, "open/Plan.txt"), ErrBusy)
		expect(t, "the server", c.has("open/Plan.txt"), "of a colleague")
		expect(t, "the bin", c.thrown(), []string{})
		finish(t, d)
	})
}

// TestDeletedRightAfterAConflict is about the version of somebody else that comes to be known here because a file was saved here too.
func TestDeletedRightAfterAConflict(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		d, _ := bench(t, c, t.TempDir())
		looks(t, d)
		d.over(t, "open/Plan.txt", "from here")
		c.save("open/Plan.txt", "of a colleague")
		time.Sleep(3 * time.Second)
		cannot(t, "right after the conflict", asksFor(t, d, saver, "open/Plan.txt"), ErrBusy)
		expect(t, "the server", c.has("open/Plan.txt"), "of a colleague")
		expect(t, "the bin", c.thrown(), []string{})
		time.Sleep(time.Minute)
		finish(t, d)
	})
}

// TestDeletedRightAfterAFailedRead is about one that comes to be known because a program read the file.
func TestDeletedRightAfterAFailedRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		d, _ := bench(t, c, t.TempDir())
		looks(t, d)
		f, err := d.Open(t.Context(), "open/Plan.txt")
		if err != nil {
			t.Fatal(err)
		}
		c.save("open/Plan.txt", "of a colleague")
		if _, err := f.ReadAt(t.Context(), make([]byte, 100), 0); !errors.Is(err, ErrChanged) {
			t.Fatalf("reading: %v", err)
		}
		f.Done()
		cannot(t, "right after that", asksFor(t, d, saver, "open/Plan.txt"), ErrBusy)
		expect(t, "the bin", c.thrown(), []string{})
		finish(t, d)
	})
}

// TestAFolderMadeAnew is rm -r out, mkdir out and new files in it, or mv out older and the same. The new folder is there from then on.
func TestAFolderMadeAnew(t *testing.T) {
	for _, how := range []string{"rm -r", "mv"} {
		t.Run(how, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := newCabinet()
				c.folders["open/out"] = true
				c.save("open/out/a.txt", "old")
				d, _ := bench(t, c, t.TempDir())
				looks(t, d)
				d.names(t, "open/out")
				time.Sleep(20 * time.Second)
				if how == "mv" {
					d.move(t, "open/out", "open/older")
				} else {
					d.delete(t, "open/out/a.txt")
					d.delete(t, "open/out")
				}
				if _, err := d.Mkdir(t.Context(), "open/out"); err != nil {
					t.Fatal(err)
				}
				began, bad := time.Now(), []string{}
				for i := range 60 {
					// Anything that is asked about the folder above, such as an open window of it.
					d.names(t, "open")
					if _, err := d.Lookup(t.Context(), "open/out"); err != nil {
						bad = append(bad, fmt.Sprintf("%v: %v", time.Since(began), err))
					} else {
						d.make(t, fmt.Sprintf("open/out/%02d.txt", i), "new")
					}
					time.Sleep(time.Second)
				}
				expect(t, "when the folder was not there", bad, []string{})
				time.Sleep(time.Minute)
				finish(t, d)
			})
		})
	}
}

// TestMovedIntoAFolderThatIsBeingListed has the listing asked for before a file is moved there, and it comes after that.
func TestMovedIntoAFolderThatIsBeingListed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		c.folders["open/in"] = true
		c.save("open/in/x.txt", "x")
		d, _ := bench(t, c, t.TempDir())
		looks(t, d)
		d.names(t, "open/in")
		time.Sleep(time.Minute)
		c.with(func() { c.late, c.slow = 3*time.Second, time.Second })
		// The system looks the new name up first, and that has the listing asked for again behind the scenes.
		if _, err := d.Lookup(t.Context(), "open/in/Plan.txt"); !errors.Is(err, ErrNotFound) {
			t.Fatal(err)
		}
		d.move(t, "open/Plan.txt", "open/in/Plan.txt")
		began, bad := time.Now(), []string{}
		for range 60 {
			if _, err := d.Lookup(t.Context(), "open/in/Plan.txt"); err != nil {
				bad = append(bad, fmt.Sprint(time.Since(began).Round(time.Second)))
			}
			time.Sleep(time.Second)
		}
		expect(t, "when the moved file was not there", bad, []string{})
		finish(t, d)
	})
}

// TestABackupThatIsReplaced is a person who gives a file the name of a backup, and an editor that saves it there within the minute by a
// new file that takes the name.
func TestABackupThatIsReplaced(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := play(t, t.TempDir())
		p.renames(another, "open/Plan.txt", "open/Plan.old")
		time.Sleep(20 * time.Second)
		p.writes(saver, "open/.goutputstream-X1Y2Z3", "edited after that")
		p.renames(saver, "open/.goutputstream-X1Y2Z3", "open/Plan.old")
		time.Sleep(24 * time.Hour)
		looks(t, p.d)
		t.Logf("a day later: here %q, on the server %q with %q, what waits %+v, what a person heard %+v",
			p.d.names(t, "open"), p.c.names(), p.c.has("open/Plan.txt"), p.d.Changes(), p.heard)
		if !p.c.some(func(data string) bool { return data == "edited after that" }) {
			t.Error("what was saved is not on the server")
		}
		if e, err := p.d.Lookup(t.Context(), "open/Plan.txt"); p.c.has("open/Plan.txt") != "nothing" && err != nil {
			t.Errorf("Plan.txt is on the server, and here: %+v %v", e, err)
		}
		ctx, stop := context.WithTimeout(t.Context(), time.Minute)
		defer stop()
		began := time.Now()
		p.d.Settle(ctx)
		if took := time.Since(began); took > 10*time.Second {
			t.Errorf("to stop the drive took %v", took)
		}
		finish(t, p.d)
	})
}

// TestAFolderIsClosedWhileABackupWaits closes one of two folders within a minute after a file in it got the name of a backup.
func TestAFolderIsClosedWhileABackupWaits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		c.folders["open/a"], c.folders["open/b"] = true, true
		c.save("open/a/Plan.txt", "the plan")
		d, _ := bench(t, c, t.TempDir())
		both := []string{"open/a", "open/b"}
		open := func(folders []string) {
			if err := d.Allow(folders, "", t.Logf); err != nil {
				t.Fatal(err)
			}
			d.AllowDeleting(folders)
			if _, err := d.Rescue(t.TempDir()); err != nil {
				t.Fatal(err)
			}
		}
		open(both)
		looks(t, d)
		d.names(t, "open/a")
		d.move(t, "open/a/Plan.txt", "open/a/Plan.old")
		time.Sleep(5 * time.Second)
		open([]string{"open/b"})
		time.Sleep(time.Hour)
		expect(t, "the server", c.has("open/a/Plan.txt"), "the plan")
		expect(t, "the folder an hour later", d.names(t, "open/a"), []string{"Plan.txt"})
		// Open again, and somebody saves it.
		open(both)
		if err := saves(t, d, "open/a/Plan.txt", "the next plan", 0, saver); err != nil {
			t.Error(err)
		}
		time.Sleep(time.Hour)
		t.Logf("what waits: %+v", d.Changes())
		expect(t, "the server", c.has("open/a/Plan.txt"), "the next plan")
		finish(t, d)
	})
}

// TestWrittenToAFileThatIsGone is about a program that has read a file and still has it open when another one deletes it. What it writes
// then goes nowhere, as on any disk.
func TestWrittenToAFileThatIsGone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := play(t, t.TempDir())
		f, _ := p.opens(saver, "open/Plan.txt")
		p.removes(another, "open/Plan.txt")
		time.Sleep(5 * time.Minute)
		if _, err := f.WriteAt(t.Context(), []byte("one more line"), 12); err != nil {
			t.Log(err)
		}
		shut(t, f)
		time.Sleep(time.Minute)
		expect(t, "the folder", p.d.names(t, "open"), []string(nil))
		expect(t, "the server", p.c.names(), []string(nil))
		finish(t, p.d)
	})
}

// TestWrittenAfterItIsBack is about a file that is there again, because it could not be deleted. A program has had it open all the time,
// and goes on writing to it.
func TestWrittenAfterItIsBack(t *testing.T) {
	for _, had := range []string{"saved here before", "begun while it waits", "begun after it is back"} {
		t.Run(had, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := play(t, t.TempDir())
				f, _ := p.opens(saver, "open/Plan.txt")
				if had == "saved here before" {
					p.overwrites(f, "saved before")
					time.Sleep(20 * time.Second)
				}
				p.c.with(func() {
					p.c.fail = func(what, _ string) error {
						if what == "recycle" {
							return ErrLocked
						}
						return nil
					}
				})
				// It writes a report, and deletes the plan. A colleague has that open.
				p.writes(another, "open/Report.txt", "a report")
				p.removes(another, "open/Plan.txt")
				if had == "begun while it waits" {
					p.overwrites(f, "written while it waits")
				}
				time.Sleep(time.Minute)
				expect(t, "the folder", p.d.names(t, "open"), []string{"Plan.txt", "Report.txt"})
				p.overwrites(f, "saved after that")
				shut(t, f)
				time.Sleep(10 * time.Minute)
				expect(t, "here", p.d.has(t, "open/Plan.txt"), "saved after that")
				expect(t, "the server", p.c.has("open/Plan.txt"), "saved after that")
				finish(t, p.d)
			})
		})
	}
}

// TestAnArchiveThatArrivesSlowly is zip -m with an archive that takes ten minutes to arrive. The files in it stay as long.
func TestAnArchiveThatArrivesSlowly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := play(t, t.TempDir())
		for i := range 6 {
			p.c.save(fmt.Sprintf("open/%d.txt", i), fmt.Sprint(i))
		}
		looks(t, p.d)
		p.c.with(func() {
			p.c.arrives = func(what, _ string) {
				if what == "put" {
					time.Sleep(10 * time.Minute)
				}
			}
		})
		for i := range 6 {
			f, _ := p.opens(saver, fmt.Sprintf("open/%d.txt", i))
			f.Done()
		}
		p.writes(saver, "open/archive.zip", "all of them")
		began := time.Now()
		for i := range 6 {
			err := asksFor(t, p.d, saver, fmt.Sprintf("open/%d.txt", i))
			t.Logf("%v: %d.txt: %v", time.Since(began).Round(time.Second), i, err)
		}
		if p.c.has("open/archive.zip") != "nothing" {
			t.Fatal("it is there already")
		}
		expect(t, "the bin while the archive is only here", p.c.thrown(), []string{})
		time.Sleep(time.Hour)
		finish(t, p.d)
	})
}

// TestAnArchiveThatIsNotInTheWay is about new files on their way that are no reason to keep something: SharePoint does not take the one,
// and the program has never read what it deletes now.
func TestAnArchiveThatIsNotInTheWay(t *testing.T) {
	for _, why := range []string{"refused", "not read"} {
		t.Run(why, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := play(t, t.TempDir())
				if why == "refused" {
					f, _ := p.opens(saver, "open/Plan.txt")
					f.Done()
				}
				p.c.with(func() {
					p.c.arrives = func(what, _ string) {
						if what == "put" && why == "not read" {
							time.Sleep(10 * time.Minute)
						}
					}
					p.c.fail = func(what, _ string) error {
						if what == "put" && why == "refused" {
							return ErrFull
						}
						return nil
					}
				})
				p.writes(saver, "open/archive.zip", "all of them")
				time.Sleep(2 * time.Minute)
				if err := asksFor(t, p.d, saver, "open/Plan.txt"); err != nil {
					t.Error(err)
				}
				expect(t, "the archive", p.c.has("open/archive.zip"), "nothing")
				p.c.with(func() { p.c.fail, p.c.arrives = nil, nil })
				time.Sleep(time.Hour)
				finish(t, p.d)
			})
		})
	}
}

// TestAMoveThatTakesLong has the server take long to move something. After a minute this computer waits no longer for the answer, and it
// is done some time after that. What is saved meanwhile goes where it is then.
func TestAMoveThatTakesLong(t *testing.T) {
	for _, one := range []struct {
		what, from, to, file string
		after                time.Duration
	}{
		{"move folder", "open/in", "open/out", "/a.txt", 270 * time.Second},
		{"move", "open/in/a.txt", "open/in/b.txt", "", 90 * time.Second},
	} {
		t.Run(one.what, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := &played{T: t, c: newCabinet()}
				p.c.folders["open/in"] = true
				p.c.save("open/in/a.txt", "a")
				p.start(t.TempDir())
				p.c.with(func() {
					p.c.arrives = func(what, _ string) {
						if what == one.what {
							time.Sleep(time.Minute)
						}
					}
					p.c.delays = func(string, string) time.Duration { return one.after }
				})
				began := time.Now()
				cannot(t, "without an answer", p.d.Rename(p.by(another), one.from, one.to, true), ErrBusy)
				p.c.with(func() { p.c.arrives, p.c.delays = nil, nil })
				// SharePoint is still at it. Somebody saves something shortly before it is done, and after that.
				saved := false
				for _, at := range []time.Duration{-10 * time.Second, 10 * time.Second} {
					time.Sleep(time.Until(began.Add(time.Minute + one.after + at)))
					// It may hear that this does not work now. If it does not, that is somewhere at the end.
					err := saves(t, p.d, one.from+one.file, "saved around the end", 0, saver)
					saved = saved || err == nil
				}
				time.Sleep(time.Hour)
				if all := p.c.names(); slices.Contains(all, strings.TrimPrefix(one.from, "open/")+"/") {
					t.Errorf("the old folder is there again: %q", all)
				}
				if saved && !p.c.some(func(data string) bool { return data == "saved around the end" }) {
					t.Errorf("what was saved is not there: %q", p.c.names())
				}
				for _, one := range p.heard {
					if strings.Contains(one.Stays, "did not move") {
						t.Errorf("somebody heard that it stays: %+v", one)
					}
				}
				expect(t, "how often it was moved", p.c.has(one.to+one.file) != "nothing", true)
				finish(t, p.d)
			})
		})
	}
}

// TestDeletedToSaveWithoutATag is a program that writes a new file, deletes the old one and gives the new one its name. The listing comes
// out of the index, and has no tags yet.
func TestDeletedToSaveWithoutATag(t *testing.T) {
	for _, how := range []string{"rm", "mv .bak"} {
		t.Run(how, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := play(t, t.TempDir())
				p.d.mu.Lock()
				f := p.d.folders["open"]
				e := f.byName["Plan.txt"]
				e.ETag = ""
				f.byName["Plan.txt"], f.entries[0] = e, e
				p.d.mu.Unlock()
				p.writes(saver, "open/ziA1b2C3", "the new plan")
				if how == "rm" {
					p.removes(saver, "open/Plan.txt")
				} else {
					p.renames(saver, "open/Plan.txt", "open/Plan.bak")
				}
				p.renames(saver, "open/ziA1b2C3", "open/Plan.txt")
				time.Sleep(10 * time.Minute)
				t.Logf("on the server: %q, heard: %+v", p.c.names(), p.heard)
				p.plan("open/Plan.txt", "the new plan", "the old plan")
				finish(t, p.d)
			})
		})
	}
}

// TestHowLongALargeFileTakes deletes a large file that was sent from here and has got another tag. To compare it, all of it is read, and
// nobody waits for that longer than for anything else.
func TestHowLongALargeFileTakes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := play(t, t.TempDir())
		p.writes(saver, "open/Film.mp4", strings.Repeat("0123456789abcdef", 40<<20/16))
		time.Sleep(20 * time.Second)
		p.c.touch("open/Film.mp4")
		p.c.with(func() { p.c.slowRead = 10 * time.Second })
		began := time.Now()
		err := asksFor(t, p.d, another, "open/Film.mp4")
		if took := time.Since(began); took > awaited+time.Second {
			t.Errorf("the answer took %v: %v", took, err)
		}
		finish(t, p.d)
	})
}

// TestAFolderMadeDuringAMove makes a folder while something else in the library is renamed.
func TestAFolderMadeDuringAMove(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		c.folders["open/in"], c.folders["open/deep"] = true, true
		c.save("open/in/x.txt", "x")
		d, _ := bench(t, c, t.TempDir())
		looks(t, d)
		d.names(t, "open/in")
		c.with(func() { c.slow, c.late = time.Second, 2*time.Second })
		done := make(chan error)
		go func() { done <- d.Rename(t.Context(), "open/in/x.txt", "open/in/y.txt", true) }()
		time.Sleep(500 * time.Millisecond)
		if _, err := d.Mkdir(t.Context(), "open/deep/new"); err != nil {
			t.Errorf("a folder elsewhere: %v", err)
		}
		if err := <-done; err != nil {
			t.Error(err)
		}
		time.Sleep(time.Minute)
		finish(t, d)
	})
}

// TestAllOfAFolderAtOnce is a program that writes a file into a folder, and deletes all of the folder right after that.
func TestAllOfAFolderAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		c.folders["open/out"] = true
		c.save("open/out/a.txt", "a")
		d, _ := bench(t, c, t.TempDir())
		looks(t, d)
		d.names(t, "open/out")
		c.with(func() { c.slow = 300 * time.Millisecond })
		if err := saves(t, d, "open/out/new.txt", "new", 0, saver); err != nil {
			t.Fatal(err)
		}
		for _, p := range []string{"open/out/a.txt", "open/out/new.txt", "open/out"} {
			if err := asksFor(t, d, saver, p); err != nil {
				t.Errorf("%s: %v", p, err)
			}
		}
		time.Sleep(time.Minute)
		expect(t, "the server", c.names(), []string{"Plan.txt"})
		finish(t, d)
	})
}

// keptIn says whether some file below a folder has this in it.
func keptIn(t *testing.T, dir, data string) (at []string) {
	t.Helper()
	_ = filepath.WalkDir(dir, func(p string, e os.DirEntry, err error) error {
		if err == nil && !e.IsDir() {
			if got, _ := os.ReadFile(p); string(got) == data {
				at = append(at, e.Name())
			}
		}
		return nil
	})
	return at
}

// TestABackupIsSavedAndTheFolderClosed saves a file with the name of a backup within its minute, and closes the folder then. What was
// saved has to be somewhere.
func TestABackupIsSavedAndTheFolderClosed(t *testing.T) {
	const edited = "edited after that"
	for _, how := range []string{"in place", "by a new file with its name"} {
		for _, wait := range []time.Duration{5 * time.Second, time.Hour} {
			t.Run(fmt.Sprintf("%s, closed after %v", how, wait), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					dir, unsent := t.TempDir(), t.TempDir()
					p := play(t, dir)
					p.renames(another, "open/Plan.txt", "open/Plan.old")
					time.Sleep(20 * time.Second)
					if how == "in place" {
						p.d.over(t, "open/Plan.old", edited)
					} else {
						p.writes(saver, "open/.goutputstream-X1Y2Z3", edited)
						p.renames(saver, "open/.goutputstream-X1Y2Z3", "open/Plan.old")
					}
					time.Sleep(wait)
					if err := p.d.Allow(nil, "", t.Logf); err != nil {
						t.Fatal(err)
					}
					saved, err := p.d.Rescue(unsent)
					time.Sleep(time.Hour)
					here, there := keptIn(t, unsent, edited), p.c.some(func(data string) bool { return data == edited })
					t.Logf("rescued %d (%v), kept there %d, on the server %v %q, still in the outbox %d", len(saved), err, len(here), there, p.c.names(), len(keptIn(t, dir, edited)))
					if len(here) == 0 && !there {
						t.Error("what was saved is neither on the server nor on this computer")
					}
				})
			})
		}
	}
}

// TestABackupIsReplacedAndTheDriveRestarts is the same with a restart of the drive instead.
func TestABackupIsReplacedAndTheDriveRestarts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		p := play(t, dir)
		p.renames(another, "open/Plan.txt", "open/Plan.old")
		time.Sleep(20 * time.Second)
		p.writes(saver, "open/.goutputstream-X1Y2Z3", "edited after that")
		p.renames(saver, "open/.goutputstream-X1Y2Z3", "open/Plan.old")
		time.Sleep(time.Hour)
		if err := p.d.Allow(nil, "", t.Logf); err != nil {
			t.Fatal(err)
		}
		c := p.c
		p = &played{T: t, c: c}
		p.start(dir)
		time.Sleep(time.Hour)
		t.Logf("after a restart: here %q, on the server %q, waits %+v, heard %+v", p.d.names(t, "open"), c.names(), p.d.Changes(), p.heard)
		if !c.some(func(data string) bool { return data == "edited after that" }) {
			t.Error("what was saved is not on the server")
		}
		finish(t, p.d)
	})
}

// TestABackupThatStays has the move of a backup fail after some seconds. A program that has waited for it writes the file anew.
func TestABackupThatStays(t *testing.T) {
	stuck, rounds := 0, 100
	for i := range rounds {
		synctest.Test(t, func(t *testing.T) {
			p := play(t, t.TempDir())
			p.c.with(func() {
				p.c.fail = func(what, _ string) error {
					if what == "move" {
						return ErrLocked
					}
					return nil
				}
			})
			p.renames(another, "open/Plan.txt", "open/Plan.old")
			time.Sleep(aside - time.Second)
			p.c.with(func() { p.c.slow = 3 * time.Second })
			time.Sleep(2 * time.Second)
			// The server is busy with the move by now.
			f, err := p.d.Create(p.by(saver), "open/Plan.txt", true)
			if err != nil {
				return
			}
			put(t, f, "the new plan")
			shut(t, f)
			p.c.with(func() { p.c.fail, p.c.slow = nil, 0 })
			time.Sleep(time.Hour)
			if !p.c.some(func(data string) bool { return data == "the new plan" }) {
				stuck++
				if stuck == 1 {
					t.Logf("round %d: an hour later: here %q, on the server %q, waits %+v, heard %+v", i, p.d.names(t, "open"), p.c.names(), p.d.Changes(), p.heard)
				}
			}
			_ = p.d.Allow(nil, "", t.Logf)
		})
	}
	t.Logf("in %d of %d rounds the new version waits for ever", stuck, rounds)
	if stuck > 0 {
		t.Fail()
	}
}

// TestAFolderOverUnsentFiles has somebody delete a folder while something that was saved in it here is not on the server yet, and a
// program here moves another folder there.
func TestAFolderOverUnsentFiles(t *testing.T) {
	for _, isNew := range []bool{false, true} {
		t.Run(fmt.Sprint("a new folder: ", isNew), func(t *testing.T) { overUnsentFiles(t, isNew) })
	}
}

// overUnsentFiles has the folder that is moved there on the server, or only here.
func overUnsentFiles(t *testing.T, isNew bool) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		c.folders["open/in"], c.folders["open/out"] = true, true
		c.save("open/in/a.txt", "a of in")
		d, _ := bench(t, c, t.TempDir())
		looks(t, d)
		d.names(t, "open/in")
		d.over(t, "open/in/a.txt", "a of in, saved here")
		time.Sleep(20 * time.Second)
		c.with(func() {
			c.fail = func(what, p string) error {
				if what == "put" && strings.HasPrefix(p, "open/out/") || p == "open/new" {
					return ErrLocked
				}
				return nil
			}
		})
		d.make(t, "open/out/a.txt", "only here")
		time.Sleep(10 * time.Second)
		c.with(func() { delete(c.folders, "open/out") })
		looks(t, d)
		t.Logf("the folder: %q", d.names(t, "open"))
		from := "open/in"
		if isNew {
			from = "open/new"
			if _, err := d.Mkdir(t.Context(), from); err != nil {
				t.Fatal(err)
			}
			d.make(t, "open/new/a.txt", "a of new")
		}
		err := d.Rename(t.Context(), from, "open/out", true)
		t.Logf("moving: %v; the folder: %q, in it %q", err, d.names(t, "open"), func() []string {
			if err != nil {
				return nil
			}
			return d.names(t, "open/out")
		}())
		c.with(func() { c.fail = nil })
		time.Sleep(time.Hour)
		t.Logf("the server: %q", c.names())
		if !c.some(func(data string) bool { return data == "only here" }) {
			t.Error("what was saved here is gone")
		}
		if !c.some(func(data string) bool { return data == "a of in, saved here" }) || isNew && !c.some(func(data string) bool { return data == "a of new" }) {
			t.Error("what was in the folder is gone")
		}
		finish(t, d)
	})
}

// TestClosedAndOpenAgain closes a folder for a moment. A program has read a file before that which had just got the name of a backup. It
// has not seen what somebody else saves there after that, and does not write over it.
func TestClosedAndOpenAgain(t *testing.T) {
	for how := range ways {
		t.Run(fmt.Sprint(how), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := play(t, t.TempDir())
				p.renames(another, "open/Plan.txt", "open/Plan.old")
				f, _ := p.opens(saver, "open/Plan.old")
				f.Done()
				time.Sleep(2 * time.Minute)
				for _, folders := range [][]string{nil, {"open"}} {
					if err := p.d.Allow(folders, "", t.Logf); err != nil {
						t.Fatal(err)
					}
					p.d.AllowDeleting(folders)
					if _, err := p.d.Rescue(t.TempDir()); err != nil {
						t.Fatal(err)
					}
				}
				p.c.save("open/Plan.old", "of somebody else")
				time.Sleep(time.Minute)
				err := saves(t, p.d, "open/Plan.old", "from here, once more", how, saver)
				if err != nil && !(how == 3 && errors.Is(err, ErrChanged)) {
					// That one goes on with what is in the file, and the version that it has read is not there any more.
					t.Fatal(err)
				}
				time.Sleep(time.Minute)
				expect(t, "the file", p.c.has("open/Plan.old"), "of somebody else")
				if err == nil && !p.c.some(func(data string) bool { return data == "from here, once more" }) {
					t.Errorf("what was saved here is not there: %q", p.c.names())
				}
				finish(t, p.d)
			})
		})
	}
}

// TestAnotherFileOfTheSameSize has somebody put another file in the place of one that a program has read. It has the same size and the
// same time, and is not the same all the same.
func TestAnotherFileOfTheSameSize(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := play(t, t.TempDir())
		p.c.save("open/Copy.txt", "the old copy")
		looks(t, p.d)
		f, _ := p.opens(saver, "open/Plan.txt")
		f.Done()
		p.c.with(func() {
			other := p.c.files["open/Copy.txt"]
			other.modified = p.c.files["open/Plan.txt"].modified
			delete(p.c.files, "open/Copy.txt")
			p.c.files["open/Plan.txt"] = other
		})
		if err := saves(t, p.d, "open/Plan.txt", "from here", 0, saver); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		expect(t, "the file", p.c.has("open/Plan.txt"), "the old copy")
		if !p.c.some(func(data string) bool { return data == "from here" }) {
			t.Errorf("what was saved here is not there: %q", p.c.names())
		}
		finish(t, p.d)
	})
}

// TestWhatCameWhileAListingWasOnItsWay puts what went to the server from here into a listing that was asked for before that. What the
// listing has itself counts if it is newer, or another file.
func TestWhatCameWhileAListingWasOnItsWay(t *testing.T) {
	tag := func(id string, turn int) string { return fmt.Sprintf("\"{%s},%d\"", id, turn) }
	for _, one := range []struct {
		name       string
		has, later Entry
		want       string
	}{
		{"not there yet", Entry{Name: "other"}, Entry{Name: "a", ETag: tag("A", 1)}, tag("A", 1)},
		{"an older one", Entry{Name: "a", ETag: tag("A", 1)}, Entry{Name: "a", ETag: tag("A", 2)}, tag("A", 2)},
		{"a newer one", Entry{Name: "a", ETag: tag("A", 3)}, Entry{Name: "a", ETag: tag("A", 2)}, tag("A", 3)},
		{"another file", Entry{Name: "a", ETag: tag("B", 1)}, Entry{Name: "a", ETag: tag("A", 2)}, tag("B", 1)},
		{"a folder", Entry{Name: "a", Folder: true}, Entry{Name: "a", ETag: tag("A", 2)}, ""},
		{"no tag", Entry{Name: "a"}, Entry{Name: "a", ETag: tag("A", 2)}, tag("A", 2)},
	} {
		f := &folder{entries: []Entry{one.has}, byName: map[string]Entry{one.has.Name: one.has}, later: []Entry{one.later}}
		f.amend()
		expect(t, one.name, f.byName["a"].ETag, one.want)
		n := 0
		for _, e := range f.entries {
			if e.Name == "a" {
				n++
				expect(t, one.name+", in the list", e.ETag, one.want)
			}
		}
		expect(t, one.name+", how often", n, 1)
	}
}

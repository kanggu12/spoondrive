package drive

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// opens opens a file and reads all of it.
func (p *played) opens(program int, at string) (*File, string) {
	p.Helper()
	f, err := p.d.Open(p.by(program), at)
	if err != nil {
		p.Fatalf("%s: %v", at, err)
	}
	f = f.By(program).Shared()
	return f, p.reads(f)
}

// shows is opens for a program that only wants to read, as far as the drive hears. The drive hides such a file, and nobody should write to it.
func (p *played) shows(program int, at string) (*File, string) {
	p.Helper()
	f, err := p.d.Open(p.by(program), at)
	if err != nil {
		p.Fatalf("%s: %v", at, err)
	}
	f = f.By(program).Reading().Shared()
	return f, p.reads(f)
}

func (p *played) reads(f *File) string {
	p.Helper()
	buf := make([]byte, 1000)
	n, err := f.ReadAt(p.Context(), buf, 0)
	if err != nil && n == 0 {
		p.Errorf("reading %s: %v", f.here().path, err)
	}
	return string(buf[:n])
}

// overwrites writes a file anew in place, as an editor does that has read it.
func (p *played) overwrites(f *File, data string) {
	p.Helper()
	if err := f.Truncate(p.Context(), 0); err != nil {
		p.Fatalf("%s: %v", f.here().path, err)
	}
	put(p.T, f, data)
	if err := f.Flush(); err != nil {
		p.Error(err)
	}
}

// notes are the moves that the disk knows of.
func notes(dir string) int {
	all, _ := filepath.Glob(filepath.Join(dir, "*"+sails))
	return len(all)
}

func TestMoves(t *testing.T) {
	const old = "the old plan"
	for _, one := range []struct {
		name   string
		do     func(p *played)
		server []string
		brake  int
	}{
		{"another name in the same folder", func(p *played) {
			f, _ := p.opens(saver, "open/Plan.txt")
			p.renames(another, "open/Plan.txt", "open/May.txt")
			expect(p.T, "the folder", p.d.names(p.T, "open"), []string{"May.txt", "in/"})
			expect(p.T, "for who has it open", p.reads(f), old)
			p.overwrites(f, "written after that")
			shut(p.T, f)
			time.Sleep(time.Minute)
			p.plan("open/May.txt", "written after that", old)
		}, []string{"May.txt", "in/"}, 0},
		{"another folder, which gives it another tag and time", func(p *played) {
			f, _ := p.opens(saver, "open/Plan.txt")
			p.renames(another, "open/Plan.txt", "open/in/Plan.txt")
			expect(p.T, "the old folder", p.d.names(p.T, "open"), []string{"in/"})
			expect(p.T, "the new folder", p.d.names(p.T, "open/in"), []string{"Plan.txt"})
			expect(p.T, "in it", p.d.has(p.T, "open/in/Plan.txt"), old)
			p.overwrites(f, "written after that")
			shut(p.T, f)
			time.Sleep(time.Minute)
			p.plan("open/in/Plan.txt", "written after that", old)
		}, []string{"in/", "in/Plan.txt"}, 0},
		{"another folder, and it is too large to keep all of it here", func(p *played) {
			// Then only the move says that the version with the other tag is still the one that this program has read.
			large := strings.Repeat("a large plan", 400_000)
			p.c.save("open/Plan.txt", large)
			looks(p.T, p.d)
			f, _ := p.opens(saver, "open/Plan.txt")
			shut(p.T, f)
			p.renames(another, "open/Plan.txt", "open/in/Plan.txt")
			looks(p.T, p.d)
			reads := 0
			p.c.with(func() { reads = p.c.reads })
			f, err := p.d.Open(p.by(saver), "open/in/Plan.txt")
			if err != nil {
				p.Fatal(err)
			}
			p.overwrites(f.By(saver).Shared(), "written after that")
			shut(p.T, f)
			time.Sleep(time.Minute)
			p.plan("open/in/Plan.txt", "written after that", old, large)
			p.c.with(func() { expect(p.T, "how often it was read again", p.c.reads-reads, 0) })
		}, []string{"in/", "in/Plan.txt"}, 0},
		{"a colleague saves it in the same moment", func(p *played) {
			f, _ := p.opens(saver, "open/Plan.txt")
			time.Sleep(5 * time.Second)
			p.c.with(func() {
				p.c.arrives = func(what, at string) {
					if what == "move" {
						p.c.save(at, "of a coll...")
					}
				}
			})
			p.renames(saver, "open/Plan.txt", "open/in/Plan.txt")
			p.c.with(func() { p.c.arrives = nil })
			p.overwrites(f, "from here")
			shut(p.T, f)
			time.Sleep(time.Minute)
			expect(p.T, "of the colleague", p.c.has("open/in/Plan.txt"), "of a coll...")
			all := p.c.names()
			if len(all) != 3 || !strings.HasPrefix(all[1], "in/Plan (conflict") || p.c.has("open/"+all[1]) != "from here" {
				p.Errorf("on the server: %q", all)
			}
			p.c.remove("open/" + all[1])
		}, []string{"in/", "in/Plan.txt"}, 0},
		{"a colleague saves it where no versions are kept", func(p *played) {
			f, _ := p.opens(saver, "open/Plan.txt")
			time.Sleep(5 * time.Second)
			p.c.with(func() {
				p.c.arrives = func(what, at string) {
					if what == "move" {
						p.c.save(at, "of a coll...")
						p.c.with(func() { p.c.files[at].older = nil })
					}
				}
			})
			p.renames(saver, "open/Plan.txt", "open/May.txt")
			p.c.with(func() { p.c.arrives = nil })
			p.overwrites(f, "from here")
			shut(p.T, f)
			time.Sleep(time.Minute)
			expect(p.T, "of the colleague", p.c.has("open/May.txt"), "of a coll...")
			all := p.c.names()
			expect(p.T, "how many files there are", len(all), 3)
			p.c.remove("open/" + all[0])
		}, []string{"May.txt", "in/"}, 0},
		{"a colleague saves it in the same moment, and it stays in its folder", func(p *played) {
			// The tag goes up by one, as with a move, and the size is the same. Only the label of the version says it.
			p.c.save("open/Plan.txt", "an old plan.")
			looks(p.T, p.d)
			f, _ := p.opens(saver, "open/Plan.txt")
			time.Sleep(5 * time.Second)
			p.c.with(func() {
				p.c.arrives = func(what, at string) {
					if what == "move" {
						p.c.save(at, "of a coll...")
					}
				}
			})
			p.renames(saver, "open/Plan.txt", "open/May.txt")
			p.c.with(func() { p.c.arrives = nil })
			p.overwrites(f, "from here")
			shut(p.T, f)
			time.Sleep(time.Minute)
			expect(p.T, "of the colleague", p.c.has("open/May.txt"), "of a coll...")
			all := p.c.names()
			expect(p.T, "how many files there are", len(all), 3)
			p.c.remove("open/" + all[0])
		}, []string{"May.txt", "in/"}, 0},
		{"only the letters are other ones", func(p *played) {
			p.renames(saver, "open/Plan.txt", "open/PLAN.txt")
			expect(p.T, "the folder", p.d.names(p.T, "open"), []string{"PLAN.txt", "in/"})
			p.renames(saver, "open/in", "open/IN")
			expect(p.T, "the folder", p.d.names(p.T, "open"), []string{"IN/", "PLAN.txt"})
		}, []string{"IN/", "PLAN.txt"}, 0},
		{"what was saved goes first", func(p *played) {
			f, _ := p.opens(saver, "open/Plan.txt")
			p.overwrites(f, "the new plan")
			shut(p.T, f)
			p.renames(another, "open/Plan.txt", "open/May.txt")
			p.plan("open/May.txt", "the new plan", old)
			f, _ = p.opens(saver, "open/May.txt")
			p.overwrites(f, "newer")
			shut(p.T, f)
			time.Sleep(time.Minute)
			p.plan("open/May.txt", "newer", old, "the new plan")
		}, []string{"May.txt", "in/"}, 0},
		{"into a folder that is only here", func(p *played) {
			if _, err := p.d.Mkdir(p.Context(), "open/new"); err != nil {
				p.Fatal(err)
			}
			if _, err := p.d.Mkdir(p.Context(), "open/new/er"); err != nil {
				p.Fatal(err)
			}
			p.renames(saver, "open/Plan.txt", "open/new/er/Plan.txt")
			p.plan("open/new/er/Plan.txt", old)
		}, []string{"in/", "new/", "new/er/", "new/er/Plan.txt"}, 0},
		{"out of what can be deleted", func(p *played) {
			p.d.AllowDeleting([]string{"open/in"})
			cannot(p.T, "from where nothing can go", p.d.Rename(p.by(saver), "open/Plan.txt", "open/May.txt", true), ErrStays)
			p.c.save("open/in/x.txt", "x")
			p.renames(saver, "open/in/x.txt", "open/x.txt")
			cannot(p.T, "and back", p.d.Rename(p.by(saver), "open/x.txt", "open/in/x.txt", true), ErrStays)
		}, []string{"Plan.txt", "in/", "x.txt"}, 1},
		{"what is refused", func(p *played) {
			p.c.save("open/Other.txt", "other")
			p.c.with(func() { p.c.folders["open/in/deep"] = true })
			looks(p.T, p.d)
			for _, one := range []struct {
				from, to string
				want     error
			}{
				{"open/Plan.txt", "open/Other.txt", ErrExists}, {"open/in", "open/Other.txt", ErrExists}, {"open/Plan.txt", "open/in", ErrExists},
				{"open/Plan.txt", "open/in/Plan.tmp", ErrStays}, {"open/in", "open/in~", ErrStays}, {"open/in", "open/in/deep/in", ErrStays},
				{"open", "open/x", ErrClosed}, {"open/Plan.txt", "shut/Plan.txt", ErrClosed}, {"shut/Theirs.txt", "open/Theirs.txt", ErrClosed},
				{"open/Plan.txt", "open/a:b", ErrName}, {"open/None.txt", "open/x.txt", ErrNotFound},
			} {
				cannot(p.T, one.from+" to "+one.to, p.d.Rename(p.by(saver), one.from, one.to, true), one.want)
			}
			expect(p.T, "requests", len(p.c.requests()), 0)
			// Somebody took the name, and nobody here knows.
			p.c.save("open/May.txt", "of a colleague")
			cannot(p.T, "a name that is taken", p.d.Rename(p.by(saver), "open/Plan.txt", "open/May.txt", true), ErrExists)
			expect(p.T, "of the colleague", p.c.has("open/May.txt"), "of a colleague")
			expect(p.T, "the folder", p.d.names(p.T, "open"), []string{"May.txt", "Other.txt", "Plan.txt", "in/"})
			// Another file has the name of the one that was listed.
			time.Sleep(time.Second)
			p.c.remove("open/Other.txt")
			p.c.save("open/Other.txt", "another one")
			cannot(p.T, "another file", p.d.Rename(p.by(saver), "open/Other.txt", "open/x.txt", true), ErrBusy)
		}, []string{"May.txt", "Other.txt", "Plan.txt", "in/", "in/deep/"}, 0},
		{"somebody writes to it", func(p *played) {
			f, _ := p.opens(saver, "open/Plan.txt")
			if err := f.Truncate(p.Context(), 0); err != nil {
				p.Fatal(err)
			}
			put(p.T, f, "half")
			cannot(p.T, "the file", p.d.Rename(p.by(another), "open/Plan.txt", "open/May.txt", true), ErrBusy)
			shut(p.T, f)
			g, err := p.d.Create(p.by(saver), "open/in/x.txt", true)
			if err != nil {
				p.Fatal(err)
			}
			put(p.T, g, "half")
			cannot(p.T, "its folder", p.d.Rename(p.by(another), "open/in", "open/out", true), ErrBusy)
			shut(p.T, g)
			p.renames(another, "open/in", "open/out")
			expect(p.T, "in it", p.c.has("open/out/x.txt"), "half")
		}, []string{"Plan.txt", "out/", "out/x.txt"}, 0},
		{"a folder with all that is in it", func(p *played) {
			for _, at := range []string{"open/in/a.txt", "open/in/deep/b.txt"} {
				p.c.with(func() { p.c.folders["open/in/deep"] = true })
				p.c.save(at, "of "+at)
			}
			f, _ := p.opens(saver, "open/in/deep/b.txt")
			p.d.over(p.T, "open/in/a.txt", "saved before")
			p.writes(saver, "open/in/deep/new.txt", "new")
			p.writes(saver, "open/in/deep/x.tmp", "only here")
			p.renames(another, "open/in", "open/out")
			expect(p.T, "the folder", p.d.names(p.T, "open"), []string{"Plan.txt", "out/"})
			expect(p.T, "in it", p.d.names(p.T, "open/out"), []string{"a.txt", "deep/"})
			expect(p.T, "further down", p.d.names(p.T, "open/out/deep"), []string{"b.txt", "new.txt", "x.tmp"})
			expect(p.T, "for who has one open", p.reads(f), "of open/in/deep/b.txt")
			p.overwrites(f, "saved after")
			shut(p.T, f)
			p.d.over(p.T, "open/out/a.txt", "saved after too")
			if _, err := p.d.Create(p.Context(), "open/in/deep/late.txt", true); !errors.Is(err, ErrNotFound) {
				p.Errorf("a file in the old place: %v", err)
			}
			time.Sleep(time.Minute)
			expect(p.T, "b.txt", p.c.has("open/out/deep/b.txt"), "saved after")
			expect(p.T, "a.txt", p.c.has("open/out/a.txt"), "saved after too")
			expect(p.T, "requests", p.c.requests(), []string{"move folder open/in"})
			// The way back is a move like any other.
			p.renames(another, "open/out", "open/in")
			expect(p.T, "back again", p.d.names(p.T, "open/in/deep"), []string{"b.txt", "new.txt", "x.tmp"})
			expect(p.T, "in b.txt", p.d.has(p.T, "open/in/deep/b.txt"), "saved after")
		}, []string{"Plan.txt", "in/", "in/a.txt", "in/deep/", "in/deep/b.txt", "in/deep/new.txt"}, 0},
		{"programs go on while it moves", func(p *played) {
			p.c.save("open/in/a.txt", "a")
			p.d.over(p.T, "open/in/a.txt", "saved before")
			time.Sleep(10 * time.Second)
			f, _ := p.opens(saver, "open/in/a.txt")
			p.c.with(func() { p.c.slow = 5 * time.Second })
			done := make(chan error)
			go func() { done <- p.d.Rename(p.by(another), "open/in", "open/out", true) }()
			time.Sleep(time.Second)
			p.overwrites(f, "saved meanwhile")
			shut(p.T, f)
			made := make(chan error)
			go func() {
				_, err := p.d.Create(p.by(saver), "open/in/new.txt", true)
				made <- err
			}()
			if err := <-done; err != nil {
				p.Error(err)
			}
			// The system would ask for it in the new place.
			if err := <-made; !errors.Is(err, ErrNotFound) {
				p.Errorf("a new file in the old place: %v", err)
			}
			time.Sleep(time.Minute)
			expect(p.T, "a.txt", p.c.has("open/out/a.txt"), "saved meanwhile")
		}, []string{"Plan.txt", "out/", "out/a.txt"}, 0},
	} {
		t.Run(one.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				dir := t.TempDir()
				p := &played{T: t, c: newCabinet()}
				p.c.folders["open/in"] = true
				p.start(dir)
				one.do(p)
				expect(t, "the server", p.c.names(), one.server)
				expect(t, "the bin", p.c.thrown(), []string{})
				expect(t, "the brake", p.brake.count(), one.brake)
				expect(t, "notes on the disk", notes(dir), 0)
				finish(t, p.d)
			})
		})
	}
}

// TestMovesWithoutAnAnswer breaks each request off in each way, with something saved meanwhile, and once more with a new start of the
// drive in between.
func TestMovesWithoutAnAnswer(t *testing.T) {
	for _, one := range []struct {
		name   string
		broken func(c *cabinet)
		moved  bool
		// soon is whether the program hears the right thing.
		soon bool
	}{
		{"it arrived", func(c *cabinet) { c.lose = func(what, _ string) bool { return strings.HasPrefix(what, "move") } }, true, true},
		{"it did not arrive", func(c *cabinet) {
			c.fail = func(what, _ string) error {
				if strings.HasPrefix(what, "move") {
					return ErrUnsure
				}
				return nil
			}
		}, false, false},
		{"it arrives late", func(c *cabinet) {
			c.delays = func(what, _ string) time.Duration {
				if strings.HasPrefix(what, "move") {
					return time.Minute
				}
				return 0
			}
		}, true, false},
		{"nothing answers for a while", func(c *cabinet) {
			c.lose = func(what, _ string) bool {
				c.fail = func(string, string) error { return ErrOffline }
				time.AfterFunc(5*time.Minute, func() { c.with(func() { c.fail = nil }) })
				return true
			}
		}, true, false},
	} {
		for _, folder := range []bool{false, true} {
			for _, restart := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s, folder %v, restart %v", one.name, folder, restart), func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						dir := t.TempDir()
						p := &played{T: t, c: newCabinet()}
						p.c.folders["open/in"], p.c.folders["open/out"] = true, true
						p.c.save("open/in/a.txt", "a")
						p.start(dir)
						from, to := "open/in/a.txt", "open/out/a.txt"
						if folder {
							from, to = "open/in", "open/out/in"
						}
						// With a draft, there is something to write to.
						p.d.over(t, "open/in/a.txt", "saved before")
						time.Sleep(20 * time.Second)
						f, _ := p.opens(saver, "open/in/a.txt")
						p.c.with(func() { one.broken(p.c) })
						began, done := time.Now(), make(chan error)
						go func() { done <- p.d.Rename(p.by(another), from, to, true) }()
						synctest.Wait()
						if !one.soon {
							p.overwrites(f, "saved meanwhile")
						}
						err := <-done
						if one.soon && err != nil || !one.soon && !errors.Is(err, ErrBusy) {
							t.Errorf("what the program hears: %v", err)
						}
						if took := time.Since(began); took > awaited+time.Second {
							t.Errorf("the answer took %v", took)
						}
						if one.soon {
							p.overwrites(f, "saved meanwhile")
						}
						shut(t, f)
						expect(t, "requests", len(p.c.requests()), 1)
						if restart {
							finish(t, p.d)
							p = &played{T: t, c: p.c}
							p.start(dir)
						}
						time.Sleep(20 * time.Minute)
						at, gone := "open/in/a.txt", "open/out/in/a.txt"
						if one.moved {
							at = to
							if folder {
								at, gone = "open/out/in/a.txt", "open/in/a.txt"
							}
						}
						expect(t, at, p.c.has(at), "saved meanwhile")
						expect(t, gone, p.c.has(gone), "nothing")
						expect(t, "here", p.d.has(t, at), "saved meanwhile")
						all := p.c.names()
						if folder && one.moved && slices.Contains(all, "in/") {
							t.Errorf("the old folder is there again: %q", all)
						}
						expect(t, "how many files there are", len(slices.DeleteFunc(all, func(n string) bool { return strings.HasSuffix(n, "/") })), 2)
						expect(t, "requests after that", len(p.c.requests()), 0)
						expect(t, "notes on the disk", notes(dir), 0)
						finish(t, p.d)
					})
				})
			}
		}
	}
}

// TestAnotherOneHasTheNewName loses a request to move something, and a colleague makes a file or a folder with the new name before
// anybody could look. That is not the one that was to be moved.
func TestAnotherOneHasTheNewName(t *testing.T) {
	for _, folder := range []bool{false, true} {
		t.Run(fmt.Sprint(folder), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				dir := t.TempDir()
				p := &played{T: t, c: newCabinet()}
				p.c.folders["open/in"] = true
				p.c.save("open/in/a.txt", "a")
				p.start(dir)
				from, to := "open/in/a.txt", "open/in/b.txt"
				if folder {
					from, to = "open/in", "open/out"
				}
				p.c.with(func() {
					p.c.fail = func(what, _ string) error {
						if !strings.HasPrefix(what, "move") {
							return nil
						}
						if folder {
							p.c.folders[to] = true
						} else {
							p.c.store(to, []byte("of a colleague"))
						}
						return ErrUnsure
					}
				})
				cannot(t, "without an answer", p.d.Rename(p.by(another), from, to, true), ErrBusy)
				time.Sleep(20 * time.Minute)
				want := []string{"Plan.txt", "in/", "in/a.txt", "in/b.txt"}
				if folder {
					want = []string{"Plan.txt", "in/", "in/a.txt", "out/"}
				}
				expect(t, "the server", p.c.names(), want)
				expect(t, "the file", p.d.has(t, "open/in/a.txt"), "a")
				looks(t, p.d)
				if !folder {
					expect(t, "of the colleague", p.d.has(t, to), "of a colleague")
				}
				p.d.over(t, "open/in/a.txt", "saved after that")
				time.Sleep(time.Minute)
				expect(t, "where it is saved", p.c.has("open/in/a.txt"), "saved after that")
				expect(t, "notes on the disk", notes(dir), 0)
				finish(t, p.d)
			})
		})
	}
}

// TestAProgramBeginsToWrite asks for a file to be deleted and moved while another program has just begun to change it, and what is in it
// is still on its way here.
func TestAProgramBeginsToWrite(t *testing.T) {
	for _, one := range []struct {
		name string
		do   func(p *played) error
	}{
		{"deleted", func(p *played) error { return p.d.Remove(p.by(another), "open/Plan.txt", nil) }},
		{"moved", func(p *played) error { return p.d.Rename(p.by(another), "open/Plan.txt", "open/in/Plan.txt", true) }},
	} {
		t.Run(one.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := &played{T: t, c: newCabinet()}
				p.c.folders["open/in"] = true
				p.start(t.TempDir())
				looks(t, p.d)
				f, err := p.d.Open(p.by(saver), "open/Plan.txt")
				if err != nil {
					t.Fatal(err)
				}
				f = f.By(saver).Shared()
				p.c.with(func() { p.c.slowRead = 5 * time.Second })
				wrote := make(chan error)
				go func() { _, err := f.WriteAt(p.Context(), []byte("The"), 0); wrote <- err }()
				time.Sleep(time.Second)
				cannot(t, one.name, one.do(p), errWriting)
				if err := <-wrote; err != nil {
					t.Error(err)
				}
				shut(t, f)
				time.Sleep(time.Minute)
				expect(t, "requests", len(p.c.requests()), 0)
				p.plan("open/Plan.txt", "The old plan", "the old plan")
				finish(t, p.d)
			})
		})
	}
}

// TestMovedAndGone has somebody take away the folder before anybody could find out where it is.
func TestMovedAndGone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		p := &played{T: t, c: newCabinet()}
		p.c.folders["open/in"] = true
		p.c.save("open/in/a.txt", "a")
		p.start(dir)
		p.d.over(t, "open/in/a.txt", "saved before")
		time.Sleep(20 * time.Second)
		f, _ := p.opens(saver, "open/in/a.txt")
		p.c.with(func() {
			p.c.lose = func(string, string) bool {
				p.c.fail = func(string, string) error { return ErrOffline }
				return true
			}
		})
		cannot(t, "without an answer", p.d.Rename(p.by(another), "open/in", "open/out", true), ErrBusy)
		p.overwrites(f, "saved meanwhile")
		shut(t, f)
		p.c.with(func() {
			delete(p.c.folders, "open/out")
			delete(p.c.files, "open/out/a.txt")
			p.c.fail, p.c.lose = nil, nil
		})
		time.Sleep(20 * time.Minute)
		expect(t, "the server, where nobody made the folder again", p.c.names(), []string{"Plan.txt"})
		expect(t, "what waits", len(p.d.Changes()), 1)
		expect(t, "what a person hears", len(p.heard), 1)
		expect(t, "notes on the disk", notes(dir), 1)
		// It can still be read, and taken away.
		expect(t, "in it", p.d.has(t, "open/in/a.txt"), "saved meanwhile")
		finish(t, p.d)
		p = &played{T: t, c: p.c}
		p.start(dir)
		time.Sleep(20 * time.Minute)
		expect(t, "the server after a restart", p.c.names(), []string{"Plan.txt"})
		expect(t, "what waits after a restart", len(p.d.Changes()), 1)
		p.c.with(func() { p.c.folders["open/in"] = true })
		finish(t, p.d)
	})
}

// TestNamesOfBackups has programs and people give a file the name of a backup.
func TestNamesOfBackups(t *testing.T) {
	const old, fresh = "the old plan", "the new plan"
	for _, one := range []struct {
		name               string
		do                 func(p *played)
		server, bin, heard []string
	}{
		{"sed -i.bak: the new one is the next version, and the backup a new file", func(p *played) {
			p.writes(saver, "open/sedXy12Z", fresh)
			p.renames(saver, "open/Plan.txt", "open/Plan.txt.bak")
			expect(p.T, "in between", p.d.names(p.T, "open"), []string{"Plan.txt.bak", "sedXy12Z"})
			p.renames(saver, "open/sedXy12Z", "open/Plan.txt")
			time.Sleep(time.Minute)
			p.plan("open/Plan.txt", fresh, old)
			expect(p.T, "the backup", p.c.has("open/Plan.txt.bak"), old)
			expect(p.T, "requests", len(p.c.requests()), 0)
		}, []string{"Plan.txt", "Plan.txt.bak"}, nil, nil},
		{"perl -i.bak: it is written anew", func(p *played) {
			p.renames(saver, "open/Plan.txt", "open/Plan.bak")
			p.writes(saver, "open/Plan.txt", fresh)
			time.Sleep(time.Minute)
			p.plan("open/Plan.txt", fresh, old)
			expect(p.T, "the backup", p.c.has("open/Plan.bak"), old)
		}, []string{"Plan.bak", "Plan.txt"}, nil, nil},
		{"the backup is deleted once all is well", func(p *played) {
			p.renames(saver, "open/Plan.txt", "open/Plan.bak")
			p.writes(saver, "open/Plan.txt", fresh)
			p.removes(saver, "open/Plan.bak")
			time.Sleep(time.Minute)
			p.plan("open/Plan.txt", fresh, old)
		}, []string{"Plan.txt"}, nil, nil},
		{"the old one had just been saved here", func(p *played) {
			p.d.over(p.T, "open/Plan.txt", "saved before")
			p.renames(saver, "open/Plan.txt", "open/Plan.bak")
			p.writes(saver, "open/Plan.txt", fresh)
			time.Sleep(time.Minute)
			p.plan("open/Plan.txt", fresh, old, "saved before")
			expect(p.T, "the backup", p.c.has("open/Plan.bak"), "saved before")
		}, []string{"Plan.bak", "Plan.txt"}, nil, nil},
		{"the network is away while the backup is fetched", func(p *played) {
			p.renames(saver, "open/Plan.txt", "open/Plan.bak")
			p.c.with(func() { p.c.fail = func(string, string) error { return ErrOffline } })
			p.writes(saver, "open/Plan.txt", fresh)
			time.Sleep(10 * time.Minute)
			p.c.with(func() { p.c.fail = nil })
			time.Sleep(10 * time.Minute)
			p.plan("open/Plan.txt", fresh, old)
			expect(p.T, "the backup", p.c.has("open/Plan.bak"), old)
		}, []string{"Plan.bak", "Plan.txt"}, nil, nil},
		{"a person gives it that name", func(p *played) {
			f, _ := p.opens(saver, "open/Plan.txt")
			p.renames(another, "open/Plan.txt", "open/Plan.old")
			expect(p.T, "at once", p.d.names(p.T, "open"), []string{"Plan.old"})
			expect(p.T, "in it", p.d.has(p.T, "open/Plan.old"), old)
			time.Sleep(2 * time.Minute)
			p.plan("open/Plan.old", old)
			expect(p.T, "for who has it open", p.reads(f), old)
			shut(p.T, f)
			p.d.over(p.T, "open/Plan.old", "changed")
			time.Sleep(time.Minute)
			p.plan("open/Plan.old", "changed", old)
		}, []string{"Plan.old"}, nil, nil},
		{"and writes to it", func(p *played) {
			p.renames(another, "open/Plan.txt", "open/Plan.old")
			p.d.over(p.T, "open/Plan.old", "changed")
			time.Sleep(3 * time.Minute)
			p.plan("open/Plan.old", "changed", old)
		}, []string{"Plan.old"}, nil, nil},
		{"and deletes it", func(p *played) {
			p.renames(another, "open/Plan.txt", "open/Plan.old")
			if _, err := p.d.MayRemove(p.Context(), "open/Plan.old"); err != nil {
				p.Error(err)
			}
			p.removes(another, "open/Plan.old")
			expect(p.T, "the folder", p.d.names(p.T, "open"), []string{})
			expect(p.T, "the bin, at once", len(p.c.thrown()), 1)
			time.Sleep(3 * time.Minute)
		}, nil, []string{"open/Plan.txt: " + old}, nil},
		{"and then another one", func(p *played) {
			p.renames(another, "open/Plan.txt", "open/Plan.old")
			p.renames(another, "open/Plan.old", "open/May.txt")
			p.plan("open/May.txt", old)
			time.Sleep(3 * time.Minute)
		}, []string{"May.txt"}, nil, nil},
		{"and takes that back", func(p *played) {
			p.renames(another, "open/Plan.txt", "open/Plan.old")
			p.renames(another, "open/Plan.old", "open/Plan.txt")
			time.Sleep(3 * time.Minute)
			p.plan("open/Plan.txt", old)
			expect(p.T, "requests", len(p.c.requests()), 0)
		}, []string{"Plan.txt"}, nil, nil},
		{"somebody else has a file with that name by then", func(p *played) {
			p.renames(another, "open/Plan.txt", "open/Plan.old")
			p.c.save("open/Plan.old", "of a colleague")
			time.Sleep(3 * time.Minute)
			expect(p.T, "the folder", p.d.names(p.T, "open"), []string{"Plan.old", "Plan.txt"})
			expect(p.T, "of the colleague", p.d.has(p.T, "open/Plan.old"), "of a colleague")
			p.plan("open/Plan.txt", old)
		}, []string{"Plan.old", "Plan.txt"}, nil, []string{"open/Plan.txt"}},
		{"its folder moves before the minute is over", func(p *played) {
			p.c.with(func() { p.c.folders["open/in"] = true })
			p.c.save("open/in/a.txt", "a")
			looks(p.T, p.d)
			p.renames(another, "open/in/a.txt", "open/in/a.old")
			p.renames(another, "open/in", "open/out")
		}, []string{"Plan.txt", "out/", "out/a.old"}, nil, nil},
		{"the drive ends before the minute is over", func(p *played) {
			p.renames(another, "open/Plan.txt", "open/Plan.old")
			time.Sleep(10 * time.Second)
			ctx, stop := context.WithTimeout(p.Context(), time.Minute)
			defer stop()
			p.d.Settle(ctx)
			p.plan("open/Plan.old", old)
		}, []string{"Plan.old"}, nil, nil},
	} {
		t.Run(one.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := play(t, t.TempDir())
				one.do(p)
				expect(t, "the server", p.c.names(), one.server)
				expect(t, "the bin", p.c.thrown(), one.bin)
				var heard []string
				p.mu.Lock()
				for _, h := range p.heard {
					heard = append(heard, h.Path)
				}
				p.mu.Unlock()
				expect(t, "what a person hears of", heard, one.heard)
				finish(t, p.d)
			})
		})
	}
}

// TestAnOldNameWithAnotherFile has a program with a file on its screen while its folder gets another name here, and another folder with
// a file of the same name takes its place. The program knows only the name.
func TestAnOldNameWithAnotherFile(t *testing.T) {
	for how := range ways {
		t.Run(fmt.Sprint(how), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := newCabinet()
				for _, p := range []string{"open/Now", "open/Next"} {
					c.folders[p] = true
				}
				c.save("open/Now/Plan.txt", "of May")
				c.save("open/Next/Plan.txt", "of June")
				d, _ := bench(t, c, t.TempDir())
				const editor, other = 7, 8
				if got := readBy(t, d, "open/Now/Plan.txt", editor); got != "of May" {
					t.Fatalf("%q", got)
				}
				d.move(t, "open/Now", "open/May")
				d.move(t, "open/Next", "open/Now")
				if err := saves(t, d, "open/Now/Plan.txt", "of May, and more", how, editor); err != nil {
					t.Fatal(err)
				}
				time.Sleep(time.Hour)
				if c.has("open/Now/Plan.txt") != "of June" || !c.some(func(data string) bool { return data == "of May, and more" }) || c.has("open/May/Plan.txt") != "of May" {
					t.Errorf("June has %q, and there is %q", c.has("open/Now/Plan.txt"), c.names())
				}
				// One that has read nothing means what is there.
				if err := saves(t, d, "open/Now/Plan.txt", "of July", how, other); err != nil {
					t.Fatal(err)
				}
				time.Sleep(time.Hour)
				expect(t, "copied over it", c.has("open/Now/Plan.txt"), "of July")
				finish(t, d)
			})
		})
	}
}

// TestAnOldNameWithANewFile is the same without another file there. What the program saves is a new one, and nobody else is in its way.
func TestAnOldNameWithANewFile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		d, _ := bench(t, c, t.TempDir())
		readBy(t, d, "open/Plan.txt", 7)
		d.move(t, "open/Plan.txt", "open/Old plan.txt")
		for _, one := range []struct {
			who  int
			text string
		}{{8, "of another one"}, {7, "of the first"}, {7, "of the first, again"}} {
			if err := saves(t, d, "open/Plan.txt", one.text, 0, one.who); err != nil {
				t.Fatal(err)
			}
		}
		time.Sleep(time.Hour)
		expect(t, "the server", c.names(), []string{"Old plan.txt", "Plan.txt"})
		expect(t, "what is there", c.has("open/Plan.txt"), "of the first, again")
		// It goes back to where it was, and the program goes on from there.
		d.delete(t, "open/Plan.txt")
		time.Sleep(time.Hour)
		d.move(t, "open/Old plan.txt", "open/Plan.txt")
		readBy(t, d, "open/Plan.txt", 7)
		if err := saves(t, d, "open/Plan.txt", "the next one", 0, 7); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Hour)
		expect(t, "the server", c.names(), []string{"Plan.txt"})
		expect(t, "what is there", c.has("open/Plan.txt"), "the next one")
		finish(t, d)
	})
}

// TestANewFileThatArrivedAfterAll loses the answer to a new file, and that is deleted or gets another name before anybody knows that
// the server has it. A colleague goes on with it there. The program that wrote it has not seen that.
func TestANewFileThatArrivedAfterAll(t *testing.T) {
	const p, editor, other = "open/New.txt", 7, 8
	for name, goes := range map[string]func(t *testing.T, d *Drive) error{
		"deleted": func(t *testing.T, d *Drive) error { return d.Remove(By(t.Context(), other), p, nil) },
		"moved":   func(t *testing.T, d *Drive) error { return d.Rename(By(t.Context(), other), p, "open/Old.txt", false) },
	} {
		for how := range ways {
			t.Run(fmt.Sprint(name, " ", how), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					c := newCabinet()
					d, _ := bench(t, c, t.TempDir())
					arrived := false
					c.with(func() {
						c.lose = func(what, _ string) bool { arrived = arrived || what == "put"; return true }
						c.fail = func(string, string) error {
							if arrived {
								return ErrOffline
							}
							return nil
						}
					})
					if err := saves(t, d, p, "first", 0, editor); err != nil {
						t.Fatal(err)
					}
					time.Sleep(10 * time.Second)
					expect(t, "what arrived", c.has(p), "first")
					if err := goes(t, d); err != nil {
						t.Fatal(err)
					}
					c.with(func() { c.fail, c.lose = nil, nil })
					c.save(p, "first, and of a colleague")
					time.Sleep(time.Hour)
					looks(t, d)
					if err := saves(t, d, p, "first, second", how, editor); err != nil {
						t.Fatal(err)
					}
					time.Sleep(time.Hour)
					if c.has(p) != "first, and of a colleague" || !c.some(func(data string) bool { return data == "first, second" }) {
						t.Errorf("it has %q, and there is %q", c.has(p), c.names())
					}
					finish(t, d)
				})
			})
		}
	}
}

// TestANewFileInThePlaceOfOneThatArrived is the same without a colleague. What the server has came from here, and is nobody else's.
func TestANewFileInThePlaceOfOneThatArrived(t *testing.T) {
	const p = "open/New.txt"
	for _, who := range []int{7, 8, 0} {
		t.Run(fmt.Sprint(who), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := newCabinet()
				d, _ := bench(t, c, t.TempDir())
				arrived := false
				c.with(func() {
					c.lose = func(what, _ string) bool { arrived = arrived || what == "put"; return true }
					c.fail = func(string, string) error {
						if arrived {
							return ErrOffline
						}
						return nil
					}
				})
				if err := saves(t, d, p, "first", 0, 7); err != nil {
					t.Fatal(err)
				}
				time.Sleep(10 * time.Second)
				d.delete(t, p)
				if err := saves(t, d, p, "second", 0, who); err != nil {
					t.Fatal(err)
				}
				c.with(func() { c.fail, c.lose = nil, nil })
				d.Retry()
				time.Sleep(time.Hour)
				expect(t, "names", c.names(), []string{"New.txt", "Plan.txt"})
				expect(t, "the server", c.has(p), "second")
				finish(t, d)
			})
		})
	}
}

// TestTheNextFileThere has another program here make the next file in the place of one that may have arrived. That is there for
// everybody then, also for who does not say which program it is.
func TestTheNextFileThere(t *testing.T) {
	const p = "open/New.txt"
	synctest.Test(t, func(t *testing.T) {
		c := newCabinet()
		d, _ := bench(t, c, t.TempDir())
		c.with(func() {
			c.fail = func(what, _ string) error {
				if what == "put" {
					return ErrOffline
				}
				return nil
			}
		})
		if err := saves(t, d, p, "first", 0, 7); err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Second)
		d.delete(t, p)
		c.with(func() { c.fail = nil })
		for _, one := range []struct {
			who  int
			text string
		}{{8, "of another one"}, {7, "second"}} {
			if err := saves(t, d, p, one.text, 0, one.who); err != nil {
				t.Fatal(err)
			}
			time.Sleep(time.Hour)
			expect(t, "names", c.names(), []string{"New.txt", "Plan.txt"})
			expect(t, "the server", c.has(p), one.text)
		}
		c.save(p, "of a colleague")
		looks(t, d)
		if err := saves(t, d, p, "third", 0, 0); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Hour)
		if c.has(p) != "of a colleague" || !c.some(func(data string) bool { return data == "third" }) {
			t.Errorf("it has %q, and there is %q", c.has(p), c.names())
		}
		finish(t, d)
	})
}

// TestAnOldVersionMovesToo has a program keep a file open that somebody else saves, and the file or its folder gets another name after
// that. What the program writes then belongs beside the file, and not under a name that is no more.
func TestAnOldVersionMovesToo(t *testing.T) {
	for _, m := range []struct{ from, to, file string }{{"open/in", "open/on", "open/on/c.txt"}, {"open/in/c.txt", "open/in/d.txt", "open/in/d.txt"}} {
		t.Run(m.to, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := &played{T: t, c: newCabinet()}
				p.c.folders["open/in"] = true
				p.c.save("open/in/c.txt", "one")
				p.start(t.TempDir())
				f, _ := p.opens(saver, "open/in/c.txt")
				put(t, f, "two")
				if err := f.Flush(); err != nil {
					t.Fatal(err)
				}
				time.Sleep(time.Minute)
				expect(t, "what went out", p.c.has("open/in/c.txt"), "two")
				p.c.save("open/in/c.txt", "of somebody else")
				time.Sleep(time.Minute)
				// The first one can be the old listing.
				for range 2 {
					_, _ = p.d.List(t.Context(), "open/in")
					time.Sleep(10 * time.Second)
				}
				p.renames(another, m.from, m.to)
				put(t, f, "three")
				shut(t, f)
				time.Sleep(time.Minute)
				expect(t, "the file", p.c.has(m.file), "of somebody else")
				var beside []string
				for _, name := range p.c.names() {
					switch at := "open/" + name; {
					case strings.HasPrefix(at, strings.TrimSuffix(m.file, ".txt")+" (conflict"):
						beside = append(beside, p.c.has(at))
					case at != m.file && at != parent(m.file)+"/" && at != "open/Plan.txt":
						t.Errorf("there is %s: %q", at, p.c.has(at))
					}
				}
				expect(t, "what is beside it", beside, []string{"three"})
				finish(t, p.d)
			})
		})
	}
}

// TestAFolderGetsItsNameLate gives a new folder its name while the server is making it under the first one, as when a person types it.
func TestAFolderGetsItsNameLate(t *testing.T) {
	for _, after := range []time.Duration{0, time.Second, 2 * time.Second, 5 * time.Second, 10 * time.Second, 20 * time.Second} {
		for _, full := range []bool{false, true} {
			t.Run(fmt.Sprintf("after %v, with a file %v", after, full), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					p := play(t, t.TempDir())
					p.c.with(func() { p.c.slow = 6 * time.Second })
					if _, err := p.d.Mkdir(p.by(saver), "open/New folder"); err != nil {
						t.Fatal(err)
					}
					want := []string{"Plan.txt", "Reports/"}
					if full {
						p.writes(saver, "open/New folder/a.txt", "a")
						want = append(want, "Reports/a.txt")
					}
					time.Sleep(after)
					p.renames(saver, "open/New folder", "open/Reports")
					time.Sleep(30 * time.Minute)
					p.d.Rest()
					if got := p.c.names(); !slices.Equal(got, want) {
						t.Errorf("the server has %q", got)
					}
					stops(t, p.d)
				})
			})
		}
	}
}

// TestABackupIsNotLeftOpen has a program make a backup of a file and save the next version while nothing can go out. What is in the backup
// comes from the server, and waits here. Nobody has it open, and neither has the drive: there can be thousands of them before the first goes.
func TestABackupIsNotLeftOpen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const at = "open/Plan.txt"
		p := play(t, t.TempDir())
		f, text := p.opens(1, at)
		f.Done()
		p.c.with(func() {
			p.c.fail = func(what, _ string) error {
				if what == "put" {
					return ErrOffline
				}
				return nil
			}
		})
		p.renames(1, at, at+".bak")
		p.writes(1, at, "the next plan")
		// The first try comes a few seconds later, and ends with the file closed.
		time.Sleep(quiet / 2)
		o := p.d.out.Load()
		o.mu.Lock()
		one := o.at(at + ".bak")
		o.mu.Unlock()
		if one == nil {
			t.Fatal("the backup does not wait here")
		}
		one.io.Lock()
		open, here := one.data != nil, one.id != ""
		one.io.Unlock()
		if open || !here {
			t.Errorf("the file with the backup is open: %v, and it is there: %v", open, here)
		}
		f, again := p.opens(2, at+".bak")
		f.Done()
		expect(t, "the backup", again, text)
		p.c.with(func() { p.c.fail = nil })
		time.Sleep(20 * time.Minute)
		if got := p.c.has(at + ".bak"); got != text {
			t.Errorf("the server has %q", got)
		}
		finish(t, p.d)
	})
}

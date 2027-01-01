package drive

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// TestTheOpenFolderIsCalledSomethingElse: somebody else gives a folder another name that a person has opened for changes, or one above it, and nobody
// works in it. The first look at the new name is enough to work there.
func TestTheOpenFolderIsCalledSomethingElse(t *testing.T) {
	for _, one := range []struct{ name, from, to, now string }{
		{"the folder", "plans/work", "plans/Work 2027", "plans/Work 2027"},
		{"the one above", "plans", "all plans", "all plans/work"},
		{"only in case", "plans/work", "plans/Work", "plans/Work"},
		{"the one above only in case", "plans", "Plans", "Plans/work"},
	} {
		for _, down := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, down %v", one.name, down), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					c, s, dir := aLibrary(), &settings{open: []string{"plans/work"}}, t.TempDir()
					d := s.opens(t, c, dir)
					defer func() { finish(t, d) }()
					time.Sleep(time.Minute)
					for _, p := range []string{"", "plans", "plans/work"} {
						d.names(t, p)
					}
					if down {
						stops(t, d)
					}
					c.carry(one.from, one.to)
					time.Sleep(time.Hour)
					if down {
						d = s.opens(t, c, dir)
					}
					for _, p := range []string{"", parent(one.now)} {
						_, _ = d.List(By(t.Context(), 9), p)
						time.Sleep(time.Minute)
						_, _ = d.List(By(t.Context(), 9), p)
					}
					if !d.May(one.now + "/x") {
						t.Fatalf("nothing can be saved in %s, only in %s", one.now, s.are())
					}
					if err := errors.Join(saves(t, d, one.now+"/New.txt", "new", 0, 8), saves(t, d, one.now+"/Notes.txt", "two", 1, 8), d.Remove(By(t.Context(), 8), one.now+"/may/Plan of May.docx", nil)); err != nil {
						t.Error(err)
					}
					time.Sleep(10 * time.Minute)
					want := map[string]string{one.now + "/New.txt": "new", one.now + "/Notes.txt": "two"}
					if all := c.texts(); len(all) != 2 || all[one.now+"/New.txt"] != "new" || all[one.now+"/Notes.txt"] != "two" {
						t.Errorf("the server has %q, want %q", all, want)
					}
					if s.asked != 1 {
						t.Errorf("it was opened %d times", s.asked)
					}
				})
			})
		}
	}
}

// TestTheOpenFolderIsElsewhere: other people may see what is in it now. A person has to say that things from here can go there.
func TestTheOpenFolderIsElsewhere(t *testing.T) {
	for _, one := range []struct {
		name  string
		moves func(c *cabinet)
	}{
		{"moved", func(c *cabinet) { c.carry("plans/work", "archive/work") }},
		{"moved with a new name", func(c *cabinet) { c.carry("plans/work", "archive/old") }},
		{"the one above moved", func(c *cabinet) { c.carry("plans", "archive/plans") }},
		{"up", func(c *cabinet) { c.carry("plans/work", "work") }},
		{"into another with the name of the one above", func(c *cabinet) {
			c.carry("plans", "old plans")
			c.with(func() { c.folders["plans"] = true })
			c.carry("old plans/work", "plans/works")
		}},
		{"deleted", func(c *cabinet) { c.discard("plans/work") }},
	} {
		t.Run(one.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, s := aLibrary(), &settings{open: []string{"plans/work"}}
				d := s.opens(t, c, t.TempDir())
				defer finish(t, d)
				for _, p := range []string{"", "plans", "archive"} {
					d.names(t, p)
				}
				time.Sleep(time.Minute)
				one.moves(c)
				before := c.wheres
				for range 120 {
					// Somebody looks at it for an hour.
					for _, p := range []string{"", "plans", "archive"} {
						_, _ = d.List(By(t.Context(), 9), p)
					}
					time.Sleep(30 * time.Second)
				}
				if s.asked > 0 {
					t.Errorf("open are %s", s.are())
				}
				if asked := c.wheres - before; asked == 0 || asked > 10 {
					t.Errorf("the server was asked %d times in an hour where it is", asked)
				}
			})
		})
	}
}

// TestWorkGoesOnUnderTheNewName: programs work in the folder at that moment. What they save is there, and nobody has to do anything for it.
func TestWorkGoesOnUnderTheNewName(t *testing.T) {
	const doc, txt = "plans/work/may/Plan of May.docx", "plans/work/Notes.txt"
	for _, one := range []struct{ name, from, to, now string }{
		{"the folder", "plans/work", "plans/Work 2027", "plans/Work 2027"},
		{"the one above", "plans", "all plans", "all plans/work"},
	} {
		for _, looks := range []bool{false, true} {
			for _, taken := range []bool{false, true} {
				for _, wait := range []time.Duration{0, 5 * time.Second, time.Hour} {
					t.Run(fmt.Sprintf("%s, looks %v, taken %v, %v", one.name, looks, taken, wait), func(t *testing.T) {
						synctest.Test(t, func(t *testing.T) {
							c, s := aLibrary(), &settings{open: []string{"plans/work"}}
							d := s.opens(t, c, t.TempDir())
							defer finish(t, d)
							for _, p := range []string{"", "plans", "plans/work", "plans/work/may"} {
								d.names(t, p)
							}
							time.Sleep(time.Minute)
							closes := opensInWord(t, d, doc, 7)
							readBy(t, d, txt, 8)
							time.Sleep(time.Minute)
							c.carry(one.from, one.to)
							if taken {
								c.with(func() { c.folders["plans"], c.folders["plans/work"] = true, true })
							}
							time.Sleep(wait)
							if looks {
								for _, p := range []string{"", "plans", "plans/work", "plans/work/may"} {
									_, _ = d.List(By(t.Context(), 9), p)
									time.Sleep(time.Second)
								}
							}
							for _, text := range []string{"two", "three"} {
								if err := errors.Join(savesInWord(t, d, doc, text, 7), saves(t, d, txt, text, 1, 8)); err != nil {
									t.Error(err)
								}
								time.Sleep(time.Minute)
							}
							if err := closes(); err != nil {
								t.Error(err)
							}
							time.Sleep(time.Hour)
							all := c.texts()
							if p := one.now + strings.TrimPrefix(doc, "plans/work"); len(all) != 2 || all[p] != "three" || all[one.now+"/Notes.txt"] != "three" || len(d.Changes()) > 0 {
								t.Errorf("the server has %q, these wait: %+v, and open are %s", all, d.Changes(), s.are())
							}
							s.mu.Lock()
							defer s.mu.Unlock()
							for _, n := range s.news {
								if n.Stuck || n.Closed || n.Gone || n.Kept != "" {
									t.Errorf("somebody hears of %+v", n)
								}
							}
							if len(s.news) != 1 {
								t.Errorf("there are %d notifications: %+v", len(s.news), s.news)
							}
						})
					})
				}
			}
		}
	}
}

// TestTheOpenFolderInCapitalLetters: SharePoint has the folder under both names, and only the new one is in a listing. What programs have in hand and what
// waits goes there, and somebody can save under either.
func TestTheOpenFolderInCapitalLetters(t *testing.T) {
	const doc = "plans/work/may/Plan of May.docx"
	for _, one := range []struct{ from, to, now string }{{"plans/work", "plans/Work", "plans/Work"}, {"plans", "Plans", "Plans/work"}} {
		for _, down := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, down %v", one.now, down), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					c, s, dir := &caseless{cabinet: aLibrary()}, &settings{open: []string{"plans/work"}, disk: t.TempDir()}, t.TempDir()
					d := s.opens(t, c, dir)
					defer func() { finish(t, d) }()
					for _, p := range []string{"", "plans", "plans/work", "plans/work/may"} {
						d.names(t, p)
					}
					time.Sleep(time.Minute)
					readBy(t, d, "plans/work/Notes.txt", 8)
					closes := func() error { return nil }
					if !down {
						closes = opensInWord(t, d, doc, 7)
					}
					c.with(func() { c.fail = func(string, string) error { return ErrOffline } })
					if err := saves(t, d, "plans/work/New.txt", "new", 0, 9); err != nil {
						t.Fatal(err)
					}
					time.Sleep(time.Minute)
					if down {
						d.Keep()
						stops(t, d)
						d.Close()
					}
					c.carry(one.from, one.to)
					c.with(func() { c.fail = nil })
					if down {
						d = s.opens(t, c, dir)
					}
					for range 2 {
						for _, p := range []string{"", parent(one.now), one.now} {
							_, _ = d.List(By(t.Context(), 9), p)
						}
						time.Sleep(time.Minute)
					}
					if !down {
						if err := errors.Join(savesInWord(t, d, doc, "two", 7), closes()); err != nil {
							t.Error(err)
						}
					}
					// The program that has read it still knows it by the old name.
					if err := saves(t, d, "plans/work/Notes.txt", "two", 1, 8); err != nil {
						t.Error(err)
					}
					time.Sleep(10 * time.Minute)
					if err := saves(t, d, one.now+"/Notes.txt", "three", 1, 8); err != nil {
						t.Error(err)
					}
					time.Sleep(time.Hour)
					want := map[string]string{one.now + "/Notes.txt": "three", one.now + "/New.txt": "new", one.now + "/may/Plan of May.docx": "two"}
					if down {
						want[one.now+"/may/Plan of May.docx"] = "one"
					}
					if all := c.texts(); !maps.Equal(all, want) || len(d.Changes()) > 0 {
						t.Errorf("the server has %q, want %q, these wait: %+v, and open are %s", all, want, d.Changes(), s.are())
					}
				})
			})
		}
	}
}

// TestSeveralNamesOneAfterTheOther: what nobody has named does not stay open once nothing from here belongs there any more. What a person has named
// does, also for a folder that somebody makes with that name.
func TestSeveralNamesOneAfterTheOther(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, s, dir := aLibrary(), &settings{open: []string{"plans/work"}}, t.TempDir()
		d := s.opens(t, c, dir)
		defer func() { finish(t, d) }()
		// Nobody can follow a folder whose number was never known.
		synctest.Wait()
		now := "plans/work"
		for i, next := range []string{"plans/2027", "plans/2028", "plans/2029", "plans/work", "plans/2030"} {
			d.names(t, "plans")
			closes := opensInWord(t, d, now+"/may/Plan of May.docx", 7+i)
			c.carry(now, next)
			text := path.Base(next)
			if err := errors.Join(savesInWord(t, d, now+"/may/Plan of May.docx", text, 7+i), closes()); err != nil {
				t.Error(err)
			}
			for minute := range 60 {
				if minute == 30 {
					// Until then it could save under the name that it knows.
					if !strings.Contains(s.are(), now) {
						t.Errorf("open are %s, and Word still knows it as %s", s.are(), now)
					}
					runsHere(d, func(int) bool { return false })
				}
				time.Sleep(time.Minute)
				_, _ = d.List(By(t.Context(), 9), "plans")
				d.Rest()
			}
			runsHere(d, func(int) bool { return true })
			now = next
			if all := c.texts(); all[now+"/may/Plan of May.docx"] != text || len(all) != 2 {
				t.Errorf("the server has %q", all)
			}
			want := "plans/work"
			if now != want {
				want = now + ", " + want
			}
			if got := s.are(); got != want {
				t.Errorf("as %s, open are %s, want %s", now, got, want)
			}
			if i == 1 {
				stops(t, d)
				d = s.opens(t, c, dir)
			}
		}
		// Next year's has the name that a person has given.
		c.with(func() { c.folders["plans/work"] = true })
		_, _ = d.List(By(t.Context(), 9), "plans")
		time.Sleep(time.Minute)
		if err := saves(t, d, "plans/work/New.txt", "new", 0, 8); err != nil {
			t.Error(err)
		}
		time.Sleep(time.Minute)
		// And that one gets another name too.
		c.carry("plans/work", "plans/2031")
		for range 3 {
			time.Sleep(10 * time.Minute)
			_, _ = d.List(By(t.Context(), 9), "plans")
			d.Rest()
		}
		time.Sleep(time.Minute)
		if got, want := s.are(), "plans/2030, plans/2031, plans/work"; got != want {
			t.Errorf("open are %s, want %s", got, want)
		}
	})
}

// TestNothingIsLeftOfAClosedFolder: once the folder is closed, there is nothing in the folder of the outbox, whether the drive is up or not.
func TestNothingIsLeftOfAClosedFolder(t *testing.T) {
	for _, up := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			c, s, dir := aLibrary(), &settings{open: []string{"plans/work"}}, t.TempDir()
			left := func() (names []string) {
				all, err := os.ReadDir(dir)
				if err != nil {
					t.Fatal(err)
				}
				for _, e := range all {
					names = append(names, e.Name())
				}
				return names
			}
			d := s.opens(t, c, dir)
			time.Sleep(time.Minute)
			if got := left(); !slices.Equal(got, []string{grounds}) {
				t.Errorf("while it is open there is %q", got)
			}
			if up {
				if err := d.Allow(nil, dir, t.Logf); err != nil {
					t.Error(err)
				}
				if saved, err := d.Rescue(t.TempDir()); len(saved) > 0 || err != nil {
					t.Errorf("%q %v", saved, err)
				}
			}
			finish(t, d)
			if !up {
				if saved, err := Rescue(dir, nil, t.TempDir()); len(saved) > 0 || err != nil {
					t.Errorf("%q %v", saved, err)
				}
			}
			if got := left(); len(got) > 0 {
				t.Errorf("up %v: there is still %q", up, got)
			}
		})
	}
}

// TestNobodyAnswersAtThatMoment: the server cannot be asked where the folder is when the name changes. It is found out later.
func TestNobodyAnswersAtThatMoment(t *testing.T) {
	for _, what := range []string{"where", "facts"} {
		for _, down := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, down %v", what, down), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					c, s, dir := aLibrary(), &settings{open: []string{"plans/work"}}, t.TempDir()
					d := s.opens(t, c, dir)
					defer func() { finish(t, d) }()
					time.Sleep(time.Minute)
					d.names(t, "plans")
					if down {
						stops(t, d)
					}
					c.carry("plans/work", "plans/new")
					c.with(func() {
						c.fail = func(is, _ string) error {
							if is == what {
								return ErrOffline
							}
							return nil
						}
					})
					if down {
						d = s.opens(t, c, dir)
					}
					for range 5 {
						time.Sleep(time.Minute)
						_, _ = d.List(By(t.Context(), 9), "plans")
					}
					if s.asked > 0 {
						t.Errorf("open are %s", s.are())
					}
					c.with(func() { c.fail = nil })
					for range 20 {
						time.Sleep(time.Minute)
						_, _ = d.List(By(t.Context(), 9), "plans")
					}
					if !d.May("plans/new/x") {
						t.Errorf("open are %s", s.are())
					}
				})
			})
		}
	}
}

// TestAtEachRequestTheFolderIsRenamed: somebody gives the folder another name, or the one above, right when a request of the drive arrives at the
// server, once for each request that a program's saving leads to. One version of it is there after that, the last one.
func TestAtEachRequestTheFolderIsRenamed(t *testing.T) {
	for _, one := range []struct{ from, to, now string }{{"plans/work", "plans/new", "plans/new"}, {"plans", "all", "all/work"}} {
		for how := range ways {
			t.Run(fmt.Sprintf("%s, %d", one.from, how), func(t *testing.T) {
				t.Parallel()
				for at, more := 1, true; more; at++ {
					synctest.Test(t, func(t *testing.T) {
						c, s := aLibrary(), &settings{open: []string{"plans/work"}}
						d := s.opens(t, c, t.TempDir())
						defer finish(t, d)
						for _, p := range []string{"", "plans", "plans/work"} {
							d.names(t, p)
						}
						readBy(t, d, "plans/work/Notes.txt", 8)
						time.Sleep(time.Minute)
						n, moved := 0, false
						c.with(func() {
							c.fail = func(string, string) error {
								if n++; n == at {
									moved = true
									c.relabel(one.from, one.to)
								}
								return nil
							}
						})
						if err := saves(t, d, "plans/work/Notes.txt", "two", how, 8); err != nil {
							t.Errorf("at request %d: %v", at, err)
						}
						time.Sleep(time.Minute)
						if err := saves(t, d, "plans/work/Notes.txt", "three", how, 8); err != nil {
							t.Errorf("after request %d: %v", at, err)
						}
						time.Sleep(time.Hour)
						now := "plans/work"
						if c.with(func() { more = moved }); more {
							now = one.now
						}
						if all := c.texts(); all[now+"/Notes.txt"] != "three" || len(all) != 2 || len(d.Changes()) > 0 {
							t.Errorf("at request %d: the server has %q, and these wait: %+v", at, all, d.Changes())
						}
					})
				}
			})
		}
	}
}

// TestAnotherFolderGetsTheName: somebody makes a folder with a name that the open one had. If nobody here has given that name, it is not open.
func TestAnotherFolderGetsTheName(t *testing.T) {
	for _, one := range []struct {
		name, to, are string
	}{
		{"it is renamed once more", "plans/2027", "plans/2027, plans/work"},
		{"it has its first name again", "plans/work", "plans/work"},
		// What was open under the name in between is not open for that reason alone.
		{"it is in another folder", "archive/work", "plans/work"},
	} {
		for _, holds := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, holds %v", one.name, holds), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					c, s := aLibrary(), &settings{open: []string{"plans/work"}}
					d := s.opens(t, c, t.TempDir())
					defer finish(t, d)
					looks := func() {
						for _, p := range []string{"", "plans", "archive"} {
							_, _ = d.List(By(t.Context(), 9), p)
						}
						time.Sleep(time.Minute)
					}
					looks()
					d.names(t, "plans/work")
					c.carry("plans/work", "plans/2026")
					looks()
					if got := s.are(); got != "plans/2026, plans/work" {
						t.Fatalf("open are %s", got)
					}
					if holds {
						f, err := d.Open(By(t.Context(), 7), "plans/2026/Notes.txt")
						if err != nil {
							t.Fatal(err)
						}
						defer f.Done()
					}
					c.carry("plans/2026", one.to)
					c.with(func() { c.folders["plans/2026"] = true })
					c.save("plans/2026/Theirs.txt", "theirs")
					for range 30 {
						looks()
					}
					if got := s.are(); got != one.are {
						t.Errorf("open are %s, want %s", got, one.are)
					}
					if err := d.Remove(By(t.Context(), 8), "plans/2026/Theirs.txt", nil); err == nil {
						t.Error("it was deleted in a folder that nobody has opened")
					}
				})
			})
		}
	}
}

// TestWhatWaitsGoesWithItsFolder: something is saved without a network or before the drive is down. When the server is there again, the folder has
// another name, and another one has the old one.
func TestWhatWaitsGoesWithItsFolder(t *testing.T) {
	for _, down := range []bool{false, true} {
		for _, same := range []bool{false, true} {
			for _, looks := range []bool{false, true} {
				t.Run(fmt.Sprintf("down %v, the same names %v, looks %v", down, same, looks), func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						c, s, dir := aLibrary(), &settings{open: []string{"plans/work"}}, t.TempDir()
						d := s.opens(t, c, dir)
						defer func() { finish(t, d) }()
						for _, p := range []string{"", "plans", "plans/work"} {
							d.names(t, p)
						}
						time.Sleep(time.Minute)
						c.with(func() { c.fail = func(string, string) error { return ErrOffline } })
						if err := errors.Join(saves(t, d, "plans/work/New.txt", "mine", 0, 7), saves(t, d, "plans/work/Notes.txt", "mine", 1, 7)); err != nil {
							t.Fatal(err)
						}
						time.Sleep(time.Hour)
						if down {
							stops(t, d)
						}
						c.carry("plans/work", "plans/2026")
						c.with(func() { c.folders["plans/work"] = true })
						if same {
							c.save("plans/work/New.txt", "theirs")
							c.save("plans/work/Notes.txt", "theirs")
						}
						c.with(func() { c.fail = nil })
						if down {
							d = s.opens(t, c, dir)
						} else {
							d.Retry()
						}
						if looks {
							_, _ = d.List(By(t.Context(), 9), "plans/work")
						}
						time.Sleep(30 * time.Minute)
						want := map[string]string{"plans/2026/New.txt": "mine", "plans/2026/Notes.txt": "mine", "plans/2026/may/Plan of May.docx": "one"}
						if same {
							want["plans/work/New.txt"], want["plans/work/Notes.txt"] = "theirs", "theirs"
						}
						if all := c.texts(); !maps.Equal(all, want) {
							t.Errorf("the server has %q, want %q", all, want)
						}
					})
				})
			}
		}
	}
}

// TestTwoOpenFoldersAndTheirNames: both are open, and one gets the name of the other.
func TestTwoOpenFoldersAndTheirNames(t *testing.T) {
	for _, one := range []struct {
		name   string
		moves  [][2]string
		are    string
		traded int
	}{
		{"they trade names", [][2]string{{"plans/work", "plans/x"}, {"plans/other", "plans/work"}, {"plans/x", "plans/other"}}, "plans/other, plans/work", 1},
		{"one after the other", [][2]string{{"plans/other", "plans/2026"}, {"plans/work", "plans/other"}}, "plans/2026, plans/other, plans/work", 0},
		{"the other way round", [][2]string{{"plans/work", "plans/2026"}, {"plans/other", "plans/work"}}, "plans/2026, plans/other, plans/work", 0},
		{"three in a ring", [][2]string{{"plans/work", "plans/x"}, {"plans/other", "plans/work"}, {"plans/third", "plans/other"}, {"plans/x", "plans/third"}},
			"plans/other, plans/third, plans/work", 2},
		{"four in a ring", [][2]string{{"plans/work", "plans/x"}, {"plans/other", "plans/work"}, {"plans/third", "plans/other"}, {"plans/fourth", "plans/third"},
			{"plans/x", "plans/fourth"}}, "plans/fourth, plans/other, plans/third, plans/work", 3},
	} {
		t.Run(one.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, s := aLibrary(), &settings{open: []string{"plans/work", "plans/other"}}
				for f, name := range map[string]string{"plans/third": "three in a ring", "plans/fourth": "four in a ring"} {
					if name == one.name || one.name == "four in a ring" {
						c.with(func() { c.folders[f] = true })
						s.open = append(s.open, f)
					}
				}
				c.with(func() { c.folders["plans/other"] = true })
				c.save("plans/other/Other.txt", "other")
				d := s.opens(t, c, t.TempDir())
				defer finish(t, d)
				for _, p := range []string{"", "plans"} {
					d.names(t, p)
				}
				time.Sleep(time.Minute)
				number := func(f string) (id string) {
					c.with(func() { id = c.number(f) })
					return id
				}
				for _, m := range one.moves {
					c.carry(m[0], m[1])
				}
				for range 30 {
					_, _ = d.List(By(t.Context(), 9), "plans")
					time.Sleep(time.Minute)
				}
				if got := s.are(); got != one.are || s.traded != one.traded {
					t.Errorf("open are %s, traded %d times, want %s, %d times", got, s.traded, one.are, one.traded)
				}
				// It knows which folder has which name.
				o := d.out.Load()
				o.mu.Lock()
				known := map[string]string{}
				for f, g := range o.grounds {
					if g.now == f {
						known[f] = g.number()
					}
				}
				o.mu.Unlock()
				for f, id := range known {
					if id != number(f) {
						t.Errorf("it takes %s for %s, and that is %s", f, id, number(f))
					}
				}
				// Whoever saves in one of them now means the folder that has this name.
				for _, f := range strings.Split(one.are, ", ") {
					c.mu.Lock()
					there := c.folders[f]
					c.mu.Unlock()
					if !there {
						continue
					}
					if err := saves(t, d, f+"/New.txt", f, 0, 8); err != nil {
						t.Errorf("%s: %v", f, err)
					}
					time.Sleep(time.Minute)
					if all := c.texts(); all[f+"/New.txt"] != f {
						t.Errorf("%s: the server has %q", f, all)
					}
				}
			})
		})
	}
}

// TestAPartThatIsOpenForDeleting has its name changed, and that of the one above, which is open for saving only.
func TestAPartThatIsOpenForDeleting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, s := aLibrary(), &settings{open: []string{"plans"}, deletes: []string{"plans/work"}}
		c.save("plans/Keep.txt", "keep")
		d := s.opens(t, c, t.TempDir())
		defer finish(t, d)
		for _, p := range []string{"", "plans", "plans/work"} {
			d.names(t, p)
		}
		time.Sleep(time.Minute)
		at := "plans/work"
		for _, m := range [][3]string{{"plans/work", "plans/2026", "plans/2026"}, {"plans", "all plans", "all plans/2026"}} {
			c.carry(m[0], m[1])
			for _, p := range []string{"", parent(m[2])} {
				_, _ = d.List(By(t.Context(), 9), p)
				time.Sleep(time.Minute)
			}
			at = m[2]
			name := at + "/Notes.txt"
			if at != "plans/2026" {
				name = at + "/may/Plan of May.docx"
			}
			if err := d.Remove(By(t.Context(), 8), name, nil); err != nil {
				t.Errorf("%s: %v", name, err)
			}
			if err := d.Remove(By(t.Context(), 8), path.Join(parent(at), "Keep.txt"), nil); err == nil {
				t.Errorf("something was deleted in %s", parent(at))
			}
		}
		time.Sleep(time.Minute)
		d.Rest()
		time.Sleep(time.Minute)
		s.mu.Lock()
		defer s.mu.Unlock()
		if got := strings.Join(slices.Sorted(slices.Values(s.deletes)), ", "); got != "all plans/2026, plans/work" {
			t.Errorf("open for deleting are %s", got)
		}
	})
}

// TestSavedTwiceUnderTheOldName: a program saves a file twice by the old name of its folder, and another folder has that name. A new program that
// opens the path means the file that is there.
func TestSavedTwiceUnderTheOldName(t *testing.T) {
	const p = "plans/work/b.txt"
	for first := range ways {
		for second := range ways {
			for _, pause := range []time.Duration{time.Second, 40 * time.Second, 10 * time.Minute} {
				t.Run(fmt.Sprintf("%d %d %v", first, second, pause), func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						c, s := newCabinet(), &settings{open: []string{"plans/work"}}
						for _, f := range []string{"plans", "plans/work", "archive", "archive/work"} {
							c.folders[f] = true
						}
						c.save(p, "theirs in work")
						c.save("archive/work/b.txt", "theirs in the other one")
						d := s.opens(t, c, t.TempDir())
						defer finish(t, d)
						// It writes down the number of the folder first.
						time.Sleep(time.Second)
						looks := func() {
							for _, f := range []string{"", "plans", "plans/work", "plans/x", "archive"} {
								_, _ = d.List(By(t.Context(), 9), f)
							}
						}
						looks()
						if _, err := readsAs(t, d, p, 11); err != nil {
							t.Fatal(err)
						}
						looks()
						c.carry("plans/work", "plans/x")
						c.carry("archive/work", "plans/work")
						_ = saves(t, d, p, "mine one", first, 11)
						time.Sleep(pause)
						_ = saves(t, d, p, "mine two", second, 11)
						time.Sleep(time.Minute)
						looks()
						time.Sleep(time.Minute)
						if text, err := readsAs(t, d, p, 12); err != nil || text != c.has(p) {
							t.Errorf("a new program reads %q %v, and the server has %q", text, err, c.has(p))
						}
						one, _ := d.Lookup(By(t.Context(), 12), p)
						other, err := d.Lookup(By(t.Context(), 12), "plans/x/b.txt")
						if err == nil && d.Number(p, one) == d.Number("plans/x/b.txt", other) {
							t.Error("two files have the same number")
						}
					})
				})
			}
		}
	}
}

// TestTheSettingsChangeMeanwhile applies the settings once more in the moment between finding the new name of a folder and opening it there, while somebody
// else has made one with the old name. The service does that at each start, and when a person opens something else. That closes nothing, and what was saved
// in the first folder does not go to the other one.
func TestTheSettingsChangeMeanwhile(t *testing.T) {
	for _, start := range []bool{true, false} {
		for what, change := range map[string]func(*testing.T, *Drive, string){
			"the same": func(_ *testing.T, d *Drive, _ string) { d.AllowDeleting([]string{"plans/work"}) },
			"one more": func(t *testing.T, d *Drive, dir string) {
				open := []string{"archive", "plans/work"}
				if err := d.Allow(open, dir, t.Logf); err != nil {
					t.Error(err)
				}
				d.AllowDeleting(open)
			},
		} {
			t.Run(fmt.Sprintf("%s, start %v", what, start), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					c, s, dir := aLibrary(), &settings{open: []string{"plans/work"}}, t.TempDir()
					c.with(func() { c.folders["archive"] = true })
					d := s.opens(t, c, dir)
					defer func() { finish(t, d) }()
					time.Sleep(time.Minute)
					for _, p := range []string{"", "plans", "plans/work"} {
						_, _ = d.List(By(t.Context(), 9), p)
					}
					c.with(func() { c.fail = func(string, string) error { return ErrOffline } })
					if err := saves(t, d, "plans/work/New.txt", "mine", 0, 8); err != nil {
						t.Error(err)
					}
					time.Sleep(time.Minute)
					if start {
						stops(t, d)
					}
					c.carry("plans/work", "plans/2026")
					c.with(func() { c.folders["plans/work"] = true })
					found := 0
					s.finds = func(d *Drive) {
						found++
						change(t, d, dir)
						// What waits has its chance to go out. Somebody waits for a lock here, and so no time passes.
						for n := 0; n < 20000 && c.texts()["plans/work/New.txt"] == ""; n++ {
							runtime.Gosched()
						}
					}
					c.with(func() { c.fail = nil })
					if start {
						d = s.opens(t, c, dir)
					} else {
						d.Awake()
					}
					time.Sleep(time.Hour)
					if all := c.texts(); all["plans/2026/New.txt"] != "mine" || all["plans/work/New.txt"] != "" || found == 0 {
						t.Errorf("the server has %q, and the new name was found %d times", all, found)
					}
				})
			})
		}
	}
}

// TestAStrangerGetsTheName: files wait while the folder in which somebody saved them is moved or renamed, and another folder gets its name. They do not go into
// that one, whatever happens to the drive meanwhile. A new file meets nothing in there that would say so.
func TestAStrangerGetsTheName(t *testing.T) {
	for _, to := range []string{"plans/2026", "archive/work"} {
		for _, back := range []string{"after a start", "awake", "nobody says so", "a start without an answer for 10 minutes"} {
			for _, same := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s, %s, the same names %v", to, back, same), func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						c, s, dir := aLibrary(), &settings{open: []string{"plans/work"}}, t.TempDir()
						d := s.opens(t, c, dir)
						defer func() { finish(t, d) }()
						time.Sleep(time.Minute)
						for _, p := range []string{"", "plans", "plans/work", "archive"} {
							_, _ = d.List(By(t.Context(), 9), p)
						}
						readBy(t, d, "plans/work/Notes.txt", 8)
						// Long after somebody has looked where the folder is, the network goes.
						time.Sleep(10 * time.Minute)
						c.with(func() { c.fail = func(string, string) error { return ErrOffline } })
						for _, name := range []string{"New.txt", "Notes.txt"} {
							if err := saves(t, d, "plans/work/"+name, "mine", 0, 8); err != nil {
								t.Error(err)
							}
						}
						time.Sleep(time.Minute)
						starts := strings.Contains(back, "start")
						if starts {
							stops(t, d)
						}
						c.with(func() { c.folders["archive"] = true })
						c.carry("plans/work", to)
						c.with(func() { c.folders["plans/work"] = true })
						if same {
							c.save("plans/work/Notes.txt", "theirs")
							c.save("plans/work/New.txt", "theirs")
						}
						time.Sleep(5 * time.Minute)
						if back == "a start without an answer for 10 minutes" {
							d = s.opens(t, c, dir)
							starts = false
							time.Sleep(10 * time.Minute)
						}
						c.with(func() { c.fail = nil })
						if starts {
							d = s.opens(t, c, dir)
						} else if back == "awake" {
							d.Awake()
						}
						time.Sleep(time.Hour)
						all := c.texts()
						for p, text := range all {
							if text == "mine" && !below(to, p) {
								t.Errorf("%s has what was saved in the other one", p)
							}
						}
						for _, name := range []string{"/New.txt", "/Notes.txt"} {
							switch at := to + name; {
							case to == "plans/2026" && all[at] != "mine":
								t.Errorf("%s has %q", at, all[at])
							case to != "plans/2026" && !slices.ContainsFunc(d.Changes(), func(w Change) bool { return w.Path == "plans/work"+name }):
								t.Errorf("%s does not wait: %+v", name, d.Changes())
							}
						}
						if to == "plans/2026" {
							return
						}
						// A person hears where it is, and opens that place.
						if got := d.MovedAway()["plans/work"]; got != to || len(d.Looking()) > 0 {
							t.Errorf("it is said to be at %q, and somebody is looking for %q", got, d.Looking())
						}
						s.mu.Lock()
						s.given, s.open = nil, append(s.open, to)
						open := slices.Clone(s.open)
						s.mu.Unlock()
						if err := d.Allow(open, dir, t.Logf); err != nil {
							t.Fatal(err)
						}
						d.AllowDeleting(open)
						for range 30 {
							d.Rest()
							time.Sleep(2 * time.Second)
						}
						if all := c.texts(); all[to+"/New.txt"] != "mine" || all[to+"/Notes.txt"] != "mine" || len(d.Changes()) > 0 {
							t.Errorf("after that the server has %q, and these wait: %+v", all, d.Changes())
						}
						if got := d.MovedAway(); len(got) > 0 {
							t.Errorf("it is still said to be elsewhere: %q", got)
						}
						s.mu.Lock()
						defer s.mu.Unlock()
						if !slices.Contains(s.given, "plans/work") {
							t.Error("nobody hears that another folder has the old name")
						}
					})
				})
			}
		}
	}
}

// TestSomethingWaitsInTheNewPlace has somebody move one open folder away and give its name to another one, while a file waits in each. The first can only
// go once a person has opened the new place, and the list says so of the other one too. After that both go.
func TestSomethingWaitsInTheNewPlace(t *testing.T) {
	for _, in := range []string{"", "/may"} {
		t.Run("in"+in, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, s, dir := aLibrary(), &settings{open: []string{"plans/work", "plans/other"}}, t.TempDir()
				c.with(func() { c.folders["plans/other"], c.folders["plans/other"+in] = true, true })
				d := s.opens(t, c, dir)
				defer func() { finish(t, d) }()
				looks := func() {
					for _, p := range []string{"", "plans", "archive", "plans/work", "plans/other", "plans/work/may", "plans/other/may"} {
						_, _ = d.List(By(t.Context(), 9), p)
					}
				}
				looks()
				time.Sleep(time.Minute)
				c.with(func() {
					c.fail = func(what, _ string) error {
						if what == "put" || what == "folder" {
							return ErrFull
						}
						return nil
					}
				})
				for _, of := range []string{"work", "other"} {
					if err := saves(t, d, "plans/"+of+in+"/New.txt", "of "+of, 0, 8); err != nil {
						t.Fatal(err)
					}
				}
				time.Sleep(time.Minute)
				c.carry("plans/other", "archive/x")
				c.carry("plans/work", "plans/other")
				c.with(func() { c.fail = nil })
				// Somebody asks for all of it to go out, and has an answer before long.
				looks()
				time.Sleep(fresh)
				looks()
				ctx, stop := context.WithTimeout(t.Context(), time.Hour)
				began := time.Now()
				if left := d.Settle(ctx); left != 2 || time.Since(began) > 20*time.Second {
					t.Errorf("after %v %d are left", time.Since(began), left)
				}
				stop()
				want := map[string]string{
					"plans/work" + in + "/New.txt":  "the folder is plans/other" + in + " now, and what waits there has to go first",
					"plans/other" + in + "/New.txt": "the folder is archive/x" + in + " now, and saving is not on there",
				}
				for _, w := range d.Changes() {
					if want[w.Path] != w.Why {
						t.Errorf("%s waits: %q", w.Path, w.Why)
					}
					delete(want, w.Path)
				}
				if len(want) > 0 {
					t.Errorf("%q waits no more", want)
				}
				s.open = append(s.open, "archive/x")
				if err := d.Allow(s.open, dir, t.Logf); err != nil {
					t.Fatal(err)
				}
				// Now both can go, and the second one does as soon as the first one has.
				ctx, stop = context.WithTimeout(t.Context(), time.Hour)
				began = time.Now()
				if left := d.Settle(ctx); left != 0 || time.Since(began) > time.Minute {
					t.Errorf("after %v %d are left", time.Since(began), left)
				}
				stop()
				all := c.texts()
				if all["archive/x"+in+"/New.txt"] != "of other" || all["plans/other"+in+"/New.txt"] != "of work" || len(d.Changes()) > 0 {
					t.Errorf("the server has %q, and %v waits", all, d.Changes())
				}
			})
		})
	}
}

// TestANewFileAndAStranger: nothing tells the drive that another folder has got the name of the open one, and the network is there all the time. A new file
// or folder does not go into that one, whether the server has refused it before or not.
func TestANewFileAndAStranger(t *testing.T) {
	for _, refused := range []bool{false, true} {
		for _, what := range []string{"a file", "a folder", "a file in a folder"} {
			t.Run(fmt.Sprintf("%s, refused before %v", what, refused), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					c, s := aLibrary(), &settings{open: []string{"plans/work"}}
					d := s.opens(t, c, t.TempDir())
					defer func() { finish(t, d) }()
					time.Sleep(time.Minute)
					for _, p := range []string{"", "plans", "plans/work", "plans/work/may", "archive"} {
						_, _ = d.List(By(t.Context(), 9), p)
					}
					c.with(func() {
						c.folders["archive"] = true
						if refused {
							c.fail = func(what, _ string) error {
								if what == "put" || what == "folder" {
									return ErrFull
								}
								return nil
							}
						}
					})
					moves := func() {
						c.carry("plans/work", "archive/work")
						c.with(func() { c.folders["plans/work"] = true })
					}
					if !refused {
						// The listing that the program goes by is not older than it can be, and the numbers are.
						time.Sleep(10 * time.Minute)
						_, _ = d.List(By(t.Context(), 9), "plans/work")
						_, _ = d.List(By(t.Context(), 9), "plans/work/may")
						moves()
					}
					at := "plans/work/New.txt"
					switch what {
					case "a file in a folder":
						// The other one has no folder with that name.
						at = "plans/work/may/New.txt"
					case "a folder":
						at = "plans/work/New/In it.txt"
						if _, err := d.Mkdir(By(t.Context(), 8), "plans/work/New"); err != nil {
							t.Fatal(err)
						}
					}
					if err := saves(t, d, at, "mine", 0, 8); err != nil {
						t.Fatal(err)
					}
					if refused {
						// It is tried again a few seconds after that, because a person says so.
						time.Sleep(30 * time.Second)
						moves()
						c.with(func() { c.fail = nil })
						time.Sleep(3 * time.Second)
						ctx, stop := context.WithTimeout(t.Context(), time.Minute)
						d.Settle(ctx)
						stop()
					}
					time.Sleep(time.Hour)
					for p := range c.texts() {
						if below("plans/work", p) {
							t.Errorf("%s has what was saved in the other one", p)
						}
					}
					c.with(func() {
						if c.folders["plans/work/New"] || c.folders["plans/work/may"] {
							t.Error("the folder is in the other one")
						}
					})
					if len(d.Changes()) == 0 {
						t.Error("nothing waits")
					}
					// The place where the first one is gets it once it is open.
					s.mu.Lock()
					s.open = append(s.open, "archive/work")
					open := slices.Clone(s.open)
					s.mu.Unlock()
					if err := d.Allow(open, d.out.Load().dir, t.Logf); err != nil {
						t.Fatal(err)
					}
					d.AllowDeleting(open)
					time.Sleep(time.Hour)
					if all := c.texts(); all["archive/work"+at[len("plans/work"):]] != "mine" || len(d.Changes()) > 0 {
						t.Errorf("after that the server has %q, and these wait: %+v", all, d.Changes())
					}
				})
			})
		}
	}
}

// TestACopiedFolderAndAStranger has somebody copy a new folder with many files into the open one. While those go out, the open folder and another one trade
// their names, and that one has a folder with the same name as the new one. Only what was on its way at that moment can be in there.
func TestACopiedFolderAndAStranger(t *testing.T) {
	for _, at := range []string{"plans/work/2026", "plans/work/2026/may", "plans/work/may", "plans/work"} {
		for _, one := range []struct {
			after  time.Duration
			inView bool
		}{{5 * time.Second, false}, {20 * time.Second, true}, {40 * time.Second, false}, {70 * time.Second, true}} {
			t.Run(fmt.Sprintf("%s, after %v, in view %v", path.Base(at), one.after, one.inView), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					c, s := aLibrary(), &settings{open: []string{"plans/work"}}
					c.with(func() {
						for _, f := range []string{"", "/2026", "/2026/may", "/may"} {
							c.folders["plans/other"+f] = true
						}
					})
					d := s.opens(t, c, t.TempDir())
					defer func() { finish(t, d) }()
					for _, p := range []string{"", "plans", "plans/work", "plans/work/may"} {
						d.names(t, p)
					}
					time.Sleep(2 * time.Minute)
					c.with(func() { c.slow = 2 * time.Second })
					for f := range strings.SplitSeq("plans/work/2026 plans/work/2026/may", " ") {
						if below(f, at) {
							if _, err := d.Mkdir(By(t.Context(), 8), f); err != nil {
								t.Fatal(err)
							}
						}
					}
					const files = 200
					for n := range files {
						if err := saves(t, d, fmt.Sprintf("%s/New %d.txt", at, n), "mine", 0, 8); err != nil {
							t.Fatal(err)
						}
					}
					time.Sleep(one.after)
					c.carry("plans/work", "plans/x")
					c.carry("plans/other", "plans/work")
					c.carry("plans/x", "plans/other")
					for range 1200 {
						time.Sleep(3 * time.Second)
						if one.inView {
							// A window shows the copy all the time, and by now that is the folder of somebody else.
							_, _ = d.List(By(t.Context(), 9), at)
						}
					}
					ours, theirs := 0, 0
					for p, text := range c.texts() {
						switch {
						case text != "mine":
						case below("plans/other", p):
							ours++
						default:
							theirs++
						}
					}
					t.Logf("%d are in the folder of somebody else, and %d wait", theirs, len(d.Changes()))
					// Four go out at once, and each of them takes that long.
					if most := 4 * (int(inLine/c.slow) + 2); theirs > most || ours+theirs != files {
						t.Errorf("%d are where they belong, and %d in the folder of somebody else", ours, theirs)
					}
				})
			})
		}
	}
}

// TestTheReasonIsOver has a folder wait for what is in its new place, and then a colleague gives it its old name back. Nothing says any more that
// something has to go first: not for a file that is saved there later, and not for a new folder with that name.
func TestTheReasonIsOver(t *testing.T) {
	for _, soon := range []bool{true, false} {
		for _, then := range []string{"a file", "a folder"} {
			t.Run(fmt.Sprintf("%s, soon %v", then, soon), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					c, s := aLibrary(), &settings{open: []string{"plans"}, deletes: []string{"plans"}}
					c.with(func() { c.folders["plans/other"] = true })
					d := s.opens(t, c, t.TempDir())
					defer func() { finish(t, d) }()
					looks := func() {
						for _, p := range []string{"", "plans", "plans/work", "plans/other"} {
							_, _ = d.List(By(t.Context(), 9), p)
						}
						time.Sleep(fresh + time.Second)
						// What has failed waits for up to ten minutes, unless somebody asks for it.
						ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
						defer stop()
						d.Settle(ctx)
					}
					said := func() (all string) {
						for _, w := range d.Changes() {
							all += w.Path + ": " + w.Why + "\n"
						}
						return all
					}
					looks()
					file := map[string]string{"work": "One.txt", "other": "Two.txt"}
					c.with(func() {
						c.fail = func(what, _ string) error {
							if what == "put" || what == "folder" {
								return ErrFull
							}
							return nil
						}
					})
					for _, of := range []string{"work", "other"} {
						if err := saves(t, d, "plans/"+of+"/"+file[of], "of "+of, 0, 8); err != nil {
							t.Fatal(err)
						}
					}
					time.Sleep(time.Minute)
					c.discard("plans/other")
					c.carry("plans/work", "plans/other")
					c.with(func() {
						// This one waits until the end.
						c.fail = func(what, p string) error {
							if what == "put" && p == "plans/other/Two.txt" {
								return ErrName
							}
							return nil
						}
					})
					for range 10 {
						looks()
					}
					if !strings.Contains(said(), "plans/work/One.txt: the folder is plans/other now, and what waits there has to go first") {
						t.Errorf("before: %s", said())
					}
					c.carry("plans/other", "plans/work")
					for range 3 {
						looks()
					}
					if !soon {
						time.Sleep(5 * time.Hour)
					}
					if got := c.texts()["plans/work/One.txt"]; got != "of work" {
						t.Errorf("the server has %q, and %s", got, said())
					}
					c.with(func() { c.slow = 2 * time.Second })
					if then == "a file" {
						if err := saves(t, d, "plans/work/Later.txt", "later", 0, 8); err != nil {
							t.Fatal(err)
						}
					} else {
						c.carry("plans/work", "plans/y")
						// For a program that has never used the old name it leads nowhere after a while.
						for range 3 {
							d.names(t, "plans")
							time.Sleep(20 * time.Minute)
						}
						if _, err := d.Mkdir(By(t.Context(), 10), "plans/work"); err != nil {
							t.Fatal(err)
						}
					}
					for range 60 {
						time.Sleep(time.Second)
						if s := said(); strings.Contains(s, "has to go first") {
							t.Fatalf("it says: %s", s)
						}
					}
				})
			})
		}
	}
}

// TestNamesGoRoundWhileFilesWait has files wait in folders that get the names of each other. No place is free for what waits in another one, and still all of
// it goes to the folder in which it was saved. In each of them somebody has changed a file, and all of those have the same name.
func TestNamesGoRoundWhileFilesWait(t *testing.T) {
	for _, one := range []struct {
		name string
		open []string
		ring []string
	}{
		{"two", []string{"plans/a", "plans/b"}, []string{"plans/a", "plans/b"}},
		{"three", []string{"plans/a", "plans/b", "plans/c"}, []string{"plans/a", "plans/b", "plans/c"}},
		{"four", []string{"plans/a", "plans/b", "plans/c", "plans/d"}, []string{"plans/a", "plans/b", "plans/c", "plans/d"}},
		{"two in an open one", []string{"plans"}, []string{"plans/a", "plans/b"}},
		{"three in an open one", []string{"plans"}, []string{"plans/a", "plans/b", "plans/c"}},
	} {
		for _, back := range []string{"after a start", "awake", "nobody says so", "there is room again"} {
			for _, looks := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s, %s, somebody looks %v", one.name, back, looks), func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						c, s, dir := aLibrary(), &settings{open: one.open}, t.TempDir()
						for _, f := range one.ring {
							c.with(func() { c.folders[f], c.folders[f+"/in"] = true, true })
							c.save(f+"/Notes.txt", "old "+f)
							c.save(f+"/in/Deep.txt", "old "+f)
						}
						d := s.opens(t, c, dir)
						defer func() { finish(t, d) }()
						time.Sleep(time.Minute)
						for _, p := range []string{"", "plans"} {
							d.names(t, p)
						}
						for _, f := range one.ring {
							d.names(t, f)
							d.names(t, f+"/in")
							readBy(t, d, f+"/Notes.txt", 8)
							readBy(t, d, f+"/in/Deep.txt", 8)
						}
						why := error(ErrOffline)
						if back == "there is room again" {
							why = ErrFull
						}
						c.with(func() {
							c.fail = func(what, _ string) error {
								if why == ErrFull && what != "put" && what != "folder" {
									return nil
								}
								return why
							}
						})
						numbers := map[string]string{}
						for _, f := range one.ring {
							c.with(func() { numbers[f] = c.number(f) })
							for _, name := range []string{"/Notes.txt", "/New.txt", "/in/Deep.txt"} {
								if err := saves(t, d, f+name, "mine "+f, 0, 8); err != nil {
									t.Fatalf("%s: %v", f+name, err)
								}
							}
						}
						time.Sleep(5 * time.Minute)
						if back == "after a start" {
							stops(t, d)
						}
						// The last one gets the name of the first one, and each of the others that of the next.
						last := one.ring[len(one.ring)-1]
						c.carry(last, "plans/x")
						for i := len(one.ring) - 2; i >= 0; i-- {
							c.carry(one.ring[i], one.ring[i+1])
						}
						c.carry("plans/x", one.ring[0])
						asked := 0
						c.with(func() {
							c.fail = func(what, p string) error {
								if asked++; strings.Contains(p, "\x00") {
									t.Errorf("the server was asked for %q: %s", p, what)
								}
								return nil
							}
						})
						switch back {
						case "after a start":
							d = s.opens(t, c, dir)
						case "awake":
							d.Awake()
						}
						if looks {
							d.names(t, "plans")
						}
						time.Sleep(time.Minute)
						o := d.out.Load()
						o.mu.Lock()
						for p := range o.views {
							if strings.Contains(p, "\x00") {
								t.Errorf("somebody would still ask for %q", p)
							}
						}
						o.mu.Unlock()
						time.Sleep(time.Hour)
						at := map[string]string{}
						for _, f := range one.ring {
							for _, now := range one.ring {
								c.with(func() {
									if c.number(now) == numbers[f] {
										at[f] = now
									}
								})
							}
						}
						all := c.texts()
						for _, f := range one.ring {
							for _, name := range []string{"/Notes.txt", "/New.txt", "/in/Deep.txt"} {
								if got := all[at[f]+name]; got != "mine "+f {
									t.Errorf("%s is %s now, and has %q in %s", f, at[f], got, name)
								}
							}
						}
						if len(all) != 2+3*len(one.ring) {
							t.Errorf("the server has %q", all)
						}
						for _, w := range d.Changes() {
							t.Errorf("%s waits: %s", w.Path, w.Why)
						}
						if asked > 400 {
							t.Errorf("%d requests", asked)
						}
						for _, p := range append([]string{"", "plans"}, one.ring...) {
							time.Sleep(time.Minute)
							d.names(t, p)
						}
						// Whoever saves there now means the folder that has this name.
						for _, f := range one.ring {
							if err := saves(t, d, f+"/Later.txt", "later "+f, 0, 9); err != nil {
								t.Error(err)
							}
						}
						time.Sleep(10 * time.Minute)
						for _, f := range one.ring {
							if got := c.has(f + "/Later.txt"); got != "later "+f {
								t.Errorf("%s has %q", f, got)
							}
						}
					})
				})
			}
		}
	}
}

// TestAClosedFolderStaysClosed has a file wait for a folder that was moved. Another folder gets the name and then a third one, and is open under that. A person
// lets the file go and closes the other folder. That one stays closed, also as long as the name is open that it had for some time.
func TestAClosedFolderStaysClosed(t *testing.T) {
	for _, looked := range []bool{true, false} {
		for _, later := range []time.Duration{time.Minute, time.Hour} {
			t.Run(fmt.Sprintf("looked %v, closed %v later", looked, later), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					c, s, dir := aLibrary(), &settings{open: []string{"plans/work"}}, t.TempDir()
					c.with(func() { c.folders["plans/other"] = true })
					d := s.opens(t, c, dir)
					defer func() { finish(t, d) }()
					looks := func() {
						for _, p := range []string{"", "plans", "archive", "plans/work", "plans/y"} {
							_, _ = d.List(By(t.Context(), 9), p)
						}
						time.Sleep(time.Minute)
					}
					allow := func(open []string) {
						t.Helper()
						s.mu.Lock()
						s.open = open
						s.mu.Unlock()
						if err := d.Allow(open, dir, t.Logf); err != nil {
							t.Fatal(err)
						}
						d.AllowDeleting(open)
					}
					looks()
					c.with(func() {
						c.fail = func(what, _ string) error {
							if what == "put" {
								return ErrFull
							}
							return nil
						}
					})
					if err := saves(t, d, "plans/work/New.txt", "first", 0, 8); err != nil {
						t.Fatal(err)
					}
					time.Sleep(time.Minute)
					c.carry("plans/work", "archive/work")
					c.carry("plans/other", "plans/work")
					c.with(func() { c.fail = nil })
					time.Sleep(20 * time.Minute)
					if looked {
						looks()
					}
					c.carry("plans/work", "plans/y")
					looks()
					looks()
					if s.are() != "plans/work, plans/y" {
						t.Errorf("open are %s", s.are())
					}
					allow([]string{"plans/work", "plans/y", "archive/work"})
					time.Sleep(later)
					if got := c.texts()["archive/work/New.txt"]; got != "first" {
						t.Errorf("the server has %q, and these wait: %v", got, d.Changes())
					}
					allow([]string{"plans/work", "archive/work"})
					for range 24 {
						looks()
						time.Sleep(4 * time.Minute)
						if s.are() != "archive/work, plans/work" {
							t.Fatalf("open are %s", s.are())
						}
					}
					if err := saves(t, d, "plans/y/Mine.txt", "mine", 0, 10); err == nil {
						t.Error("something can be saved there")
					}
				})
			})
		}
	}
}

// TestTheFileStillGoes has a file wait in a folder that a colleague has given another name and then moved. Another folder gets that name, and nobody looks. Once
// the person lets the file go, it goes to where its folder is.
func TestTheFileStillGoes(t *testing.T) {
	for _, taker := range []string{"plans/other", "plans/theirs"} {
		for _, called := range []string{"plans/work", "plans/x"} {
			t.Run(fmt.Sprintf("%s, taken by %s", path.Base(called), path.Base(taker)), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					c, s := aLibrary(), &settings{open: []string{"plans/work", "plans/other"}}
					c.with(func() { c.folders["plans/other"], c.folders["plans/theirs"] = true, true })
					d := s.opens(t, c, t.TempDir())
					defer func() { finish(t, d) }()
					waits := func() {
						// As the service does it.
						for range 120 {
							time.Sleep(10 * time.Second)
							d.Rest()
						}
					}
					looks := func() {
						for range 3 {
							waits()
							for _, p := range []string{"", "plans", "archive", called} {
								_, _ = d.List(By(t.Context(), 9), p)
							}
						}
					}
					looks()
					if called != "plans/work" {
						c.carry("plans/work", called)
						looks()
					}
					c.with(func() {
						c.fail = func(what, _ string) error {
							if what == "put" {
								return ErrFull
							}
							return nil
						}
					})
					if err := saves(t, d, called+"/New.txt", "first", 0, 8); err != nil {
						t.Fatal(err)
					}
					time.Sleep(time.Minute)
					c.carry(called, "archive/work")
					looks()
					c.carry(taker, called)
					waits()
					s.mu.Lock()
					s.open = append(slices.Clone(s.open), "archive/work")
					open := s.open
					s.mu.Unlock()
					if err := d.Allow(open, t.TempDir(), t.Logf); err != nil {
						t.Fatal(err)
					}
					d.AllowDeleting(open)
					c.with(func() { c.fail = nil })
					looks()
					// Whatever is put aside because no folder is open for it is an error of those settings.
					if got := c.texts()["archive/work/New.txt"]; got != "first" {
						t.Errorf("the server has %q, and these wait: %v", got, d.Changes())
					}
				})
			})
		}
	}
}

// TestOneAsksForAll copies files into many folders that are there already, and the server needs a moment for each answer. Those that go out side by side
// ask once for each folder.
func TestOneAsksForAll(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const folders, files = 40, 5
		c, s := aLibrary(), &settings{open: []string{"plans/work"}}
		in := func(n int) string { return fmt.Sprintf("plans/work/part %d", n) }
		c.with(func() {
			for n := range folders {
				c.folders[in(n)] = true
			}
		})
		d := s.opens(t, slowFacts{c}, t.TempDir())
		defer func() { finish(t, d) }()
		for _, p := range []string{"", "plans", "plans/work"} {
			d.names(t, p)
		}
		time.Sleep(2 * time.Minute)
		asked := 0
		c.with(func() {
			c.slow = 200 * time.Millisecond
			c.fail = func(what, _ string) error {
				if what == "facts" {
					asked++
				}
				return nil
			}
		})
		for n := range folders {
			for i := range files {
				if err := saves(t, d, fmt.Sprintf("%s/New %d.txt", in(n), i), "mine", 0, 8); err != nil {
					t.Fatal(err)
				}
			}
		}
		time.Sleep(time.Hour)
		if n := len(d.Changes()); n > 0 {
			t.Errorf("%d wait", n)
		}
		c.with(func() {
			t.Logf("%d questions for %d files in %d folders", asked, folders*files, folders)
			if asked > 2*folders {
				t.Errorf("there were %d questions for %d folders", asked, folders)
			}
		})
	})
}

// slowFacts is a server that needs a moment to say what a folder is.
type slowFacts struct{ *cabinet }

func (c slowFacts) Facts(ctx context.Context, p string, folder bool) (Facts, error) {
	time.Sleep(400 * time.Millisecond)
	return c.cabinet.Facts(ctx, p, folder)
}

// TestAThirdOneInTheRing has two open folders trade their names while a file waits in each. Under one of the names a file waits for a third folder too, and all
// of them have the same name. None takes the place of another one, and each goes to its own folder in the end.
func TestAThirdOneInTheRing(t *testing.T) {
	for _, start := range []bool{false, true} {
		t.Run(fmt.Sprintf("start %v", start), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, s, dir := aLibrary(), &settings{open: []string{"plans/a", "plans/b"}}, t.TempDir()
				c.with(func() { c.folders["plans/a"], c.folders["plans/b"], c.folders["plans/c"] = true, true, true })
				d := s.opens(t, c, dir)
				defer func() { finish(t, d) }()
				looks := func() {
					for _, p := range []string{"", "plans", "archive", "plans/a", "plans/b"} {
						_, _ = d.List(By(t.Context(), 9), p)
					}
					time.Sleep(2 * time.Minute)
				}
				saved := func(p, text string) {
					if err := saves(t, d, p+"/Same.txt", text, 0, 8); err != nil {
						t.Fatalf("%s: %v", text, err)
					}
					time.Sleep(time.Minute)
				}
				looks()
				c.with(func() {
					c.fail = func(what, _ string) error {
						if what == "put" || what == "folder" {
							return ErrFull
						}
						return nil
					}
				})
				saved("plans/a", "of the third")
				saved("plans/b", "of the second")
				// The third one goes to where nothing can be saved, and the first one gets its name.
				c.carry("plans/a", "archive/third")
				looks()
				c.carry("plans/c", "plans/a")
				looks()
				looks()
				if err := saves(t, d, "plans/a/Other.txt", "of the first", 0, 9); err != nil {
					t.Fatal(err)
				}
				time.Sleep(time.Minute)
				c.carry("plans/a", "plans/x")
				c.carry("plans/b", "plans/a")
				c.carry("plans/x", "plans/b")
				if start {
					stops(t, d)
					d = s.opens(t, c, dir)
				}
				for range 5 {
					looks()
				}
				if n := len(d.Changes()); n != 3 {
					t.Errorf("%d wait: %+v", n, d.Changes())
				}
				c.with(func() { c.fail = nil })
				for range 30 {
					looks()
				}
				for _, w := range d.Changes() {
					if w.Why == "" {
						t.Errorf("%s waits, and nobody says why", w.Path)
					}
				}
				s.open = append(s.open, "archive/third")
				if err := d.Allow(s.open, dir, t.Logf); err != nil {
					t.Fatal(err)
				}
				for range 30 {
					looks()
				}
				all := c.texts()
				if all["archive/third/Same.txt"] != "of the third" || all["plans/a/Same.txt"] != "of the second" || all["plans/b/Other.txt"] != "of the first" {
					t.Errorf("the server has %q, and these wait: %+v", all, d.Changes())
				}
			})
		})
	}
}

// TestOneFolderAfterTheOther has files wait in a folder that somebody else gives another name, and another folder gets the old one. A person here has that one
// in view and saves in it while the first ones wait still. Each of them goes to its own folder.
func TestOneFolderAfterTheOther(t *testing.T) {
	for _, one := range []struct {
		open []string
		to   string
	}{{[]string{"plans"}, "plans/b"}, {[]string{"plans/a"}, "plans/b"}, {[]string{"plans/a", "archive"}, "archive/a"}} {
		for _, start := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, %s, start %v", one.open, one.to, start), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					c, s, dir := aLibrary(), &settings{open: one.open}, t.TempDir()
					c.with(func() { c.folders["plans/a"], c.folders["plans/a/in"] = true, true })
					c.save("plans/a/Notes.txt", "old")
					c.save("plans/a/in/Deep.txt", "old")
					d := s.opens(t, c, dir)
					defer func() { finish(t, d) }()
					time.Sleep(time.Minute)
					looks := func() {
						for _, p := range []string{"", "plans", "archive", "plans/a", "plans/a/in"} {
							_, _ = d.List(By(t.Context(), 9), p)
						}
					}
					looks()
					readBy(t, d, "plans/a/Notes.txt", 8)
					readBy(t, d, "plans/a/in/Deep.txt", 8)
					c.with(func() {
						c.fail = func(what, _ string) error {
							if what == "put" || what == "folder" {
								return ErrFull
							}
							return nil
						}
					})
					for _, name := range []string{"Notes.txt", "New.txt", "in/Deep.txt", "in/New.txt"} {
						if err := saves(t, d, "plans/a/"+name, "first", 0, 8); err != nil {
							t.Fatal(err)
						}
					}
					time.Sleep(time.Minute)
					if start {
						stops(t, d)
					}
					c.carry("plans/a", one.to)
					c.with(func() { c.folders["plans/a"], c.folders["plans/a/in"] = true, true })
					if start {
						d = s.opens(t, c, dir)
					}
					// It takes a while before anybody finds out by themselves, and a person can be there before that.
					looks()
					for _, name := range []string{"Second.txt", "in/Second.txt"} {
						if err := saves(t, d, "plans/a/"+name, "second", 0, 9); err != nil {
							t.Error(err)
						}
					}
					time.Sleep(5 * time.Second)
					c.with(func() { c.fail = nil })
					time.Sleep(time.Hour)
					// Both go on with what they have.
					if err := saves(t, d, "plans/a/in/Second.txt", "third", 0, 9); err != nil {
						t.Error(err)
					}
					time.Sleep(time.Hour)
					all := c.texts()
					want := map[string]string{
						one.to + "/Notes.txt": "first", one.to + "/New.txt": "first", one.to + "/in/Deep.txt": "first", one.to + "/in/New.txt": "first",
						"plans/a/Second.txt": "second", "plans/a/in/Second.txt": "third", "plans/work/Notes.txt": "one", "plans/work/may/Plan of May.docx": "one",
					}
					if !maps.Equal(all, want) {
						t.Errorf("the server has %q", all)
					}
					for _, w := range d.Changes() {
						t.Errorf("%s waits: %s", w.Path, w.Why)
					}
				})
			})
		}
	}
}

// TestTheNameIsNobodysAgain has a file wait in a folder that somebody moves away. Another folder gets the name and then loses it too, so that nothing is
// there any more. The person still hears where the first one is, and what waits goes there once that place is open.
func TestTheNameIsNobodysAgain(t *testing.T) {
	for _, then := range []string{"renamed", "deleted", "moved"} {
		for _, start := range []string{"never", "before", "after"} {
			for _, looked := range []bool{false, true} {
				for _, later := range []time.Duration{0, time.Hour} {
					t.Run(fmt.Sprintf("%s, start %s, looked %v, %v later", then, start, looked, later), func(t *testing.T) {
						synctest.Test(t, func(t *testing.T) {
							c, s, dir := aLibrary(), &settings{open: []string{"plans/work"}}, t.TempDir()
							d := s.opens(t, c, dir)
							defer func() { finish(t, d) }()
							pause := time.Minute
							looks := func() {
								for _, p := range []string{"", "plans", "archive", "plans/work"} {
									_, _ = d.List(By(t.Context(), 9), p)
								}
								time.Sleep(pause)
							}
							again := func(when string) {
								if start == when {
									stops(t, d)
									d = s.opens(t, c, dir)
								}
							}
							looks()
							c.with(func() {
								c.fail = func(what, _ string) error {
									if what == "put" || what == "folder" {
										return ErrFull
									}
									return nil
								}
							})
							files := []string{"New.txt", "Notes.txt"}
							if later == 0 {
								// A file that a program has read has a number by itself, and can show the way to the others.
								files = files[:1]
							} else {
								readBy(t, d, "plans/work/Notes.txt", 8)
							}
							for _, name := range files {
								if err := saves(t, d, "plans/work/"+name, "first", 0, 8); err != nil {
									t.Fatal(err)
								}
							}
							time.Sleep(time.Minute)
							c.carry("plans/work", "archive/work")
							c.with(func() { c.folders["plans/work"] = true })
							if looked {
								looks()
							}
							again("before")
							c.with(func() { c.fail = nil })
							time.Sleep(time.Hour)
							if later == 0 {
								// All of it happens within the same minute.
								pause = 10 * time.Second
							}
							switch then {
							case "renamed":
								c.carry("plans/work", "plans/y")
							case "deleted":
								c.discard("plans/work")
							case "moved":
								c.carry("plans/work", "open/work")
							}
							looks()
							again("after")
							for range 3 {
								looks()
								time.Sleep(later)
							}
							for _, w := range d.Changes() {
								if !strings.HasSuffix(w.Why, "archive/work now, and saving is not on there") {
									t.Errorf("%s waits: %s", w.Path, w.Why)
								}
							}
							if n := len(d.Changes()); n != len(files) {
								t.Errorf("%d wait", n)
							}
							if at := d.MovedAway()["plans/work"]; at != "archive/work" {
								t.Errorf("the folder is at %q", at)
							}
							// The person lets it go there.
							s.open = append(s.open, "archive/work")
							if err := d.Allow(s.open, dir, t.Logf); err != nil {
								t.Fatal(err)
							}
							ctx, stop := context.WithTimeout(t.Context(), time.Minute)
							if left := d.Settle(ctx); left > 0 {
								t.Errorf("these still wait: %+v", d.Changes())
							}
							stop()
							for _, name := range files {
								if got := c.has("archive/work/" + name); got != "first" {
									t.Errorf("%s has %q", name, got)
								}
							}
						})
					})
				}
			}
		}
	}
}

// TestTheFolderOfSomebodyElse has a program rename and delete a folder that it has seen a moment ago. Meanwhile somebody gives that one another name and makes
// a new one, which nobody here has seen. That stays as it is, and whoever looks again can do the same with it.
func TestTheFolderOfSomebodyElse(t *testing.T) {
	for _, what := range []string{"rename", "delete"} {
		for _, again := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, looks again %v", what, again), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					c, s := aLibrary(), &settings{open: []string{"plans"}}
					c.with(func() { c.folders["plans/a"] = true })
					d := s.opens(t, c, t.TempDir())
					defer finish(t, d)
					for _, p := range []string{"", "plans", "plans/a"} {
						d.names(t, p)
					}
					time.Sleep(5 * time.Second)
					c.carry("plans/a", "plans/b")
					theirs := ""
					c.with(func() { c.folders["plans/a"], theirs = true, c.number("plans/a") })
					does := func() error {
						if what == "rename" {
							return d.Rename(By(t.Context(), 8), "plans/a", "plans/c", false)
						}
						return d.Remove(By(t.Context(), 8), "plans/a", nil)
					}
					if err := does(); !errors.Is(err, ErrBusy) {
						t.Errorf("%v", err)
					}
					c.with(func() {
						if c.number("plans/a") != theirs || !c.folders["plans/a"] || c.folders["plans/c"] {
							t.Errorf("the server has %v", c.folders)
						}
					})
					if !again {
						return
					}
					if got := d.names(t, "plans"); !slices.Contains(got, "a/") || !slices.Contains(got, "b/") {
						t.Errorf("%q", got)
					}
					if err := does(); err != nil {
						t.Error(err)
					}
					c.with(func() {
						if c.folders["plans/a"] || !c.folders["plans/b"] || c.folders["plans/c"] != (what == "rename") {
							t.Errorf("the server has %v", c.folders)
						}
					})
				})
			})
		}
	}
}

// TestLooking has the server give no answer after a start. Until there is one, nobody knows whether an open folder is where it was, and after that they do,
// also if a file waits there for another reason.
func TestLooking(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, s, dir := aLibrary(), &settings{open: []string{"plans/work"}}, t.TempDir()
		d := s.opens(t, c, dir)
		defer func() { finish(t, d) }()
		time.Sleep(time.Minute)
		if got := d.Looking(); len(got) > 0 {
			t.Errorf("after a minute somebody is looking for %q", got)
		}
		for _, p := range []string{"", "plans", "plans/work"} {
			d.names(t, p)
		}
		c.with(func() { c.fail = func(string, string) error { return ErrOffline } })
		if err := saves(t, d, "plans/work/New.txt", "mine", 0, 8); err != nil {
			t.Error(err)
		}
		time.Sleep(time.Minute)
		stops(t, d)
		d = s.opens(t, c, dir)
		time.Sleep(time.Minute)
		if got := d.Looking(); !slices.Equal(got, []string{"plans/work"}) {
			t.Errorf("without an answer somebody is looking for %q", got)
		}
		c.with(func() {
			c.fail = func(what, _ string) error {
				if what == "put" {
					return ErrFull
				}
				return nil
			}
		})
		d.Awake()
		time.Sleep(time.Minute)
		if got := d.Looking(); len(got) > 0 {
			t.Errorf("with an answer somebody is looking for %q", got)
		}
		c.with(func() { c.fail = nil })
		time.Sleep(time.Hour)
	})
}

// TestManyWaitForOneFolder: it is in a folder now that is not open for changes, and what was saved in it waits until a person opens it there. The
// number of files makes no difference for the server.
func TestManyWaitForOneFolder(t *testing.T) {
	for _, down := range []bool{false, true} {
		t.Run(fmt.Sprintf("down %v", down), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, s, dir := aLibrary(), &settings{open: []string{"plans/work"}}, t.TempDir()
				d := s.opens(t, c, dir)
				defer func() { finish(t, d) }()
				for _, p := range []string{"", "plans", "plans/work", "plans/work/may"} {
					d.names(t, p)
				}
				time.Sleep(time.Minute)
				c.with(func() { c.fail = func(string, string) error { return ErrOffline } })
				const files = 200
				for i := range files {
					in := "plans/work"
					if i%2 == 0 {
						in += "/may"
					}
					if err := saves(t, d, fmt.Sprintf("%s/%d.txt", in, i), "x", 0, 8); err != nil {
						t.Fatal(err)
					}
				}
				time.Sleep(time.Minute)
				if down {
					stops(t, d)
				}
				c.carry("plans/work", "archive/work")
				asked := 0
				c.with(func() { c.fail = func(string, string) error { asked++; return nil } })
				if down {
					d = s.opens(t, c, dir)
				} else {
					d.Awake()
				}
				time.Sleep(time.Hour)
				c.with(func() { asked = 0 })
				time.Sleep(6 * time.Hour)
				c.with(func() {
					if asked > 6*100 {
						t.Errorf("%d requests in six hours", asked)
					}
				})
				if all := c.texts(); len(all) != 2 {
					t.Errorf("the server has %q", all)
				}
				if len(d.Changes()) != files {
					t.Errorf("%d files wait", len(d.Changes()))
				}
				// All of them go as soon as a person says so.
				s.mu.Lock()
				s.open = append(s.open, "archive/work")
				open := slices.Clone(s.open)
				s.mu.Unlock()
				if err := d.Allow(open, dir, t.Logf); err != nil {
					t.Fatal(err)
				}
				time.Sleep(30 * time.Minute)
				if all := c.texts(); len(all) != files+2 {
					t.Errorf("the server has %d files", len(all))
				}
			})
		})
	}
}

// TestAClosedFolderIsForgotten: it gets another name while the drive is down, and a person opens a new one with the old name before the next start.
func TestAClosedFolderIsForgotten(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, s, dir := aLibrary(), &settings{open: []string{"archive", "plans/work"}}, t.TempDir()
		d := s.opens(t, c, dir)
		time.Sleep(time.Minute)
		s.open = []string{"archive"}
		if err := d.Allow(s.open, dir, t.Logf); err != nil {
			t.Fatal(err)
		}
		d.AllowDeleting(s.open)
		time.Sleep(time.Hour)
		stops(t, d)
		c.carry("plans/work", "plans/2026")
		c.with(func() { c.folders["plans/work"] = true })
		s.open = []string{"archive", "plans/work"}
		d = s.opens(t, c, dir)
		defer func() { finish(t, d) }()
		time.Sleep(time.Hour)
		_, _ = d.List(By(t.Context(), 9), "plans")
		time.Sleep(time.Hour)
		if got := s.are(); got != "archive, plans/work" {
			t.Errorf("open are %s", got)
		}
	})
}

// TestItIsMovedWhileSomebodyOpensIt: a program opens a file in the moment in which the drive finds out that its folder has another name, and that another
// one has the old name. Nobody knows of the program by then.
func TestItIsMovedWhileSomebodyOpensIt(t *testing.T) {
	const p = "plans/work/b.txt"
	for how := range ways {
		for _, restart := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d, restart %v", how, restart), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					r := &restarts{T: t, c: newCabinet(), dir: t.TempDir(), disk: t.TempDir(), open: []string{"plans/work"}, began: func(int) string { return "this morning" }}
					for _, f := range []string{"plans", "plans/work", "plans/other"} {
						r.c.folders[f] = true
					}
					r.c.save(p, "of May")
					r.c.save("plans/other/b.txt", "of June")
					r.starts()
					defer func() { finish(t, r.d) }()
					looks := func() {
						for _, f := range []string{"", "plans", "plans/work", "plans/other", "plans/2026"} {
							_, _ = r.d.List(By(t.Context(), 9), f)
						}
						time.Sleep(time.Second)
					}
					looks()
					// Because of this one, all that is known here goes along with the folder.
					if _, err := readsAs(t, r.d, p, 8); err != nil {
						t.Fatal(err)
					}
					f, err := r.d.Open(By(t.Context(), 11), p)
					if err != nil {
						t.Fatal(err)
					}
					r.c.carry("plans/work", "plans/2026")
					r.c.carry("plans/other", "plans/work")
					time.Sleep(time.Minute)
					looks()
					buf := make([]byte, 100)
					n, err := f.By(11).Shared().ReadAt(By(t.Context(), 11), buf, 0)
					f.Done()
					if got := string(buf[:n]); got != "of May" {
						t.Fatalf("it read %q %v", got, err)
					}
					time.Sleep(time.Minute)
					looks()
					if restart {
						r.ends()
						r.starts()
						time.Sleep(time.Minute)
						looks()
					}
					if err := saves(t, r.d, p, "of May, and more", how, 11); err != nil {
						t.Error(err)
					}
					time.Sleep(time.Hour)
					if all := r.c.texts(); all[p] != "of June" || !slices.Contains(slices.Collect(maps.Values(all)), "of May, and more") {
						t.Errorf("the server has %q", all)
					}
				})
			})
		}
	}
}

// TestSavedInAFolderThatIsNotOpenAnyMore: a program has a file on its screen by a name that the open folder had only for some time. Now another folder
// has that name, and nothing can be saved in there. The file is where its folder is.
func TestSavedInAFolderThatIsNotOpenAnyMore(t *testing.T) {
	const p = "plans/2026/Notes.txt"
	for how := range ways {
		t.Run(fmt.Sprint(how), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, s, dir := aLibrary(), &settings{open: []string{"plans/work"}}, t.TempDir()
				d := s.opens(t, c, dir)
				defer func() { finish(t, d) }()
				looks := func() {
					for _, f := range []string{"", "plans", "plans/2026", "plans/2027"} {
						_, _ = d.List(By(t.Context(), 9), f)
					}
					time.Sleep(time.Minute)
					d.Rest()
				}
				looks()
				c.carry("plans/work", "plans/2026")
				looks()
				if text, err := readsAs(t, d, p, 7); err != nil || text != "one" {
					t.Fatalf("%q %v", text, err)
				}
				c.carry("plans/2026", "plans/2027")
				c.with(func() { c.folders["plans/2026"] = true })
				c.save("plans/2026/Theirs.txt", "of others")
				for range 15 {
					looks()
				}
				if got := s.are(); got != "plans/2027, plans/work" {
					t.Fatalf("open are %s", got)
				}
				if err := saves(t, d, p, "mine", how, 7); err != nil {
					t.Error(err)
				}
				time.Sleep(time.Hour)
				all := c.texts()
				if all["plans/2027/Notes.txt"] != "mine" || all["plans/2026/Theirs.txt"] != "of others" || len(all) != 3 {
					t.Errorf("the server has %q", all)
				}
				// It is another one that means the new folder.
				if err := saves(t, d, p, "mine too", how, 8); err == nil {
					t.Error("another program could save there")
				}
			})
		})
	}
}

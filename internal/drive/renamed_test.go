package drive

import (
	"errors"
	"fmt"
	"os"
	"path"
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
		{"only in case", "plans/work", "plans/Work", ""},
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
					if one.now == "" {
						if s.asked > 0 {
							t.Errorf("it is where it was, and is open as %s", s.are())
						}
						return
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

package drive

import (
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// settings are the folders that are open for changes, as the service keeps them for a drive.
type settings struct {
	mu sync.Mutex
	// open are all of them, and followed those that nobody has named.
	open, followed []string
	// deletes are those in which something can be deleted too, and nil means all of them. traded is how often two of them got the names of each other.
	deletes []string
	traded  int
	// given are the names of open folders that another folder has got.
	given []string
	news  []Trouble
	asked int
	// finds is called when a folder was found under a new name, before it is open there, or it is nil.
	finds func(*Drive)
	// tell hears what the log would say, or it is nil.
	tell func(format string, args ...any)
	// disk has the copies and what programs have read, or it is "" and the next start knows nothing of that.
	disk string
}

// opens starts a drive on a folder of this computer, with what the service does when a folder has another name.
func (s *settings) opens(t *testing.T, c Remote, dir string) *Drive {
	t.Helper()
	var copies *Copies
	if s.disk != "" {
		var err error
		if copies, err = OpenCopies(s.disk, 1<<24); err != nil {
			t.Fatal(err)
		}
	}
	d := New(c, NewMemory(1<<20), copies, "x")
	d.Brake = &counter{}
	tell := s.tell
	if tell == nil {
		tell = t.Logf
	}
	// One after the other, as in the service. Otherwise the folders from before a new name can come after those with it. A channel and not a lock, because
	// pretend time stands still while somebody waits for a lock.
	turn := make(chan struct{}, 1)
	apply := func() {
		turn <- struct{}{}
		defer func() { <-turn }()
		s.mu.Lock()
		open, deletes := slices.Clone(s.open), slices.Clone(s.deletes)
		s.mu.Unlock()
		if deletes == nil {
			deletes = open
		}
		if err := d.Allow(open, dir, tell); err != nil {
			t.Error(err)
		}
		d.AllowDeleting(deletes)
		if saved, err := d.Rescue(t.TempDir()); len(saved) > 0 || err != nil {
			t.Errorf("not in an open folder any more: %q %v", saved, err)
		}
	}
	d.Trouble = func(n Trouble) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.news = append(s.news, n)
	}
	d.Traded = func(string, string) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.traded++
	}
	d.Renames = func(was []string, to string, open bool) {
		if open {
			return
		}
		if s.finds != nil {
			s.finds(d)
		}
		s.mu.Lock()
		s.asked++
		s.followed = append(s.followed, to)
		if slices.Contains(s.open, was[0]) {
			s.open = append(s.open, to)
		}
		if slices.Contains(s.deletes, was[0]) {
			s.deletes = append(s.deletes, to)
		}
		s.mu.Unlock()
		apply()
	}
	d.Another = func(p string, ours []string) {
		s.mu.Lock()
		s.given = append(s.given, p)
		s.mu.Unlock()
		if len(ours) == 0 {
			d.Unused(p)
		}
	}
	d.Unused = func(p string) {
		s.mu.Lock()
		named := !slices.Contains(s.followed, p)
		if !named {
			s.open = slices.DeleteFunc(slices.Clone(s.open), func(f string) bool { return f == p })
			s.deletes = slices.DeleteFunc(slices.Clone(s.deletes), func(f string) bool { return f == p })
			s.followed = slices.DeleteFunc(slices.Clone(s.followed), func(f string) bool { return f == p })
		}
		s.mu.Unlock()
		if !named {
			apply()
		}
	}
	runsHere(d, func(int) bool { return true })
	apply()
	return d
}

func (s *settings) are() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(slices.Sorted(slices.Values(s.open)), ", ")
}

// texts are what is in all files of the cabinet, by their paths, without those that each one has.
func (c *cabinet) texts() map[string]string {
	c.mu.Lock()
	defer c.mu.Unlock()
	all := map[string]string{}
	for p, f := range c.files {
		if p == "open/Plan.txt" || p == "shut/Theirs.txt" {
			continue
		}
		if all[p] = string(f.data); strings.HasSuffix(p, ".docx") {
			all[p] = part(all[p], "word/document.xml")
		}
	}
	return all
}

// aLibrary has a folder that is open for changes, and one beside the folder that this is in.
func aLibrary() *cabinet {
	c := newCabinet()
	for _, p := range []string{"plans", "plans/work", "plans/work/may", "archive"} {
		c.folders[p] = true
	}
	c.save("plans/work/may/Plan of May.docx", wordy("one"))
	c.save("plans/work/Notes.txt", "one")
	return c
}

// TestAFolderGetsItsOldNameBack: somebody gives a folder another name and then the old one again, or one above it, while programs here work with
// what is in it. Each of them goes on saving to the file that it has read, and nothing is there twice.
func TestAFolderGetsItsOldNameBack(t *testing.T) {
	for _, one := range []struct{ from, to string }{{"plans/work", "plans/new"}, {"plans/work/may", "plans/work/june"}, {"plans", "all"}} {
		for _, looks := range []bool{false, true} {
			for between := range 3 {
				t.Run(fmt.Sprintf("%s, looks %v, %d saved in between", one.from, looks, between), func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						const doc, txt = "plans/work/may/Plan of May.docx", "plans/work/Notes.txt"
						c := newCabinet()
						for _, p := range []string{"plans", "plans/work", "plans/work/may"} {
							c.folders[p] = true
						}
						c.save(doc, wordy("one"))
						c.save(txt, "one")
						d := New(c, NewMemory(1<<20), nil, "x")
						d.Brake = &counter{}
						if err := d.Allow([]string{""}, t.TempDir(), t.Logf); err != nil {
							t.Fatal(err)
						}
						runsHere(d, func(int) bool { return true })
						defer finish(t, d)
						look := func() {
							for _, p := range []string{"", "plans", "plans/work", "plans/work/may"} {
								_, _ = d.List(By(t.Context(), 9), p)
								time.Sleep(time.Second)
							}
						}
						look()
						closes := opensInWord(t, d, doc, 7)
						readBy(t, d, txt, 8)
						time.Sleep(time.Minute)
						text := ""
						for round := range 3 {
							c.carry(one.from, one.to)
							time.Sleep(time.Minute)
							if looks {
								look()
							}
							for i := range between {
								text = fmt.Sprintf("away %d %d", round, i)
								if err := errors.Join(savesInWord(t, d, doc, text, 7), saves(t, d, txt, text, 1, 8)); err != nil {
									t.Errorf("round %d, away: %v", round, err)
								}
								time.Sleep(time.Minute)
							}
							c.carry(one.to, one.from)
							time.Sleep(time.Minute)
							if looks {
								look()
							}
							text = fmt.Sprintf("back %d", round)
							if err := errors.Join(savesInWord(t, d, doc, text, 7), saves(t, d, txt, text, 1, 8)); err != nil {
								t.Errorf("round %d, back: %v", round, err)
							}
							time.Sleep(time.Minute)
						}
						if err := closes(); err != nil {
							t.Error(err)
						}
						time.Sleep(time.Hour)
						if all := c.texts(); len(all) != 2 || all[doc] != text || all[txt] != text || len(d.Changes()) > 0 {
							t.Errorf("the server has %q, and these wait: %+v", all, d.Changes())
						}
					})
				})
			}
		}
	}
}

// TestAFileComesBackAndGoesOnceMore: a file that was saved here has followed its folder to another name, and is back with that. Another program saves
// TestTheOneAboveGetsItsOldNameBack: somebody renames the folder above one that is open for changes, and takes that back a little later. The drive can hear
// of the one in it first. What it knows of the old place of that is not true for the new place, where the folder is.
func TestTheOneAboveGetsItsOldNameBack(t *testing.T) {
	const p = "plans/work/may/0.txt"
	for how := range ways {
		for _, first := range []string{"the one in it first", "the one above first"} {
			t.Run(fmt.Sprintf("%d, %s", how, first), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					c, s := aLibrary(), &settings{open: []string{"plans/work"}}
					c.save(p, "one")
					d := s.opens(t, c, t.TempDir())
					defer finish(t, d)
					// It writes down the number of the folder first.
					time.Sleep(time.Second)
					looks := func(top string) (names []string) {
						for _, f := range []string{"", top, top + "/work", top + "/work/may"} {
							all, _ := d.List(By(t.Context(), 9), f)
							for _, e := range all {
								names = append(names, path.Join(f, e.Name))
							}
						}
						return names
					}
					looks("plans")
					if got := readBy(t, d, p, 11); got != "one" {
						t.Fatalf("it reads %q", got)
					}
					above, in := d.numberOf("plans"), d.numberOf("plans/work")
					c.carry("plans", "all")
					if first == "the one in it first" {
						if err := d.along(t.Context(), "plans/work", "all/work", in, true, d.trail.length()); err != nil {
							t.Fatal(err)
						}
					}
					if err := d.along(t.Context(), "plans", "all", above, true, d.trail.length()); err != nil {
						t.Fatal(err)
					}
					// It is there at once for whoever looks.
					if got := looks("all"); !slices.Contains(got, "all/work") || !slices.Contains(got, "all/work/may/0.txt") {
						t.Errorf("a window shows %q", got)
					}
					// The new place is opened too.
					if err := d.trace(t.Context(), []string{"plans/work"}); err != nil {
						t.Fatal(err)
					}
					time.Sleep(time.Second)
					if err := saves(t, d, p, "two", how, 11); err != nil {
						t.Errorf("the first time: %v", err)
					}
					time.Sleep(time.Minute)
					if got := c.has("all/work/may/0.txt"); got != "two" {
						t.Errorf("it has %q", got)
					}
					c.carry("all", "plans")
					time.Sleep(100 * time.Millisecond)
					if err := saves(t, d, p, "three", how, 11); err != nil {
						t.Errorf("under its old name: %v", err)
					}
					time.Sleep(20 * time.Minute)
					if got := c.has(p); got != "three" {
						t.Errorf("it has %q, and these wait: %+v", got, d.Changes())
					}
				})
			})
		}
	}
}

// it then, right when the folder is renamed once more. There is one version of it after that, and no copy beside it.
func TestAFileComesBackAndGoesOnceMore(t *testing.T) {
	const txt = "plans/work/may/Notes.txt"
	for how := range ways {
		t.Run(strconv.Itoa(how), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, s, dir := aLibrary(), &settings{open: []string{""}}, t.TempDir()
				c.save(txt, "one")
				d := s.opens(t, c, dir)
				defer func() { finish(t, d) }()
				looks := func() {
					for _, p := range []string{"", "plans", "plans/work", "plans/work/may"} {
						_, _ = d.List(By(t.Context(), 9), p)
						time.Sleep(time.Second)
					}
				}
				looks()
				readBy(t, d, txt, 8)
				if err := saves(t, d, txt, "two", how, 8); err != nil {
					t.Error(err)
				}
				c.carry("plans/work", "plans/new")
				// The drive starts again before that is out, and follows the file only.
				stops(t, d)
				d = s.opens(t, c, dir)
				time.Sleep(time.Hour)
				c.carry("plans/new", "plans/work")
				time.Sleep(time.Hour)
				looks()
				readBy(t, d, txt, 10)
				if err := saves(t, d, txt, "three", how, 10); err != nil {
					t.Error(err)
				}
				c.carry("plans/work", "plans/new")
				time.Sleep(time.Hour)
				if err := saves(t, d, txt, "four", how, 10); err != nil {
					t.Error(err)
				}
				time.Sleep(time.Hour)
				if all := c.texts(); len(all) != 3 || all["plans/new/may/Notes.txt"] != "four" || len(d.Changes()) > 0 {
					t.Errorf("the server has %q, and these wait: %+v", all, d.Changes())
				}
			})
		})
	}
}

// TestANewFileWaitsWhileAnotherFolderComes: a program makes a file in a folder that it knows under its old name. Before the file is out, there is
// another folder with that name, and in it a file of somebody else with the name of the new one. The program has never seen that, and does not write
// over it.
func TestANewFileWaitsWhileAnotherFolderComes(t *testing.T) {
	const txt = "plans/work/may/Fresh.txt"
	// The others put an old version out of the way, and there is none.
	for _, how := range []int{0, 1, 3} {
		for _, here := range []bool{false, true} {
			for _, wait := range []time.Duration{0, time.Second, 3 * time.Second, time.Minute} {
				t.Run(fmt.Sprintf("%d, moved here %v, after %v", how, here, wait), func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						c, s := aLibrary(), &settings{open: []string{""}}
						c.folders["archive/may"] = true
						c.save("archive/may/Fresh.txt", "theirs")
						d := s.opens(t, c, t.TempDir())
						defer func() { finish(t, d) }()
						looks := func() {
							for _, p := range []string{"", "plans", "plans/work", "plans/work/may", "archive", "archive/may"} {
								_, _ = d.List(By(t.Context(), 9), p)
							}
						}
						looks()
						readBy(t, d, "plans/work/may/Plan of May.docx", 8)
						time.Sleep(time.Minute)
						c.carry("plans/work", "plans/new")
						time.Sleep(time.Minute)
						if err := saves(t, d, txt, "mine", how, 8); err != nil {
							t.Fatal(err)
						}
						time.Sleep(wait)
						if here {
							if err := d.Rename(By(t.Context(), 9), "archive", "plans/work", false); err != nil {
								t.Fatal(err)
							}
						} else {
							c.carry("archive", "plans/work")
							time.Sleep(time.Minute)
						}
						looks()
						if err := saves(t, d, txt, "mine too", how, 8); err != nil {
							t.Error(err)
						}
						time.Sleep(time.Hour)
						all, mine := c.texts(), 0
						for _, text := range all {
							if text == "mine too" {
								mine++
							}
						}
						if all[txt] != "theirs" || mine != 1 || len(d.Changes()) > 0 {
							t.Errorf("the server has %q, and these wait: %+v", all, d.Changes())
						}
					})
				})
			}
		}
	}
}

// TestNamesThatChangeAllTheTime has three programs save, each a file of its own, while somebody else gives the folder one name after the other. The
// network goes and comes, and the drive starts again. What each has saved last is there in the end, and nothing else.
func TestNamesThatChangeAllTheTime(t *testing.T) {
	from, _ := strconv.Atoi(os.Getenv("SPOONDRIVE_FROM"))
	for seed := from; seed < from+roundsOr(120); seed++ {
		t.Run(strconv.Itoa(seed), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) { namesChange(t, seed, "plans/work") })
		})
	}
}

// TestNamesThatChangeInAnOpenLibrary is the same where all of the library is open for changes.
func TestNamesThatChangeInAnOpenLibrary(t *testing.T) {
	from, _ := strconv.Atoi(os.Getenv("SPOONDRIVE_FROM"))
	for seed := from; seed < from+roundsOr(120); seed++ {
		t.Run(strconv.Itoa(seed), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) { namesChange(t, seed, "") })
		})
	}
}

// namesChange is one of these stories.
func namesChange(t *testing.T, seed int, opened string) {
	r := rand.New(rand.NewPCG(uint64(seed), 7))
	c, s, dir := aLibrary(), &settings{open: []string{opened}}, t.TempDir()
	var log []string
	var writes sync.Mutex
	note := func(format string, args ...any) {
		writes.Lock()
		defer writes.Unlock()
		log = append(log, time.Now().Format("15:04:05.0 ")+fmt.Sprintf(format, args...))
	}
	now, names := "plans/work", []string{"plans/work", "plans/a", "plans/b", "all/work", "all/a"}
	s.tell = note
	d := s.opens(t, c, dir)
	defer func() { finish(t, d) }()
	// knows is under which name each program has its file open, and last what it has saved.
	knows, last := map[int]string{}, map[int]string{}
	file := func(who int) string { return fmt.Sprintf("/may/%d.txt", who) }
	for who := range 3 {
		last[who] = "one"
		c.save(now+file(who), "one")
	}
	program, offline, n := 10, false, 0
	who := map[int]int{}
	looks := func() {
		for _, p := range []string{"", parent(now), now, now + "/may"} {
			_, _ = d.List(By(t.Context(), 9), p)
		}
	}
	looks()
	for range 40 {
		time.Sleep([]time.Duration{100 * time.Millisecond, 3 * time.Second, time.Minute, 15 * time.Minute}[r.IntN(4)])
		d.Rest()
		one := r.IntN(3)
		switch what := r.IntN(12); {
		case what < 6:
			if knows[one] == "" {
				if offline {
					continue
				}
				// It is there under its new name as soon as somebody looks.
				for range 3 {
					looks()
					time.Sleep(40 * time.Second)
				}
				program++
				knows[one], who[one] = now, program
				if got := readBy(t, d, now+file(one), program); got != last[one] {
					t.Errorf("%d reads %q, and has saved %q", one, got, last[one])
				}
				note("%d opens %s as %d", one, now+file(one), program)
			}
			n++
			text, how := fmt.Sprint(one, " ", n), r.IntN(ways)
			if offline {
				// Nothing can be deleted, moved or read then, and programs that do so hear that.
				how = 0
			}
			err := saves(t, d, knows[one]+file(one), text, how, who[one])
			note("%d saves %q in %s, %d: %v", one, text, knows[one]+file(one), how, err)
			if err != nil && !offline {
				// Very rarely the drive finds out only then where the folder is, while something else goes out there. The program says that it could not
				// save, and does it once more.
				time.Sleep(10 * time.Second)
				err = saves(t, d, knows[one]+file(one), text, how, who[one])
				note("%d saves that again: %v", one, err)
			}
			if err != nil {
				if !offline || !errors.Is(err, ErrOffline) {
					t.Errorf("%d could not save: %v", one, err)
				}
				continue
			}
			last[one] = text
		case what < 8:
			next := names[r.IntN(len(names))]
			if next == now {
				continue
			}
			if up := parent(next); up != parent(now) {
				// The one above gets another name, and this one stays.
				next = up + "/" + path.Base(now)
				c.carry(parent(now), up)
			} else {
				c.carry(now, next)
			}
			note("%s is %s", now, next)
			now = next
		case what == 8:
			looks()
		case what == 9:
			delete(knows, one)
			note("%d ends", one)
		case what == 10:
			offline = !offline
			note("offline: %v", offline)
			c.with(func() {
				if c.fail = nil; offline {
					c.fail = func(string, string) error { return ErrOffline }
				}
			})
		case r.IntN(2) == 0:
			clear(knows)
			note("the drive starts again")
			stops(t, d)
			d = s.opens(t, c, dir)
		}
	}
	c.with(func() { c.fail = nil })
	d.Awake()
	for i := range 8 {
		if i == 4 {
			// Nobody has anything open any more, and then nobody needs the names in between.
			runsHere(d, func(int) bool { return false })
		}
		looks()
		time.Sleep(20 * time.Minute)
		d.Rest()
	}
	all, want := c.texts(), map[string]string{now + "/may/Plan of May.docx": "one", now + "/Notes.txt": "one"}
	for one, text := range last {
		want[now+file(one)] = text
	}
	if !maps.Equal(all, want) || len(d.Changes()) > 0 {
		t.Errorf("the server has %q\nwant %q\nthese wait: %+v", all, want, d.Changes())
	}
	open := []string{opened}
	if opened != "" && now != opened {
		open = append(open, now)
	}
	slices.Sort(open)
	if got := s.are(); got != strings.Join(open, ", ") {
		t.Errorf("open are %s, want %s", got, open)
	}
	if t.Failed() {
		t.Fatalf("seed %d:\n%s", seed, strings.Join(log, "\n"))
	}
}

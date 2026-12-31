package drive

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// The numbers of the programs in these tests can be those of real ones on the computer, and none of these goes on after a restart.
func init() { began = func(int) string { return "" } }

// restarts is a drive that starts again and again with what is on the disk, while the programs on it go on.
type restarts struct {
	*testing.T
	c         *cabinet
	d         *Drive
	dir, disk string
	open      []string
	// began says when a program began.
	began func(int) string
	heard []Trouble
}

func (r *restarts) starts() {
	r.Helper()
	copies, err := OpenCopies(r.disk, 1<<24)
	if err != nil {
		r.Fatal(err)
	}
	r.d = New(r.c, NewMemory(1<<20), copies, "x")
	r.d.Brake, r.d.began = &counter{}, r.began
	runsHere(r.d, func(int) bool { return true })
	r.d.Trouble = func(n Trouble) { r.heard = append(r.heard, n) }
	r.d.Renames = func(_ []string, to string, open bool) {
		if open {
			return
		}
		// As the service does it.
		r.open = append(slices.Clone(r.open), to)
		if err := r.d.Allow(r.open, r.dir, r.Logf); err != nil {
			r.Error(err)
		}
		r.d.AllowDeleting(r.open)
	}
	if err := r.d.Allow(r.open, r.dir, r.Logf); err != nil {
		r.Fatal(err)
	}
	r.d.AllowDeleting(r.open)
}

// ends does it as the service does: what can go out goes, and the disk gets the rest.
func (r *restarts) ends() {
	r.d.Keep()
	stops(r.T, r.d)
	r.d.Close()
}

// breaks ends it in the middle of everything. What the next start finds is what was on the disk by then.
func (r *restarts) breaks() {
	stops(r.T, r.d)
	r.d.Close()
}

// looks has another program list all folders.
func (r *restarts) looks() {
	for _, p := range []string{"", "plans", "plans/work", "plans/work/may"} {
		_, _ = r.d.List(By(r.Context(), 9), p)
		time.Sleep(time.Second)
	}
}

func restarting(t *testing.T) *restarts {
	r := &restarts{T: t, c: aLibrary(), dir: t.TempDir(), disk: t.TempDir(), open: []string{""}, began: func(int) string { return "this morning" }}
	r.starts()
	return r
}

// TestTheOldNameAfterARestart: a program has read a file, and saves it after the drive has started again. Meanwhile somebody else has given the
// file or a folder above it another name. It is the next version of that file, wherever that is now.
func TestTheOldNameAfterARestart(t *testing.T) {
	const doc, txt = "plans/work/may/Plan of May.docx", "plans/work/Notes.txt"
	for _, one := range []struct{ name, from, to, doc, txt string }{
		{"nothing", "", "", doc, txt},
		{"the document", doc, "plans/work/may/Plan for May.docx", "plans/work/may/Plan for May.docx", txt},
		{"the document goes elsewhere", doc, "plans/Plan for May.docx", "plans/Plan for May.docx", txt},
		{"the text", txt, "plans/work/New.txt", doc, "plans/work/New.txt"},
		{"the folder of the document", "plans/work/may", "plans/work/june", "plans/work/june/Plan of May.docx", txt},
		{"the folder", "plans/work", "plans/new", "plans/new/may/Plan of May.docx", "plans/new/Notes.txt"},
		{"the one above", "plans", "all", "all/work/may/Plan of May.docx", "all/work/Notes.txt"},
		{"the folder goes elsewhere", "plans/work", "archive/work", "archive/work/may/Plan of May.docx", "archive/work/Notes.txt"},
	} {
		for _, when := range []string{"before", "while it is down", "after"} {
			for _, looks := range []bool{false, true} {
				for _, saved := range []bool{false, true} {
					t.Run(fmt.Sprintf("%s, %s, looks %v, saved before %v", one.name, when, looks, saved), func(t *testing.T) {
						t.Parallel()
						synctest.Test(t, func(t *testing.T) {
							r := restarting(t)
							defer func() { finish(t, r.d) }()
							r.looks()
							readBy(t, r.d, doc, 7)
							readBy(t, r.d, txt, 8)
							time.Sleep(time.Minute)
							others := func(at string) {
								if at == when && one.from != "" {
									r.c.carry(one.from, one.to)
									time.Sleep(time.Minute)
									if looks && r.d != nil {
										r.looks()
									}
								}
							}
							save := func(text string) {
								t.Helper()
								if err := errors.Join(savesInWord(t, r.d, doc, text, 7), saves(t, r.d, txt, text, 1, 8)); err != nil {
									t.Errorf("%s: %v", text, err)
								}
								time.Sleep(time.Minute)
							}
							others("before")
							if saved {
								save("two")
							}
							for i := range 2 {
								r.ends()
								if r.d = nil; i == 0 {
									others("while it is down")
								}
								r.starts()
								if i == 0 {
									others("after")
								}
								save(fmt.Sprint("after ", i))
							}
							time.Sleep(time.Hour)
							all := r.c.texts()
							if len(all) != 2 || all[one.doc] != "after 1" || all[one.txt] != "after 1" || len(r.d.Changes()) > 0 {
								t.Errorf("the server has %q, and these wait: %+v", all, r.d.Changes())
							}
						})
					})
				}
			}
		}
	}
}

// TestSomebodyElseSavedMeanwhile: a program has read a file, somebody else saves that, and the program saves it too after the drive has started
// again. Both are there, and what the program saves next is the next version of its own copy.
func TestSomebodyElseSavedMeanwhile(t *testing.T) {
	const txt = "plans/work/Notes.txt"
	for _, when := range []string{"before", "while it is down", "after"} {
		for _, looks := range []bool{false, true} {
			for _, before := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s, looks %v, saved before too %v", when, looks, before), func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						r := restarting(t)
						defer func() { finish(t, r.d) }()
						r.looks()
						readBy(t, r.d, txt, 8)
						time.Sleep(time.Minute)
						theirs := func(at string) {
							if at == when {
								r.c.save(txt, "theirs")
								time.Sleep(time.Minute)
								if looks && r.d != nil {
									r.looks()
									// Another program has it on the screen, and that says nothing about the first one.
									readBy(t, r.d, txt, 9)
								}
							}
						}
						theirs("before")
						if before {
							if err := saves(t, r.d, txt, "mine 0", 1, 8); err != nil {
								t.Error(err)
							}
							time.Sleep(time.Minute)
						}
						last := ""
						for i := range 2 {
							r.ends()
							if r.d = nil; i == 0 {
								theirs("while it is down")
							}
							r.starts()
							if i == 0 {
								theirs("after")
							}
							last = fmt.Sprint("mine ", i+1)
							if err := saves(t, r.d, txt, last, 1, 8); err != nil {
								t.Error(err)
							}
							time.Sleep(time.Minute)
						}
						time.Sleep(time.Hour)
						all, copies := r.c.texts(), []string{}
						for p, text := range all {
							if strings.Contains(p, "(conflict") {
								copies = append(copies, text)
							}
						}
						if all[txt] != "theirs" || !slices.Equal(copies, []string{last}) || len(r.d.Changes()) > 0 {
							t.Errorf("the server has %q, and these wait: %+v", all, r.d.Changes())
						}
					})
				})
			}
		}
	}
}

// TestTheDriveCrashes: programs save, and right after that the drive crashes, before it has written down what they go by now. What went out from here
// is no version of somebody else for them. What somebody else saves after that is.
func TestTheDriveCrashes(t *testing.T) {
	const doc, txt = "plans/work/may/Plan of May.docx", "plans/work/Notes.txt"
	for _, times := range []int{1, 2, 5} {
		for _, both := range []bool{false, true} {
			for _, others := range []string{"nobody", "somebody before", "somebody after", "a new tag"} {
				t.Run(fmt.Sprintf("%d, both %v, %s", times, both, others), func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						r := restarting(t)
						defer func() { finish(t, r.d) }()
						r.looks()
						for _, program := range []int{7, 17} {
							readBy(t, r.d, doc, program)
						}
						for _, program := range []int{8, 18} {
							readBy(t, r.d, txt, program)
						}
						time.Sleep(time.Minute)
						r.d.Rest()
						if others == "somebody before" {
							// The second program has not seen that, and the first one has.
							r.c.save(doc, wordy("theirs"))
							r.c.save(txt, "theirs")
							time.Sleep(time.Minute)
							r.looks()
							readBy(t, r.d, doc, 7)
							readBy(t, r.d, txt, 8)
							r.d.Rest()
						}
						save := func(text string, word, editor int) {
							t.Helper()
							if err := errors.Join(savesInWord(t, r.d, doc, text, word), saves(t, r.d, txt, text, 1, editor)); err != nil {
								t.Errorf("%s: %v", text, err)
							}
							time.Sleep(time.Minute)
						}
						// Nobody calls Rest in between, and so the disk hears nothing of what they go by.
						for i := range times {
							save(fmt.Sprint("before ", i), 7, 8)
						}
						if others == "a new tag" {
							r.c.touch(doc)
							r.c.touch(txt)
						}
						r.breaks()
						if others == "somebody after" {
							r.c.save(doc, wordy("theirs"))
							r.c.save(txt, "theirs")
						}
						r.starts()
						time.Sleep(time.Minute)
						r.looks()
						word, editor := 7, 8
						if both {
							word, editor = 17, 18
						}
						save("after", word, editor)
						time.Sleep(time.Hour)
						all, copies := r.c.texts(), 0
						for p, text := range all {
							if strings.Contains(p, "(conflict") && text == "after" {
								copies++
							}
						}
						last, want := "after", 0
						switch {
						case others == "somebody after":
							last, want = "theirs", 2
						case others == "somebody before" && both:
							last, want = fmt.Sprint("before ", times-1), 2
						}
						if all[doc] != last || all[txt] != last || copies != want || len(all) != 2+want || len(r.d.Changes()) > 0 {
							t.Errorf("the server has %q, and these wait: %+v", all, r.d.Changes())
						}
					})
				})
			}
		}
	}
}

// TestAnotherProgramWithTheSameNumber: what the disk knows is about the program that was there then. One that has got its number since has read
// nothing, and what it saves is what a person means now.
func TestAnotherProgramWithTheSameNumber(t *testing.T) {
	const txt = "plans/work/Notes.txt"
	for _, later := range []string{"this morning", "after lunch", ""} {
		t.Run(later, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := restarting(t)
				defer func() { finish(t, r.d) }()
				r.looks()
				readBy(t, r.d, txt, 8)
				time.Sleep(time.Minute)
				r.ends()
				r.c.carry(txt, "plans/work/New.txt")
				r.began = func(int) string { return later }
				r.starts()
				time.Sleep(time.Minute)
				r.looks()
				if err := saves(t, r.d, txt, "two", 0, 8); err != nil {
					t.Error(err)
				}
				time.Sleep(time.Hour)
				want := map[bool]map[string]string{true: {"plans/work/New.txt": "two"}, false: {"plans/work/New.txt": "one", txt: "two"}}[later == "this morning"]
				all := r.c.texts()
				delete(all, "plans/work/may/Plan of May.docx")
				if fmt.Sprint(all) != fmt.Sprint(want) {
					t.Errorf("the server has %q, want %q", all, want)
				}
			})
		})
	}
}

// TestWhatWaitsIsKnownAfterARestart: two programs have the same file on the screen. One saves it while there is no network, the other reads that, and
// saves it after the drive has started again. It has seen what it writes over, and there is no copy.
func TestWhatWaitsIsKnownAfterARestart(t *testing.T) {
	const txt = "plans/work/Notes.txt"
	for _, reads := range []bool{false, true} {
		t.Run(fmt.Sprintf("reads %v", reads), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := restarting(t)
				defer func() { finish(t, r.d) }()
				r.looks()
				readBy(t, r.d, txt, 8)
				r.c.save(txt, "theirs")
				time.Sleep(time.Minute)
				r.looks()
				readBy(t, r.d, txt, 9)
				r.c.with(func() { r.c.fail = func(string, string) error { return ErrOffline } })
				if err := saves(t, r.d, txt, "from 9", 0, 9); err != nil {
					t.Error(err)
				}
				if reads {
					readBy(t, r.d, txt, 8)
				}
				time.Sleep(time.Minute)
				r.ends()
				r.starts()
				if err := saves(t, r.d, txt, "from 8", 0, 8); err != nil {
					t.Error(err)
				}
				r.c.with(func() { r.c.fail = nil })
				r.d.Awake()
				time.Sleep(time.Hour)
				all, want := r.c.texts(), 2
				if !reads {
					want = 3
				}
				if len(all) != want || reads && all[txt] != "from 8" || !reads && all[txt] != "from 9" || len(r.d.Changes()) > 0 {
					t.Errorf("the server has %q, and these wait: %+v", all, r.d.Changes())
				}
			})
		})
	}
}

// TestANewFileAndTheOldName: a program makes a file while there is no network, and it goes out after somebody else has given the folder another name.
// The program knows only the old one, also after a restart.
func TestANewFileAndTheOldName(t *testing.T) {
	const p, now = "plans/work/New.txt", "plans/2026/New.txt"
	for _, taken := range []string{"no", "before", "while it is down"} {
		for _, again := range []bool{false, true} {
			t.Run(fmt.Sprintf("taken %s, saved again %v", taken, again), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					r := restarting(t)
					defer func() { finish(t, r.d) }()
					r.looks()
					time.Sleep(time.Minute)
					r.c.with(func() { r.c.fail = func(string, string) error { return ErrOffline } })
					if err := saves(t, r.d, p, "mine 1", 0, 8); err != nil {
						t.Fatal(err)
					}
					time.Sleep(time.Minute)
					r.c.carry("plans/work", "plans/2026")
					r.c.with(func() { r.c.fail = nil })
					r.d.Awake()
					r.looks()
					time.Sleep(time.Hour)
					if again {
						if err := saves(t, r.d, p, "mine 2", 0, 8); err != nil {
							t.Errorf("before the restart: %v", err)
						}
						time.Sleep(time.Hour)
					}
					takes := func(when string) {
						if when == taken {
							r.c.with(func() { r.c.folders["plans/work"] = true })
							r.c.save(p, "theirs")
							time.Sleep(time.Hour)
							if when == "before" {
								r.looks()
							}
						}
					}
					takes("before")
					r.ends()
					takes("while it is down")
					r.starts()
					time.Sleep(time.Minute)
					r.looks()
					if err := saves(t, r.d, p, "mine 3", 0, 8); err != nil {
						t.Errorf("after the restart: %v", err)
					}
					time.Sleep(time.Hour)
					all := r.c.texts()
					if taken != "no" && all[p] != "theirs" {
						t.Errorf("the file of somebody else was written over: %q", all)
					}
					if taken == "no" && all[now] != "mine 3" {
						t.Errorf("the last one is not there: %q", all)
					}
					if !slices.Contains(slices.Collect(maps.Values(all)), "mine 3") {
						t.Errorf("the last one is nowhere: %q", all)
					}
				})
			})
		}
	}
}

// TestTwoKnowAFileByItsOldName: two folders have got the names of each other, and two programs know a file only by the old name. One of them saves it
// while there is nothing at that path. That says nothing about what the other one has read.
func TestTwoKnowAFileByItsOldName(t *testing.T) {
	const p = "plans/work/b.txt"
	for how := range ways {
		t.Run(fmt.Sprint(how), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := &restarts{T: t, c: newCabinet(), dir: t.TempDir(), disk: t.TempDir(), open: []string{"plans/work"}, began: func(int) string { return "this morning" }}
				for _, f := range []string{"plans", "plans/work", "plans/other", "archive"} {
					r.c.folders[f] = true
				}
				r.c.save(p, "the file")
				r.c.save("plans/other/b.txt", "theirs")
				r.starts()
				defer func() { finish(t, r.d) }()
				looks := func() {
					for _, f := range []string{"", "plans", "plans/work", "plans/other", "archive"} {
						_, _ = r.d.List(By(t.Context(), 9), f)
					}
				}
				looks()
				for _, program := range []int{12, 14} {
					if _, err := readsAs(t, r.d, p, program); err != nil {
						t.Fatal(err)
					}
				}
				time.Sleep(time.Minute)
				r.c.carry("plans/work", "archive/t")
				r.c.carry("plans/other", "plans/work")
				r.c.carry("archive/t", "plans/other")
				time.Sleep(20 * time.Minute)
				looks()
				time.Sleep(time.Minute)
				r.c.carry("plans/work", "plans/y")
				time.Sleep(time.Minute)
				_ = saves(t, r.d, p, "mine 12", 0, 12)
				time.Sleep(20 * time.Minute)
				looks()
				r.c.carry("plans/y", "plans/work")
				time.Sleep(20 * time.Minute)
				r.ends()
				r.starts()
				time.Sleep(time.Minute)
				looks()
				_ = saves(t, r.d, p, "mine 14", how, 14)
				time.Sleep(time.Hour)
				if all := r.c.texts(); all[p] != "theirs" {
					t.Errorf("the file of somebody else was written over: %q", all)
				}
			})
		})
	}
}

// TestWhatOneHasOnItsScreenIsGone: two programs have read a file by the first name of its folder, which has another one now. The folder goes to where
// nothing can be saved, one of them saves, and when the folder is back, that goes out. The other one still has the version before it, and knows only the
// first name. That is so after a restart too, and by then the folder can be gone again, and the first name belong to others.
func TestWhatOneHasOnItsScreenIsGone(t *testing.T) {
	const p, now = "plans/work/b.txt", "plans/2026/b.txt"
	for how := range ways {
		t.Run(fmt.Sprint(how), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := &restarts{T: t, c: newCabinet(), dir: t.TempDir(), disk: t.TempDir(), open: []string{"plans/work"}, began: func(int) string { return "this morning" }}
				for _, f := range []string{"plans", "plans/work", "archive"} {
					r.c.folders[f] = true
				}
				r.c.save(p, "of May")
				r.starts()
				defer func() { finish(t, r.d) }()
				looks := func(minutes int) {
					for range minutes {
						for _, f := range []string{"", "plans", "archive"} {
							_, _ = r.d.List(By(t.Context(), 9), f)
						}
						r.d.Rest()
						time.Sleep(time.Minute)
					}
				}
				looks(1)
				for _, program := range []int{7, 8} {
					if _, err := readsAs(t, r.d, p, program); err != nil {
						t.Fatal(err)
					}
				}
				r.c.carry("plans/work", "plans/2026")
				looks(20)
				r.ends()
				r.c.carry("plans/2026", "archive/work")
				r.starts()
				looks(1)
				if err := saves(t, r.d, p, "of 7", 0, 7); err != nil {
					t.Fatal(err)
				}
				looks(20)
				r.c.carry("archive/work", "plans/2026")
				time.Sleep(time.Second)
				// This one finds it before the drive knows that it is the folder of the others.
				if _, err := readsAs(t, r.d, now, 10); err != nil {
					t.Fatal(err)
				}
				looks(60)
				r.ends()
				r.c.carry("plans/2026", "archive/work")
				r.c.with(func() { r.c.folders["plans/work"] = true })
				r.c.save(p, "of others")
				r.starts()
				looks(1)
				if err := saves(t, r.d, p, "of 8", how, 8); err != nil {
					t.Errorf("after the restart: %v", err)
				}
				looks(60)
				all := r.c.texts()
				texts := slices.Collect(maps.Values(all))
				if all[p] != "of others" || !slices.Contains(texts, "of 7") || !slices.Contains(texts, "of 8") {
					t.Errorf("the server has %q", all)
				}
			})
		})
	}
}

// readsAs is readBy for a system that says from the beginning who asks.
func readsAs(t *testing.T, d *Drive, p string, program int) (string, error) {
	ctx := By(t.Context(), program)
	f, err := d.Open(ctx, p)
	if err != nil {
		return "", err
	}
	defer f.Done()
	buf := make([]byte, 4096)
	n, err := f.By(program).Shared().ReadAt(ctx, buf, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return string(buf[:n]), nil
}

package drive

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// played is a drive with a program that saves a file, and what a person heard of that.
type played struct {
	*testing.T
	c     *cabinet
	d     *Drive
	brake *counter
	mu    sync.Mutex
	heard []Trouble
}

const (
	saver   = 7
	another = 8
)

func play(t *testing.T, dir string) *played {
	p := &played{T: t, c: newCabinet()}
	p.start(dir)
	return p
}

func (p *played) start(dir string) {
	p.d, p.brake = benchFor(p.T, p.c, dir, func(t Trouble) {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.heard = append(p.heard, t)
	})
	// Without an answer from the server there is nothing to look at.
	_, _ = p.d.List(p.Context(), "open")
}

func (p *played) by(program int) context.Context { return By(p.Context(), program) }

// writes makes a new file, and closes it.
func (p *played) writes(program int, at, data string) {
	p.Helper()
	f, err := p.d.Create(p.by(program), at, true)
	if err != nil {
		p.Fatalf("%s: %v", at, err)
	}
	put(p.T, f, data)
	shut(p.T, f)
}

func (p *played) removes(program int, at string) {
	p.Helper()
	if err := p.d.Remove(p.by(program), at, nil); err != nil {
		p.Fatalf("deleting %s: %v", at, err)
	}
}

func (p *played) renames(program int, from, to string) {
	p.Helper()
	if err := p.d.Rename(p.by(program), from, to, true); err != nil {
		p.Fatalf("%s to %s: %v", from, to, err)
	}
}

// plan expects the file to be the one with the first number, in its so-manieth version, with the one before that in its history.
func (p *played) plan(at, data string, older ...string) {
	p.Helper()
	p.c.mu.Lock()
	defer p.c.mu.Unlock()
	f := p.c.files[at]
	if f == nil {
		p.Fatalf("%s is not on the server", at)
	}
	expect(p.T, at, string(f.data), data)
	expect(p.T, "the number of "+at, f.id, 1)
	expect(p.T, "the versions before", f.older, older)
}

func TestProgramsThatDeleteToSave(t *testing.T) {
	const old, fresh = "the old plan", "the new plan"
	for _, one := range []struct {
		name string
		do   func(p *played)
		// server is what is there afterwards, bin what is in the recycle bin, and heard what a person is told.
		server, bin, heard []string
	}{
		{"zip: a new file, and its name goes to the old one", func(p *played) {
			p.writes(saver, "open/ziA1b2C3", fresh)
			p.removes(saver, "open/Plan.txt")
			expect(p.T, "in between", p.d.names(p.T, "open"), []string{"ziA1b2C3"})
			p.renames(saver, "open/ziA1b2C3", "open/Plan.txt")
			time.Sleep(time.Minute)
			p.plan("open/Plan.txt", fresh, old)
		}, []string{"Plan.txt"}, nil, nil},
		{"a temporary name, and nobody knows who deletes", func(p *played) {
			p.writes(0, "open/A1B2C3D4.tmp", fresh)
			p.removes(0, "open/Plan.txt")
			p.renames(0, "open/A1B2C3D4.tmp", "open/Plan.txt")
			time.Sleep(time.Minute)
			p.plan("open/Plan.txt", fresh, old)
		}, []string{"Plan.txt"}, nil, nil},
		{"the name in other letters", func(p *played) {
			p.writes(saver, "open/x.tmp", fresh)
			p.removes(saver, "open/Plan.txt")
			p.renames(saver, "open/x.tmp", "open/PLAN.TXT")
			time.Sleep(time.Minute)
			p.plan("open/Plan.txt", fresh, old)
		}, []string{"Plan.txt"}, nil, nil},
		{"the new one stays a file of its own", func(p *played) {
			p.writes(saver, "open/Other.txt", "other")
			p.removes(saver, "open/Plan.txt")
			time.Sleep(time.Minute)
		}, []string{"Other.txt"}, []string{"open/Plan.txt: " + old}, nil},
		{"the new one gets another name", func(p *played) {
			p.writes(saver, "open/x.tmp", "other")
			p.removes(saver, "open/Plan.txt")
			p.renames(saver, "open/x.tmp", "open/Other.txt")
			time.Sleep(time.Minute)
		}, []string{"Other.txt"}, []string{"open/Plan.txt: " + old}, nil},
		{"the new one is deleted too", func(p *played) {
			p.writes(saver, "open/x.tmp", "other")
			p.removes(saver, "open/Plan.txt")
			p.removes(saver, "open/x.tmp")
			time.Sleep(10 * time.Second)
		}, nil, []string{"open/Plan.txt: " + old}, nil},
		{"the new one takes the place of a third", func(p *played) {
			p.c.save("open/Third.txt", "third")
			looks(p.T, p.d)
			time.Sleep(justNow)
			p.writes(saver, "open/x.tmp", "other")
			p.removes(saver, "open/Plan.txt")
			p.renames(saver, "open/x.tmp", "open/Third.txt")
			time.Sleep(time.Minute)
			expect(p.T, "the third", p.c.has("open/Third.txt"), "other")
		}, []string{"Third.txt"}, []string{"open/Plan.txt: " + old}, nil},
		{"the program ends before it is done", func(p *played) {
			p.writes(saver, "open/x.tmp", fresh)
			p.removes(saver, "open/Plan.txt")
			time.Sleep(50 * time.Second)
			expect(p.T, "in between", p.d.names(p.T, "open"), []string{"x.tmp"})
			time.Sleep(11 * time.Second)
			expect(p.T, "after a minute", p.d.names(p.T, "open"), []string{"Plan.txt", "x.tmp"})
			expect(p.T, "what is in it", p.d.has(p.T, "open/Plan.txt"), old)
		}, []string{"Plan.txt"}, nil, []string{"open/Plan.txt: the program did not finish saving"}},
		{"it cannot give it the name", func(p *played) {
			p.c.with(func() { p.c.slow = 10 * time.Second })
			p.writes(saver, "open/Other.txt", fresh)
			p.removes(saver, "open/Plan.txt")
			// It is on its way under its own name, and the program does not wait for that.
			time.Sleep(5 * time.Second)
			ctx, stop := context.WithTimeout(p.by(saver), time.Second)
			defer stop()
			if err := p.d.Rename(ctx, "open/Other.txt", "open/Plan.txt", true); err == nil {
				p.Error("it could")
			}
			expect(p.T, "at once", p.d.names(p.T, "open"), []string{"Other.txt", "Plan.txt"})
			time.Sleep(time.Minute)
		}, []string{"Other.txt", "Plan.txt"}, nil, []string{"open/Plan.txt: "}},
		{"deleting is turned off meanwhile", func(p *played) {
			p.writes(saver, "open/Other.txt", "other")
			p.removes(saver, "open/Plan.txt")
			p.d.AllowDeleting(nil)
			time.Sleep(time.Minute)
		}, []string{"Other.txt", "Plan.txt"}, nil, []string{"open/Plan.txt: "}},
		{"the new one is large", func(p *played) {
			p.c.with(func() { p.c.slow = 3 * time.Minute })
			p.writes(saver, "open/Large.txt", "large")
			p.removes(saver, "open/Plan.txt")
			time.Sleep(2 * time.Minute)
			expect(p.T, "while it is on its way", p.d.names(p.T, "open"), []string{"Large.txt"})
			expect(p.T, "requests by then", len(p.c.requests()), 0)
			time.Sleep(10 * time.Minute)
		}, []string{"Large.txt"}, []string{"open/Plan.txt: " + old}, nil},
		{"the new one is refused", func(p *played) {
			p.c.with(func() {
				p.c.fail = func(what, _ string) error {
					if what == "put" {
						return ErrFull
					}
					return nil
				}
			})
			p.writes(saver, "open/Other.txt", "other")
			p.removes(saver, "open/Plan.txt")
			time.Sleep(2 * time.Minute)
		}, []string{"Plan.txt"}, nil, []string{"open/Other.txt: ", "open/Plan.txt: the program did not finish saving"}},
		{"somebody saves the old one meanwhile", func(p *played) {
			p.writes(saver, "open/Other.txt", "other")
			p.removes(saver, "open/Plan.txt")
			p.c.save("open/Plan.txt", "of a colleague")
			time.Sleep(time.Minute)
			expect(p.T, "the server", p.c.has("open/Plan.txt"), "of a colleague")
		}, []string{"Other.txt", "Plan.txt"}, nil, []string{"open/Plan.txt: it is in use"}},
		{"what another program wrote", func(p *played) {
			p.writes(another, "open/x.tmp", "other")
			p.removes(saver, "open/Plan.txt")
			expect(p.T, "the bin, at once", p.c.thrown(), []string{"open/Plan.txt: " + old})
		}, nil, []string{"open/Plan.txt: " + old}, nil},
		{"the lock of LibreOffice", func(p *played) {
			p.writes(0, "open/.~lock.Letter.odt#", "minji")
			p.removes(0, "open/Plan.txt")
			expect(p.T, "the bin, at once", p.c.thrown(), []string{"open/Plan.txt: " + old})
		}, nil, []string{"open/Plan.txt: " + old}, nil},
		{"a person deletes something while a program saves by itself", func(p *played) {
			p.writes(0, "open/~WRL0001.tmp", "autosaved")
			time.Sleep(10 * time.Second)
			p.removes(0, "open/Plan.txt")
			expect(p.T, "the bin, at once", p.c.thrown(), []string{"open/Plan.txt: " + old})
		}, nil, []string{"open/Plan.txt: " + old}, nil},
		{"mv from another disk: it is deleted and written anew", func(p *played) {
			p.removes(saver, "open/Plan.txt")
			p.writes(saver, "open/Plan.txt", fresh)
			time.Sleep(time.Minute)
			p.plan("open/Plan.txt", fresh, old)
			expect(p.T, "the brake", p.brake.count(), 0)
		}, []string{"Plan.txt"}, nil, nil},
		{"it is deleted, written under another name, and gets its own", func(p *played) {
			p.removes(saver, "open/Plan.txt")
			p.writes(saver, "open/x.tmp", fresh)
			p.renames(saver, "open/x.tmp", "open/Plan.txt")
			time.Sleep(time.Minute)
			p.plan("open/Plan.txt", fresh, old)
		}, []string{"Plan.txt"}, nil, nil},
		{"another program writes it anew", func(p *played) {
			p.removes(saver, "open/Plan.txt")
			p.writes(another, "open/Plan.txt", fresh)
			time.Sleep(time.Minute)
			expect(p.T, "the server", p.c.has("open/Plan.txt"), fresh)
		}, []string{"Plan.txt"}, []string{"open/Plan.txt: " + old}, nil},
		{"nobody knows who writes it anew", func(p *played) {
			p.removes(0, "open/Plan.txt")
			p.writes(0, "open/Plan.txt", fresh)
			time.Sleep(time.Minute)
			expect(p.T, "the server", p.c.has("open/Plan.txt"), fresh)
		}, []string{"Plan.txt"}, []string{"open/Plan.txt: " + old}, nil},
		{"it is written anew much later", func(p *played) {
			p.removes(saver, "open/Plan.txt")
			time.Sleep(2 * time.Minute)
			p.writes(saver, "open/Plan.txt", fresh)
			time.Sleep(time.Minute)
			expect(p.T, "the server", p.c.has("open/Plan.txt"), fresh)
		}, []string{"Plan.txt"}, []string{"open/Plan.txt: " + old}, nil},
		{"it is written anew, and deleted again", func(p *played) {
			p.removes(saver, "open/Plan.txt")
			p.writes(saver, "open/Plan.txt", fresh)
			p.removes(saver, "open/Plan.txt")
			time.Sleep(time.Minute)
		}, nil, []string{"open/Plan.txt: " + old}, nil},
		{"somebody took the name in between", func(p *played) {
			p.removes(saver, "open/Plan.txt")
			p.writes(saver, "open/Plan.txt", fresh)
			p.c.save("open/Plan.txt", "of a colleague")
			time.Sleep(time.Minute)
			expect(p.T, "the server", p.c.has("open/Plan.txt"), "of a colleague")
			all := p.c.names()
			if len(all) != 2 || p.c.has("open/"+all[0]) != fresh {
				p.Errorf("on the server: %q", all)
			}
			p.c.remove("open/" + all[0])
		}, []string{"Plan.txt"}, []string{"open/Plan.txt: " + old}, []string{"open/Plan.txt: "}},
		{"somebody has emptied the bin", func(p *played) {
			p.removes(saver, "open/Plan.txt")
			p.c.with(func() { p.c.bin[0].number = "" })
			p.writes(saver, "open/Plan.txt", fresh)
			time.Sleep(time.Minute)
			expect(p.T, "the server", p.c.has("open/Plan.txt"), fresh)
		}, []string{"Plan.txt"}, []string{"open/Plan.txt: " + old}, nil},
		{"the answer to that gets lost", func(p *played) {
			p.removes(saver, "open/Plan.txt")
			p.c.with(func() { p.c.lose = func(what, _ string) bool { return what == "restore" } })
			p.writes(saver, "open/Plan.txt", fresh)
			time.Sleep(time.Minute)
			p.plan("open/Plan.txt", fresh, old)
		}, []string{"Plan.txt"}, nil, nil},
		{"the answer to that gets lost, and somebody saves what came back", func(p *played) {
			p.removes(saver, "open/Plan.txt")
			p.c.with(func() {
				p.c.lose = func(what, _ string) bool { return what == "restore" }
				// The look that follows gets no answer either, and so nobody here knows yet that it is back.
				p.c.fail = func(what, _ string) error {
					if what == "stat" && p.c.bin[0].back {
						return ErrOffline
					}
					return nil
				}
			})
			p.writes(saver, "open/Plan.txt", fresh)
			time.Sleep(3 * time.Second)
			expect(p.T, "what came back", p.c.has("open/Plan.txt"), old)
			p.c.save("open/Plan.txt", "of a colleague")
			p.c.with(func() { p.c.fail = nil })
			time.Sleep(10 * time.Minute)
			expect(p.T, "the server", p.c.has("open/Plan.txt"), "of a colleague")
			all := p.c.names()
			if len(all) != 2 || p.c.has("open/"+all[0]) != fresh {
				p.Errorf("on the server: %q", all)
			}
			p.c.remove("open/" + all[0])
		}, []string{"Plan.txt"}, nil, []string{"open/Plan.txt: "}},
		{"the answer to that gets lost, and it gets another tag", func(p *played) {
			p.removes(saver, "open/Plan.txt")
			p.c.with(func() {
				p.c.fail = func(what, _ string) error {
					if what == "stat" && p.c.bin[0].back {
						return ErrOffline
					}
					return nil
				}
			})
			p.writes(saver, "open/Plan.txt", fresh)
			time.Sleep(3 * time.Second)
			p.c.touch("open/Plan.txt")
			p.c.with(func() { p.c.fail = nil })
			time.Sleep(10 * time.Minute)
			p.plan("open/Plan.txt", fresh, old)
		}, []string{"Plan.txt"}, nil, nil},
		{"the network is away for a while", func(p *played) {
			p.removes(saver, "open/Plan.txt")
			p.c.with(func() { p.c.fail = func(string, string) error { return ErrOffline } })
			p.writes(saver, "open/Plan.txt", fresh)
			time.Sleep(time.Hour)
			p.c.with(func() { p.c.fail = nil })
			time.Sleep(10 * time.Minute)
			p.plan("open/Plan.txt", fresh, old)
		}, []string{"Plan.txt"}, nil, nil},
	} {
		t.Run(one.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := play(t, t.TempDir())
				one.do(p)
				expect(t, "the server", p.c.names(), one.server)
				expect(t, "the bin", p.c.thrown(), one.bin)
				var heard []string
				p.mu.Lock()
				for i, h := range p.heard {
					line := h.Path + ": " + h.Stays
					if i < len(one.heard) && strings.HasPrefix(line, one.heard[i]) {
						line = one.heard[i]
					}
					heard = append(heard, line)
				}
				p.mu.Unlock()
				expect(t, "what a person hears", heard, one.heard)
				o := p.d.out.Load()
				o.mu.Lock()
				expect(t, "files that still wait", len(o.aways), 0)
				o.mu.Unlock()
				finish(t, p.d)
			})
		})
	}
}

// TestOneNewFileAndManyDeleted is a script that writes a list and then deletes ten files.
func TestOneNewFileAndManyDeleted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := play(t, t.TempDir())
		for i := range 10 {
			p.c.save(fmt.Sprintf("open/%d.txt", i), "x")
		}
		looks(t, p.d)
		p.writes(saver, "open/list.txt", "ten files")
		for i := range 10 {
			p.removes(saver, fmt.Sprintf("open/%d.txt", i))
		}
		expect(t, "the folder", p.d.names(t, "open"), []string{"Plan.txt", "list.txt"})
		time.Sleep(time.Minute)
		expect(t, "the server", p.c.names(), []string{"Plan.txt", "list.txt"})
		expect(t, "the brake", p.brake.count(), 10)
		finish(t, p.d)
	})
}

// TestWrittenAnewBeforeARestart ends the drive between the new file and the moment at which it goes out.
func TestWrittenAnewBeforeARestart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		p := play(t, dir)
		p.removes(saver, "open/Plan.txt")
		p.writes(saver, "open/Plan.txt", "the new plan")
		if err := p.d.Allow(nil, "", t.Logf); err != nil {
			t.Fatal(err)
		}
		c := p.c
		p = &played{T: t, c: c}
		p.start(dir)
		time.Sleep(time.Minute)
		p.plan("open/Plan.txt", "the new plan", "the old plan")
		expect(t, "what was named again", c.threw, map[string]string{"bin0": "open/Plan.txt"})
		finish(t, p.d)
	})
}

// TestRestartWhileAFileWaits ends the drive before it is clear what a program was about. Then nothing is deleted.
func TestRestartWhileAFileWaits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		p := play(t, dir)
		p.writes(saver, "open/x.tmp", "the new plan")
		p.removes(saver, "open/Plan.txt")
		finish(t, p.d)
		p2 := &played{T: t, c: p.c}
		p2.start(dir)
		time.Sleep(time.Hour)
		expect(t, "the server", p.c.names(), []string{"Plan.txt"})
		expect(t, "requests", len(p.c.requests()), 0)
		expect(t, "the folder", p2.d.names(t, "open"), []string{"Plan.txt", "x.tmp"})
		finish(t, p2.d)
	})
}

// TestFoldersInThePlaceOfAFile wants a folder with the name of a file that waits.
func TestFoldersInThePlaceOfAFile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := play(t, t.TempDir())
		p.writes(saver, "open/x.tmp", "the new plan")
		p.removes(saver, "open/Plan.txt")
		if _, err := p.d.Mkdir(p.by(saver), "open/plan.txt"); !errors.Is(err, ErrBusy) {
			t.Errorf("a folder there: %v", err)
		}
		finish(t, p.d)
	})
}

// TestDeletedRightBeforeTheEnd has a program save a new file and delete an old one, and somebody takes the drive down then. The deletion
// waits for the new file, and the end waits for both.
func TestDeletedRightBeforeTheEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := play(t, t.TempDir())
		p.c.with(func() {
			p.c.slow = 600 * time.Millisecond
			p.c.store("open/old.txt", []byte("old"))
		})
		looks(t, p.d)
		p.writes(saver, "open/new.txt", "new")
		if err := p.d.Remove(p.by(saver), "open/old.txt", nil); err != nil {
			t.Fatal(err)
		}
		var said []string
		p.d.out.Load().tell = func(format string, args ...any) { said = append(said, fmt.Sprintf(format, args...)) }
		if p.d.Keep(); len(said) != 1 || !strings.HasPrefix(said[0], "open/old.txt can still be on SharePoint") {
			t.Errorf("an end at this moment says %q", said)
		}
		ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
		defer stop()
		left := p.d.Settle(ctx)
		if p.d.Keep(); len(said) != 2 || !strings.HasSuffix(said[1], "was deleted") {
			t.Errorf("an end after that says %q", said)
		}
		if old, new := p.c.has("open/old.txt"), p.c.has("open/new.txt"); left > 0 || old != "nothing" || new == "nothing" {
			t.Errorf("%d are left, and the server has %q for the old one and %q for the new one", left, old, new)
		}
		stops(t, p.d)
	})
}

// TestRenamedAfterItWasSent saves a file, waits until the server has it, and gives it or its folder another name. Then the drive goes down.
// Nothing waits any more, and so the next start leaves alone what somebody else has done to the file meanwhile.
func TestRenamedAfterItWasSent(t *testing.T) {
	for _, folder := range []bool{false, true} {
		for _, other := range []string{"nothing", "saves", "deletes"} {
			synctest.Test(t, func(t *testing.T) {
				dir := t.TempDir()
				p := play(t, dir)
				p.d.AllowDeleting([]string{"open"})
				p.c.with(func() { p.c.folders["open/in"] = true })
				looks(t, p.d)
				p.writes(saver, "open/in/A.txt", "mine")
				time.Sleep(time.Minute)
				from, to, at := "open/in/A.txt", "open/in/B.txt", "open/in/B.txt"
				if folder {
					from, to, at = "open/in", "open/out", "open/out/A.txt"
				}
				if err := p.d.Rename(p.by(saver), from, to, false); err != nil {
					t.Fatal(err)
				}
				time.Sleep(20 * time.Second)
				stops(t, p.d)
				if left, err := Unsent(dir, []string{"open"}); err != nil || len(left) != 0 {
					t.Errorf("%+v waits: %v", left, err)
				}
				want := "mine"
				switch other {
				case "saves":
					want = "theirs"
					p.c.save(at, want)
				case "deletes":
					want = "nothing"
					p.c.remove(at)
				}
				q := &played{T: t, c: p.c}
				q.start(dir)
				time.Sleep(time.Hour)
				if got := p.c.has(at); got != want || len(q.heard) != 0 {
					t.Errorf("somebody else %s: the server has %q, and a person heard %+v", other, got, q.heard)
				}
				finish(t, q.d)
			})
		}
	}
}

// TestPutBackOverTheNextOne has a program put a file aside and write the next version, and a person take the old one back. The server has to
// get it again, also if the drive ends right after that.
func TestPutBackOverTheNextOne(t *testing.T) {
	for _, after := range []time.Duration{0, 3 * time.Second, 30 * time.Second} {
		for _, mine := range []bool{false, true} {
			for _, ends := range []bool{false, true} {
				t.Run(fmt.Sprintf("after %v, saved here %v, ends %v", after, mine, ends), func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						dir := t.TempDir()
						p, want := play(t, dir), "the old plan"
						p.c.with(func() { p.c.slow = 5 * time.Second })
						p.c.save("open/Plan.txt", want)
						looks(t, p.d)
						if mine {
							want = "mine"
							if err := saves(t, p.d, "open/Plan.txt", want, 0, saver); err != nil {
								t.Fatal(err)
							}
							time.Sleep(time.Minute)
							expect(t, "at first", p.c.has("open/Plan.txt"), want)
						}
						p.renames(saver, "open/Plan.txt", "open/Plan.txt~")
						p.writes(saver, "open/Plan.txt", "a mistake")
						time.Sleep(after)
						err := p.d.Rename(p.by(saver), "open/Plan.txt~", "open/Plan.txt", true)
						if errors.Is(err, ErrChanged) && !mine && after > 20*time.Second {
							// Nobody here has ever read the old one, and the server has the new one by now. Whoever asked hears that.
							stops(t, p.d)
							return
						}
						if err != nil {
							t.Fatal(err)
						}
						expect(t, "here", p.d.has(t, "open/Plan.txt"), want)
						if ends {
							stops(t, p.d)
							p = &played{T: t, c: p.c}
							p.start(dir)
						}
						time.Sleep(20 * time.Minute)
						p.d.Rest()
						expect(t, "the server", p.c.has("open/Plan.txt"), want)
						stops(t, p.d)
					})
				})
			}
		}
	}
}

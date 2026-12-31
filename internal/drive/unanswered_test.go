package drive

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// TestOnlyAFileGetsNoAnswer saves a file where something on the way to the server stops uploads. Each small question after that gets an
// answer, and so the server seems to be back every time. A person hears of it once, and the file does not go out four times a minute.
func TestOnlyAFileGetsNoAnswer(t *testing.T) {
	for _, one := range []struct {
		name string
		// what gets no answer, or "" for all.
		what           string
		notices, tries int
		// after is how long the file may take once there are answers again.
		after time.Duration
	}{
		{"uploads", "put", 1, 6*24 + 130, 11 * time.Minute},
		{"everything", "", 0, 1 << 30, 10 * time.Second},
	} {
		t.Run(one.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p, puts := play(t, t.TempDir()), 0
				p.c.with(func() {
					p.c.fail = func(what, _ string) error {
						if what == "put" {
							puts++
						}
						if one.what == "" || what == one.what {
							return ErrOffline
						}
						return nil
					}
				})
				began := time.Now()
				if err := saves(t, p.d, "open/Mine.txt", "mine", 0, saver); err != nil {
					t.Fatal(err)
				}
				for last := 0; time.Since(began) < 24*time.Hour; {
					time.Sleep(15 * time.Second)
					p.d.Rest()
					now := 0
					p.c.with(func() { now = puts })
					if one.what != "" && now > last {
						// No answer, and then one to the next small question: the service says that the server is there again.
						p.d.Awake()
					}
					last = now
				}
				p.mu.Lock()
				if len(p.heard) != one.notices || one.notices > 0 && !strings.Contains(p.heard[0].Why, "to this file") {
					t.Errorf("a person heard %+v", p.heard)
				}
				p.mu.Unlock()
				p.c.with(func() {
					if puts > one.tries {
						t.Errorf("it went out %d times in a day", puts)
					}
					p.c.fail = nil
				})
				if left := p.d.Changes(); len(left) != 1 || left[0].Why == "" || left[0].State != Waiting {
					t.Errorf("the status has %+v", left)
				}
				p.d.Awake()
				time.Sleep(one.after)
				if got := p.c.has("open/Mine.txt"); got != "mine" {
					t.Errorf("the server has %q %v after there are answers again", got, one.after)
				}
				stops(t, p.d)
			})
		})
	}
}

// TestUploadsAreFreeAgain stops all uploads on the way for a while, and only those. After that the first small file goes out before long, and the
// others right behind it, also a large one that would have its turn much later.
func TestUploadsAreFreeAgain(t *testing.T) {
	for _, one := range []struct{ stopped, within time.Duration }{
		{5 * time.Minute, 70 * time.Second}, {20 * time.Minute, 3 * time.Minute}, {time.Hour, 7 * time.Minute}, {5 * time.Hour, 11 * time.Minute},
	} {
		t.Run(one.stopped.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p, large := play(t, t.TempDir()), strings.Repeat("x", 2*little)
				p.c.with(func() {
					p.c.fail = func(what, _ string) error {
						if what == "put" {
							return ErrOffline
						}
						return nil
					}
				})
				all := map[string]string{"open/film.mp4": large}
				if err := saves(t, p.d, "open/film.mp4", large, 0, saver); err != nil {
					t.Fatal(err)
				}
				for i := range 5 {
					time.Sleep(30 * time.Second)
					name, text := fmt.Sprintf("open/%d.txt", i), fmt.Sprint("text ", i)
					if all[name] = text; saves(t, p.d, name, text, 0, saver) != nil {
						t.Fatal(name)
					}
				}
				time.Sleep(one.stopped)
				free := time.Now()
				p.c.with(func() { p.c.fail = nil })
				for len(p.d.Changes()) > 0 && time.Since(free) < time.Hour {
					time.Sleep(time.Second)
				}
				if took := time.Since(free); took > one.within {
					t.Errorf("it took %v until all was there", took)
				}
				for name, text := range all {
					if p.c.has(name) != text {
						t.Errorf("the server has something else as %s", name)
					}
				}
				stops(t, p.d)
			})
		})
	}
}

// TestOnlyOneFileIsStopped stops one large file on the way for what is in it, while others go out all the time. Each of them says nothing new about that
// one, and it is not sent for nothing again and again.
func TestOnlyOneFileIsStopped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, tries := play(t, t.TempDir()), 0
		p.c.with(func() {
			p.c.fail = func(what, at string) error {
				if what == "put" && at == "open/film.mp4" {
					tries++
					return ErrOffline
				}
				return nil
			}
		})
		if err := saves(t, p.d, "open/film.mp4", strings.Repeat("x", 2*little), 0, saver); err != nil {
			t.Fatal(err)
		}
		for i := range 600 {
			if err := saves(t, p.d, "open/Mine.txt", fmt.Sprint("text ", i), 0, saver); err != nil {
				t.Fatal(err)
			}
			time.Sleep(time.Minute)
		}
		p.c.with(func() {
			if tries > 85 {
				t.Errorf("it went out %d times in ten hours", tries)
			}
			p.c.fail = nil
		})
		p.mu.Lock()
		if len(p.heard) != 1 {
			t.Errorf("a person heard %+v", p.heard)
		}
		p.mu.Unlock()
		time.Sleep(11 * time.Minute)
		if left := p.d.Changes(); len(left) > 0 {
			t.Errorf("these still wait: %+v", left)
		}
		stops(t, p.d)
	})
}

// flaky is a server to which a large file goes in pieces, over a connection that breaks off after some of them.
type flaky struct {
	*cabinet
	// pieces is how many the file has, and each how many arrive with one try.
	pieces int64
	each   int
	tries  int
}

func (c *flaky) Put(ctx context.Context, p string, content io.ReaderAt, size int64, base string, part *Part, keep func()) (string, error) {
	c.tries++
	if part.ID == "" {
		// The upload has a number from now on, but nothing of the file is there.
		part.ID = "1"
		keep()
	}
	for range c.each {
		if part.Sent >= c.pieces {
			return c.cabinet.Put(ctx, p, content, size, base, part, keep)
		}
		time.Sleep(20 * time.Second)
		part.Sent++
		keep()
	}
	time.Sleep(10 * time.Second)
	return "", ErrOffline
}

// TestALargeFileOnABadConnection sends a file that gets further with each try. That is no proxy which stops it, and it goes on at once. If no
// piece ever arrives, a person hears of it.
func TestALargeFileOnABadConnection(t *testing.T) {
	for _, one := range []struct {
		each, notices int
		long          time.Duration
	}{{2, 0, 4 * time.Hour}, {0, 1, 24 * time.Hour}} {
		t.Run(fmt.Sprint(one.each, " pieces with each try"), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, heard := &flaky{cabinet: newCabinet(), pieces: 128, each: one.each}, []Trouble(nil)
				d := New(c, NewMemory(1<<20), nil, "x")
				d.Trouble = func(t Trouble) { heard = append(heard, t) }
				if err := d.Allow([]string{"open"}, t.TempDir(), func(string, ...any) {}); err != nil {
					t.Fatal(err)
				}
				looks(t, d)
				d.make(t, "open/film.mp4", strings.Repeat("x", 1000))
				for began := time.Now(); c.has("open/film.mp4") == "nothing" && time.Since(began) < one.long; {
					time.Sleep(15 * time.Second)
					d.Rest()
				}
				if there := c.has("open/film.mp4") != "nothing"; there != (one.each > 0) || len(heard) != one.notices {
					t.Errorf("it is there: %v, after %d tries, and a person heard %+v", there, c.tries, heard)
				}
				if one.each == 0 && c.tries > 200 {
					t.Errorf("it went out %d times in a day for nothing", c.tries)
				}
				stops(t, d)
			})
		})
	}
}

// TestWhyAFileWaits has the server give no answer. What a person reads about the file is one short line, without the address and what the
// system said about the connection.
func TestWhyAFileWaits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := play(t, t.TempDir())
		p.c.with(func() {
			p.c.fail = func(what, _ string) error {
				if what == "put" {
					return errors.Join(ErrOffline, errors.New(`Put "https://contoso.sharepoint.com/new.txt": dial tcp: connection refused`))
				}
				return nil
			}
		})
		p.writes(1, "open/new.txt", "new")
		time.Sleep(10 * time.Second)
		all := p.d.Changes()
		if len(all) != 1 || all[0].Why != ErrOffline.Error() {
			t.Errorf("%+v", all)
		}
		p.c.with(func() { p.c.fail = nil })
		time.Sleep(10 * time.Minute)
		finish(t, p.d)
	})
}

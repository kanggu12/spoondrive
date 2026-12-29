package drive

import (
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
		{"uploads", "put", 1, 6*24 + 100, 11 * time.Minute},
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

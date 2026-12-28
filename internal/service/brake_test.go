package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kanggu12/spoondrive/internal/config"
	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/place"
)

// clock is a time that a test moves.
type clock struct{ at time.Time }

func (c *clock) now() time.Time { return c.at }

// newClock begins at a time without a part that only this process knows, as after a restart.
func newClock() *clock { return &clock{time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)} }

// takes deletes n times and returns how often that was let through.
func takes(b *brake, n int) (through int) {
	for range n {
		if b.take("Finance/Documents/Plans/x.txt") == nil {
			through++
		}
	}
	return through
}

func TestTheHundredAndFirst(t *testing.T) {
	c, told := newClock(), 0
	b := newBrake(filepath.Join(t.TempDir(), "deleted.json"), c.now, func(string) error { told++; return nil })
	for i := range 100 {
		if err := b.take(""); err != nil || told != 0 {
			t.Fatalf("the %dth: %v, told %d times", i+1, err, told)
		}
		c.at = c.at.Add(5 * time.Second)
	}
	for range 3 {
		if err := b.take(""); !errors.Is(err, drive.ErrBraked) || told != 1 {
			t.Errorf("%v, told %d times", err, told)
		}
	}
	// Time alone does not let go of it.
	c.at = c.at.Add(24 * time.Hour)
	if err := b.take(""); !errors.Is(err, drive.ErrBraked) || told != 1 {
		t.Errorf("the next day: %v, told %d times", err, told)
	}
	b.release()
	if n := takes(b, 101); n != 100 || told != 2 {
		t.Errorf("after a person said so %d, told %d times", n, told)
	}
}

func TestSlowlyThereIsNoEnd(t *testing.T) {
	c := newClock()
	b := newBrake(filepath.Join(t.TempDir(), "deleted.json"), c.now, func(string) error { t.Error("it stops"); return nil })
	for i := range 500 {
		if err := b.take(""); err != nil {
			t.Fatalf("the %dth: %v", i+1, err)
		}
		// A hundred of them take ten minutes exactly.
		c.at = c.at.Add(6 * time.Second)
	}
	if len(b.at) > 100 {
		t.Errorf("%d times are kept", len(b.at))
	}
}

func TestTheCountGoesOnAfterARestart(t *testing.T) {
	c, told := newClock(), 0
	path := filepath.Join(t.TempDir(), "deleted.json")
	again := func() *brake { return newBrake(path, c.now, func(string) error { told++; return nil }) }
	if n := takes(again(), 60); n != 60 {
		t.Fatal(n)
	}
	c.at = c.at.Add(5 * time.Minute)
	if n := takes(again(), 50); n != 40 || told != 1 {
		t.Errorf("%d after a restart, told %d times", n, told)
	}
	// The first sixty are over, and the settings say whether it is off.
	c.at = c.at.Add(5 * time.Minute)
	if n := takes(again(), 70); n != 60 || told != 2 {
		t.Errorf("%d later, told %d times", n, told)
	}
	b := again()
	b.release()
	if n := takes(again(), 101); n != 100 {
		t.Errorf("%d after a person said so and a restart", n)
	}
}

func TestNoCountNoDeleting(t *testing.T) {
	c, told := newClock(), 0
	tell := func(string) error { told++; return nil }
	dir := t.TempDir()
	// Something else has the place of the folder, so that nobody can write there, root neither.
	in := filepath.Join(dir, "state")
	if err := os.WriteFile(in, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// It cannot be read either, and that alone is enough.
	if b := newBrake(filepath.Join(in, "deleted.json"), c.now, tell); takes(b, 3) != 0 {
		t.Error("it is deleted and not counted")
	}
	// It could be read, and cannot be written any more.
	b := newBrake(filepath.Join(dir, "later", "deleted.json"), c.now, tell)
	if err := b.take(""); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.Remove(b.path), os.Remove(filepath.Dir(b.path)), os.WriteFile(filepath.Dir(b.path), nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	told = 0
	for range 200 {
		if err := b.take(""); err == nil || errors.Is(err, drive.ErrBraked) {
			t.Fatalf("a full disk is no reason to stop for good: %v", err)
		}
	}
	if told != 0 || len(b.at) != 1 {
		t.Errorf("told %d times, and %d count", told, len(b.at))
	}
	for _, text := range []string{"", "[", `{"at": 1}`, `["yesterday"]`} {
		path := filepath.Join(dir, "deleted.json")
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		told = 0
		if n := takes(newBrake(path, c.now, tell), 2); n != 0 || told != 1 {
			t.Errorf("%q: %d are deleted, told %d times", text, n, told)
		}
	}
}

func TestAClockThatWentBack(t *testing.T) {
	c := newClock()
	path := filepath.Join(t.TempDir(), "deleted.json")
	if n := takes(newBrake(path, c.now, nil), 90); n != 90 {
		t.Fatal(n)
	}
	c.at = c.at.Add(-time.Hour)
	b := newBrake(path, c.now, func(string) error { return nil })
	if n := takes(b, 5); n != 5 {
		t.Fatal(n)
	}
	// They count for ten minutes from now, no longer and no shorter.
	c.at = c.at.Add(9 * time.Minute)
	if n := len(b.lately(c.at)); n != 95 {
		t.Errorf("%d count after 9 minutes", n)
	}
	c.at = c.at.Add(time.Minute)
	if n := takes(b, 101); n != 100 {
		t.Errorf("%d after 10 minutes", n)
	}
}

func TestManyAtOnce(t *testing.T) {
	var told, through atomic.Int32
	b := newBrake(filepath.Join(t.TempDir(), "deleted.json"), time.Now, func(string) error { told.Add(1); return nil })
	var all sync.WaitGroup
	for range 200 {
		all.Go(func() {
			switch err := b.take(""); {
			case err == nil:
				through.Add(1)
			case !errors.Is(err, drive.ErrBraked):
				t.Error(err)
			}
		})
	}
	all.Wait()
	if through.Load() != 100 || told.Load() != 1 {
		t.Errorf("%d are deleted, told %d times", through.Load(), told.Load())
	}
}

// TestItStopsWhateverTheSettingsDo has settings that cannot be written, so that the next one to delete something has to try again.
func TestItStopsWhateverTheSettingsDo(t *testing.T) {
	told, fails := 0, errors.New("the disk is full")
	b := newBrake(filepath.Join(t.TempDir(), "deleted.json"), newClock().now, func(string) error { told++; return fails })
	if n := takes(b, 103); n != 100 || told != 3 {
		t.Errorf("%d are deleted, told %d times", n, told)
	}
	fails = nil
	if n := takes(b, 5); n != 0 || told != 4 {
		t.Errorf("then %d, told %d times", n, told)
	}
}

// TestBrakedIsInTheSettings stops a service and lets a person turn deleting on again.
func TestBrakedIsInTheSettings(t *testing.T) {
	dir := t.TempDir()
	p := place.Places{Home: dir, Config: filepath.Join(dir, "config.json"), State: filepath.Join(dir, "state")}
	l := config.Library{Name: "Finance/Documents", Host: "https://contoso.sharepoint.com", Root: "/sites/finance/Shared Documents"}
	change := func(f func(*config.Config)) config.Config {
		t.Helper()
		c, err := config.Change(p, func(c *config.Config) error { f(c); return nil })
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	out := &strings.Builder{}
	// The service has ended already, so that nothing is left to do beside this test.
	over, end := context.WithCancel(t.Context())
	end()
	s := &service{places: p, log: &Log{Out: out}, ctx: over}
	s.brake = newBrake(p.Deleted(), time.Now, s.braked)
	s.config = change(func(c *config.Config) {
		c.On = []config.Library{l}
		c.AllowDeleting(l, "Icons")
		c.AllowDeleting(l, "Plans")
	})
	if n := takes(s.brake, 60); n != 60 {
		t.Errorf("%d are deleted", n)
	}
	// The settings are read again after each command, and that is no new beginning.
	s.unbrake(s.config)
	if n := takes(s.brake, 45); n != 40 {
		t.Errorf("then %d", n)
	}
	c, err := config.Load(p)
	if err != nil || c.Braked.IsZero() || len(c.Deletes(l)) != 0 || strings.Join(c.Open(l), "|") != "Icons|Plans" {
		t.Errorf("%+v, %v", c, err)
	}
	if want := "100 files were deleted in 10 minutes, so deleting is off now. The recycle bin of SharePoint has them. To go on: spoondrive write on --delete Finance/Documents/Plans\n"; !strings.HasSuffix(out.String(), want) || strings.Count(out.String(), "\n") != 1 {
		t.Errorf("%q", out)
	}
	// Other settings change nothing about it, and a person does.
	s.unbrake(change(func(c *config.Config) { c.Copies = 1 << 30 }))
	if n := takes(s.brake, 1); n != 0 {
		t.Error("something is deleted after another setting was changed")
	}
	s.unbrake(change(func(c *config.Config) { c.AllowDeleting(l, "Plans") }))
	if n := takes(s.brake, 1); n != 1 {
		t.Error("a person turned it on, and nothing is deleted")
	}
}

// TestBroughtBack deletes files that come back out of the recycle bin right after, as when a program does that to save them.
func TestBroughtBack(t *testing.T) {
	b := newBrake(filepath.Join(t.TempDir(), "deleted.json"), time.Now, func(string) error { t.Error("it stops"); return nil })
	for range 3 * MostDeleted {
		if err := b.take(""); err != nil {
			t.Fatal(err)
		}
		b.give()
	}
	b.give()
	if err := b.take(""); err != nil || len(b.at) != 1 {
		t.Errorf("%d count, %v", len(b.at), err)
	}
}

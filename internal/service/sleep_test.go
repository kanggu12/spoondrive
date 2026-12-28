package service

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/fakepoint"
)

// TestSlept tells sleep from a computer that was only busy.
func TestSlept(t *testing.T) {
	at := time.Now()
	for _, one := range []struct {
		now time.Time
		gap time.Duration
	}{
		{at.Add(2 * time.Second), 0}, {at.Add(20 * time.Second), 0}, {at.Add(8 * time.Hour), 8 * time.Hour},
		// The clock of the program stood still.
		{at.Add(8 * time.Hour).Round(0), 8 * time.Hour},
		// The clock was set back.
		{at.Add(-time.Hour).Round(0), 0},
	} {
		if gap := slept(at, one.now); gap != one.gap {
			t.Errorf("%s: %s, want %s", one.now, gap, one.gap)
		}
	}
}

// TestNoNetworkAfterSleep has the computer go to sleep without a network and wake up without one. Nobody says that the server is back.
func TestNoNetworkAfterSleep(t *testing.T) {
	s, fakes := town(t)
	out := new(lines)
	s.log = &Log{Out: out}
	s.probed, s.states, s.memory = map[string]time.Time{}, map[string]string{}, drive.NewMemory(1<<20)
	fakes[0].Break(fakepoint.Faults{Fail: 1000, With: 502})
	c := s.server(s.config.On[0].Host)
	_, _ = c.Me(t.Context(), "")
	s.watch(t.Context())
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	s.woke(ctx, 8*time.Hour, 8*time.Hour)
	for range 5 {
		s.watch(ctx)
		time.Sleep(300 * time.Millisecond)
	}
	if said := out.String(); strings.Contains(said, "is back") || !strings.Contains(said, "No answer from") {
		t.Errorf("without a network: %s", said)
	}
	fakes[0].Break(fakepoint.Faults{})
	for began := time.Now(); !strings.Contains(out.String(), "is back"); time.Sleep(100 * time.Millisecond) {
		s.watch(ctx)
		if time.Since(began) > 15*time.Second {
			t.Fatalf("with one: %s", out.String())
		}
	}
}

// lines is a log that one can read while others write to it.
type lines struct {
	mu  sync.Mutex
	all strings.Builder
}

func (l *lines) Write(b []byte) (int, error) { l.mu.Lock(); defer l.mu.Unlock(); return l.all.Write(b) }

func (l *lines) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.all.String() }

// TestAwake has the network come back some seconds after the computer. Whoever has a folder in view sees the news without a touch.
func TestAwake(t *testing.T) {
	s, fakes := town(t)
	var out strings.Builder
	s.log = &Log{Out: &out}
	s.probed, s.states = map[string]time.Time{}, map[string]string{}
	l := s.config.On[0]
	d := s.drives[l.ID()]
	if _, err := d.List(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
	heard := make(chan bool, 100)
	w := d.Watch("", func(gone bool) { heard <- gone })
	defer w.Stop()
	fakes[0].Put(l.Root+"/While it slept.txt", fakepoint.File{Data: []byte("x"), Modified: time.Now()})
	// There is no network yet.
	fakes[0].Break(fakepoint.Faults{Fail: 5, With: 502})
	began := time.Now()
	s.woke(t.Context(), 8*time.Hour, 8*time.Hour)
	for there := false; !there; {
		select {
		case <-heard:
		case <-time.After(9 * time.Second):
			t.Fatal("nothing was heard")
		}
		all, _ := d.Shown("")
		there = slices.ContainsFunc(all, func(e drive.Entry) bool { return e.Name == "While it slept.txt" })
	}
	t.Logf("after %s", time.Since(began).Round(100*time.Millisecond))
	if !strings.Contains(out.String(), "Awake again after 8h0m0s") {
		t.Errorf("the log says %q", out.String())
	}
}

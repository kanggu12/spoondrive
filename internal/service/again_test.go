package service

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kanggu12/spoondrive/internal/config"
	"github.com/kanggu12/spoondrive/internal/sharepoint"
)

const host = "https://contoso.sharepoint.com"

// TestNext goes through the days of a sign-in. Neither Microsoft nor the person hears from the drive more often
// than this.
func TestNext(t *testing.T) {
	at := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	after := func(d time.Duration) time.Time { at = at.Add(d); return at }
	is := func(g *again, cookie, mode string, at time.Time, hidden, ask bool) {
		t.Helper()
		if h, a := g.next(cookie, mode, at); h != hidden || a != ask {
			t.Errorf("at %s: hidden %v and ask %v", at.Format("Mon 15:04"), h, a)
		}
	}
	// One sign-in is tried once without a window, and with "ask" never.
	g := &again{}
	is(g, "1", config.AgainAuto, at, true, true)
	is(g, "1", config.AgainAuto, after(time.Minute), false, true)
	is(g, "2", config.AgainAsk, after(time.Minute), false, true)
	// A server that ends them all the time gets six a day.
	is(g, "3", config.AgainAuto, after(time.Hour), true, true)
	for _, cookie := range []string{"4", "5", "6", "7"} {
		is(g, cookie, config.AgainAuto, after(time.Hour), true, true)
	}
	is(g, "8", config.AgainAuto, after(time.Hour), false, true)
	is(g, "9", config.AgainAuto, after(24*time.Hour), true, true)
	// Microsoft wanted to see the person, who then signed in. That can be enough for the next time. When it is
	// not, no window that nobody sees goes there for a week.
	g.persons, g.person = 1, at
	is(g, "9b", config.AgainAuto, after(24*time.Hour), true, true)
	g.persons, g.person = 2, at
	is(g, "10", config.AgainAuto, after(24*time.Hour), false, true)
	is(g, "11", config.AgainAuto, after(7*24*time.Hour), true, true)
	// Somebody was asked three times and is away. The next time is some hours later.
	g.asked, g.rests = asks, at.Add(apart)
	is(g, "11", config.AgainAuto, after(time.Hour), false, false)
	is(g, "11", config.AgainAuto, after(4*time.Hour), false, true)
}

// a service with a sign-in that has ended, as far as this is about it.
func ended(t *testing.T, mode string, a *Again) *service {
	t.Helper()
	dir := t.TempDir()
	log := OpenLog(filepath.Join(dir, "log"))
	log.Out = io.Discard
	ctx, stop := context.WithCancel(context.Background())
	s := &service{ctx: ctx, log: log, again: a, agains: map[string]*again{}, config: config.Config{Renew: mode},
		sessions: &sharepoint.Sessions{Path: filepath.Join(dir, "sessions.json")}}
	if err := s.sessions.Save(host, "FedAuth=old"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stop(); s.settled() })
	return s
}

func open(over <-chan struct{}) bool {
	select {
	case <-over:
		return false
	default:
		return true
	}
}

// TestPressedAndTyping has somebody press at once and then look for the password. The program waits for the
// window, and no longer for the notification.
func TestPressedAndTyping(t *testing.T) {
	defer func(was time.Duration) { glance = was }(glance)
	glance = 100 * time.Millisecond
	typed, shows := make(chan struct{}), make(chan struct{})
	s := ended(t, config.AgainAsk, &Again{
		Able:   func() bool { return true },
		Notify: func(context.Context, string) (bool, error) { return true, nil },
		SignIn: func(_ context.Context, _ string, hidden bool) error {
			if hidden {
				t.Error("without a window")
			}
			close(shows)
			<-typed
			return nil
		},
	})
	over := s.help(host)
	<-shows
	time.Sleep(3 * glance)
	if !open(over) {
		t.Error("the program was sent away while somebody typed")
	}
	if s.help(host) != over {
		t.Error("the next one waits for something else")
	}
	close(typed)
	<-over
}

// TestNobodyPresses lets the programs go after a while. The notification stays, and a press on it is worth waiting
// for again.
func TestNobodyPresses(t *testing.T) {
	defer func(was time.Duration) { glance = was }(glance)
	glance = 100 * time.Millisecond
	press, typed, shows := make(chan struct{}), make(chan struct{}), make(chan struct{})
	s := ended(t, config.AgainAsk, &Again{
		Able:   func() bool { return true },
		Notify: func(context.Context, string) (bool, error) { <-press; return true, nil },
		SignIn: func(context.Context, string, bool) error { close(shows); <-typed; return nil },
	})
	<-s.help(host)
	if s.help(host) != nil {
		t.Error("it waits again for the same notification")
	}
	close(press)
	<-shows
	over := s.help(host)
	if over == nil || !open(over) {
		t.Error("nobody waits for the window")
	}
	close(typed)
	<-over
}

// TestSignedInMeanwhile lets the programs go on at the moment when the new sign-in is there, though the window
// is still about to close.
func TestSignedInMeanwhile(t *testing.T) {
	closed := make(chan struct{})
	var s *service
	s = ended(t, config.AgainAuto, &Again{
		Able:   func() bool { return true },
		Notify: func(context.Context, string) (bool, error) { t.Error("somebody was asked"); return false, nil },
		SignIn: func(context.Context, string, bool) error {
			if err := s.sessions.Save(host, "FedAuth=new"); err != nil {
				t.Error(err)
			}
			s.signedIn()
			<-closed
			return nil
		},
	})
	select {
	case <-s.help(host):
	case <-time.After(5 * time.Second):
		t.Error("it waits for the window")
	}
	close(closed)
}

// TestLeavesAlone ends a sign-in under way when somebody signs out or turns this off, and remembers when Microsoft
// wanted to see the person.
func TestLeavesAlone(t *testing.T) {
	for name, leave := range map[string]func(s *service){
		"signed out": func(s *service) { _ = s.sessions.Save(host, "") },
		"turned off": func(s *service) { s.config.Renew = config.AgainOff },
	} {
		t.Run(name, func(t *testing.T) {
			var asked atomic.Int32
			s := ended(t, config.AgainAuto, &Again{
				Able:   func() bool { return true },
				Notify: func(context.Context, string) (bool, error) { asked.Add(1); return false, nil },
				SignIn: func(ctx context.Context, _ string, _ bool) error { <-ctx.Done(); return ctx.Err() },
			})
			over := s.help(host)
			s.mu.Lock()
			leave(s)
			s.signedOut()
			s.mu.Unlock()
			select {
			case <-over:
			case <-time.After(5 * time.Second):
				t.Fatal("it goes on")
			}
			if s.settled(); asked.Load() != 0 || s.help(host) != nil {
				t.Error("it asks all the same")
			}
		})
	}
	s := ended(t, config.AgainAuto, &Again{
		Able:   func() bool { return false },
		SignIn: func(context.Context, string, bool) error { return ErrPerson },
	})
	<-s.help(host)
	if s.settled(); s.agains[host].persons != 1 || s.agains[host].person.IsZero() {
		t.Error("it does not know that Microsoft wanted to see the person")
	}
	// Any other failure says nothing about that.
	s = ended(t, config.AgainAuto, &Again{
		Able:   func() bool { return false },
		SignIn: func(context.Context, string, bool) error { return errors.New("no network") },
	})
	<-s.help(host)
	if s.settled(); s.agains[host].persons != 0 {
		t.Error("it takes any failure for a page that waits for a person")
	}
}

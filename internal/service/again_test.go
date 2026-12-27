package service

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kanggu12/spoondrive/internal/config"
	"github.com/kanggu12/spoondrive/internal/fakepoint"
	"github.com/kanggu12/spoondrive/internal/place"
	"github.com/kanggu12/spoondrive/internal/sharepoint"
)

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
	g.Persons, g.Person = 1, at
	is(g, "9b", config.AgainAuto, after(24*time.Hour), true, true)
	g.Persons, g.Person = 2, at
	is(g, "10", config.AgainAuto, after(24*time.Hour), false, true)
	is(g, "11", config.AgainAuto, after(7*24*time.Hour), true, true)
	// Somebody was asked three times and is away. The next time is some hours later.
	g.Asked, g.Rests = asks, at.Add(apart)
	is(g, "11", config.AgainAuto, after(time.Hour), false, false)
	is(g, "11", config.AgainAuto, after(4*time.Hour), false, true)
	// The clock was years ahead for a while.
	late := at.AddDate(4, 0, 0)
	g.record = record{Rests: late, Persons: 2, Person: late, Times: []time.Time{late, late, late, late, late, late}}
	is(g, "12", config.AgainAuto, at, false, true)
	is(g, "13", config.AgainAuto, after(8*24*time.Hour), true, true)
}

// ended is a service with a sign-in that has ended, as far as this is about it, and the server.
func ended(t *testing.T, mode string, a *Again) (*service, string) {
	t.Helper()
	dir := t.TempDir()
	log := OpenLog(filepath.Join(dir, "log"))
	log.Out = io.Discard
	web := httptest.NewServer(fakepoint.New().Sample())
	ctx, stop := context.WithCancel(context.Background())
	s := &service{ctx: ctx, log: log, again: a, agains: map[string]*again{}, servers: map[string]*sharepoint.Server{}, config: config.Config{Renew: mode},
		places: place.Places{State: dir}, sessions: &sharepoint.Sessions{Path: filepath.Join(dir, "sessions.json")}}
	if err := s.sessions.Save(web.URL, "FedAuth=old"); err != nil {
		t.Fatal(err)
	}
	if _, _ = s.server(web.URL).Me(ctx, ""); !s.server(web.URL).SignedOut() {
		t.Fatal("the old sign-in still works")
	}
	t.Cleanup(func() { stop(); s.settled(); web.Close() })
	return s, web.URL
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
	s, at := ended(t, config.AgainAsk, &Again{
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
	over := s.help(at)
	<-shows
	time.Sleep(3 * glance)
	if !open(over) {
		t.Error("the program was sent away while somebody typed")
	}
	if s.help(at) != over {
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
	s, at := ended(t, config.AgainAsk, &Again{
		Able:   func() bool { return true },
		Notify: func(context.Context, string) (bool, error) { <-press; return true, nil },
		SignIn: func(context.Context, string, bool) error { close(shows); <-typed; return nil },
	})
	<-s.help(at)
	if s.help(at) != nil {
		t.Error("it waits again for the same notification")
	}
	close(press)
	<-shows
	over := s.help(at)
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
	var at string
	s, at = ended(t, config.AgainAuto, &Again{
		Able:   func() bool { return true },
		Notify: func(context.Context, string) (bool, error) { t.Error("somebody was asked"); return false, nil },
		SignIn: func(context.Context, string, bool) error {
			if err := s.sessions.Save(at, "FedAuth=new"); err != nil {
				t.Error(err)
			}
			s.signedIn()
			<-closed
			return nil
		},
	})
	select {
	case <-s.help(at):
	case <-time.After(5 * time.Second):
		t.Error("it waits for the window")
	}
	close(closed)
}

// TestLeavesAlone ends a sign-in under way when somebody signs out or turns this off, and remembers when Microsoft
// wanted to see the person.
func TestLeavesAlone(t *testing.T) {
	for name, leave := range map[string]func(s *service){
		"signed out": func(s *service) { _ = s.sessions.Clear() },
		"turned off": func(s *service) { s.config.Renew = config.AgainOff },
	} {
		t.Run(name, func(t *testing.T) {
			var asked atomic.Int32
			s, at := ended(t, config.AgainAuto, &Again{
				Able:   func() bool { return true },
				Notify: func(context.Context, string) (bool, error) { asked.Add(1); return false, nil },
				SignIn: func(ctx context.Context, _ string, _ bool) error { <-ctx.Done(); return ctx.Err() },
			})
			over := s.help(at)
			s.mu.Lock()
			leave(s)
			s.signedOut()
			s.mu.Unlock()
			select {
			case <-over:
			case <-time.After(5 * time.Second):
				t.Fatal("it goes on")
			}
			if s.settled(); asked.Load() != 0 || s.help(at) != nil {
				t.Error("it asks all the same")
			}
		})
	}
	s, at := ended(t, config.AgainAuto, &Again{
		Able:   func() bool { return true },
		SignIn: func(context.Context, string, bool) error { return ErrPerson },
		Notify: func(context.Context, string) (bool, error) { return false, nil },
	})
	<-s.help(at)
	if s.settled(); s.agains[at].Persons != 1 || s.agains[at].Person.IsZero() {
		t.Error("it does not know that Microsoft wanted to see the person")
	}
	// Any other failure says nothing about that.
	s, at = ended(t, config.AgainAuto, &Again{
		Able:   func() bool { return true },
		SignIn: func(context.Context, string, bool) error { return errors.New("no network") },
		Notify: func(context.Context, string) (bool, error) { return false, nil },
	})
	<-s.help(at)
	if s.settled(); s.agains[at].Persons != 0 {
		t.Error("it takes any failure for a page that waits for a person")
	}
}

// TestAfterARestart starts the drive anew again and again while the sign-in has ended. Microsoft hears from it as
// often as from a drive that stayed up.
func TestAfterARestart(t *testing.T) {
	tried, asked := 0, 0
	a := &Again{
		Able:   func() bool { return true },
		SignIn: func(context.Context, string, bool) error { tried++; return ErrPerson },
		Notify: func(context.Context, string) (bool, error) { asked++; return false, nil },
	}
	s, at := ended(t, config.AgainAuto, a)
	for range 4 {
		if over := s.help(at); over != nil {
			<-over
		}
		s.settled()
		next := &service{ctx: s.ctx, log: s.log, again: a, agains: map[string]*again{}, servers: s.servers, config: s.config, places: s.places, sessions: s.sessions}
		next.recall()
		s = next
	}
	if tried != 1 || asked != 1 {
		t.Errorf("%d sign-ins without a window and %d notifications", tried, asked)
	}
	data, err := os.ReadFile(s.places.Renewal())
	if err != nil || strings.Contains(string(data), "FedAuth") || strings.Contains(string(data), "old") {
		t.Errorf("%s %v", data, err)
	}
	// Nothing is left of a server after a sign-out.
	if err := s.sessions.Clear(); err != nil {
		t.Fatal(err)
	}
	s.keep()
	if _, err := os.Stat(s.places.Renewal()); !os.IsNotExist(err) {
		t.Errorf("still there: %v", err)
	}
}

// TestCutOff stops the drive while it signs in or asks. That is no try, and nobody saw the notification for long.
func TestCutOff(t *testing.T) {
	for _, mode := range []string{config.AgainAuto, config.AgainAsk} {
		began := make(chan struct{})
		wait := func(ctx context.Context) error { close(began); <-ctx.Done(); return ctx.Err() }
		s, at := ended(t, mode, &Again{
			Able:   func() bool { return true },
			SignIn: func(ctx context.Context, _ string, _ bool) error { return wait(ctx) },
			Notify: func(ctx context.Context, _ string) (bool, error) { return false, wait(ctx) },
		})
		over := s.help(at)
		<-began
		s.mu.Lock()
		s.agains[at].stop()
		s.mu.Unlock()
		<-over
		s.settled()
		if g := s.agains[at]; g.Tried || g.Asked != 0 || !g.Rests.IsZero() {
			t.Errorf("%s: %+v", mode, g.record)
		}
	}
}

// TestNoScreen has nobody in front of the computer. A program that goes through many folders does not make the drive
// look for a screen at each.
func TestNoScreen(t *testing.T) {
	looks := 0
	s, at := ended(t, config.AgainAuto, &Again{
		Able:   func() bool { looks++; return false },
		SignIn: func(context.Context, string, bool) error { t.Error("it signs in"); return nil },
	})
	for range 200 {
		if over := s.help(at); over != nil {
			<-over
		}
		s.settled()
	}
	if g := s.agains[at]; looks != 1 || g.Tried || len(g.Times) != 0 {
		t.Errorf("it looked %d times: %+v", looks, g.record)
	}
}

// TestWorksAgain takes the notification away when the old sign-in works again, as after a way back into the network
// of the company.
func TestWorksAgain(t *testing.T) {
	gone := make(chan struct{})
	s, at := ended(t, config.AgainAsk, &Again{
		Able:   func() bool { return true },
		Notify: func(ctx context.Context, _ string) (bool, error) { <-ctx.Done(); close(gone); return false, ctx.Err() },
	})
	over := s.help(at)
	s.server(at).SignedIn()
	s.signedIn()
	select {
	case <-over:
	case <-time.After(5 * time.Second):
		t.Error("the program still waits")
	}
	select {
	case <-gone:
	case <-time.After(5 * time.Second):
		t.Error("the notification is still there")
	}
}

// TestAnOlderDrive signs in while a drive from before 0.4.0 is still up, as after an update. It takes only "1".
func TestAnOlderDrive(t *testing.T) {
	p := place.Places{State: t.TempDir()}
	p.Socket = filepath.Join(p.State, "socket")
	l, err := net.Listen("unix", p.Socket)
	if err != nil {
		t.Fatal(err)
	}
	web := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.FormValue("signed-in") != "1" {
			refuse(w, "signed-in has to be true or false")
			return
		}
		Send(w, http.StatusOK, Status{Version: "0.3.1"})
	})}
	go web.Serve(l)
	defer web.Close()
	if st, err := Dial(p).SignedIn("https://contoso.sharepoint.com"); err != nil || st.Version != "0.3.1" {
		t.Errorf("%+v %v", st, err)
	}
}

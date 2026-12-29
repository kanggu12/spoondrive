package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/kanggu12/spoondrive/internal/config"
	"github.com/kanggu12/spoondrive/internal/place"
	"github.com/kanggu12/spoondrive/internal/system"
)

// Again is how the service gets a new sign-in when one has ended while programs read. All of it runs
// only when a program wants something: nobody signs in while the folder rests.
type Again struct {
	// SignIn signs in to a server with the browser and keeps what comes out. A hidden one shows no window,
	// ends by itself after a while, and fails with ErrPerson when Microsoft wants to see the person.
	SignIn func(ctx context.Context, host string, hidden bool) error
	// Able says whether a window can be shown here.
	Able func() bool
	// Notify shows a notification about a server until ctx ends, and says whether somebody pressed it.
	Notify func(ctx context.Context, host string) (bool, error)
}

// ErrPerson means that a sign-in without a window came to a page that waits for a person.
var ErrPerson = errors.New("the sign-in page waits for a person")

const (
	// shown is how long the notification stays.
	shown = 30 * time.Minute
	// apart is how long nobody is asked again after that.
	apart = 10 * time.Minute
	// asks is how often somebody is asked about one sign-in, and quiet how long it is still after that.
	// Whoever was away then gets another notification in the morning.
	asks  = 3
	quiet = 4 * time.Hour
	// aDay is how many sign-ins without a window there are in one day. A server that ends them all the
	// time has a reason.
	aDay = 6
	// unable is how long nobody looks for a screen again where there is none.
	unable = time.Minute
	// known is how long none is tried after two in a row came to a page for a person. Such a page can send a
	// request to a phone, and nobody expects one there. After the first the person signs in, and Microsoft
	// can remember that.
	known = 7 * 24 * time.Hour
)

// glance is how long programs wait for somebody to press the notification. After that they get an error,
// and the notification stays.
var glance = 45 * time.Second

// again is how it stands with a new sign-in to one server.
type again struct {
	mu sync.Mutex
	// stop ends what is under way, and is nil when nothing is. over closes when programs need not wait
	// for it any more, and is nil from then on.
	stop context.CancelFunc
	over chan struct{}
	// blind is until when nobody looks for a screen again. Each look asks the system.
	blind time.Time
	record
}

// record is what outlives the service. A computer that is started anew ten times a day must not sign in or ask
// more often than another one.
type record struct {
	// Ended is a checksum of the sign-in that this is about. A new one begins at zero.
	Ended string
	// Tried is whether it was tried without a window, Asked how often somebody was asked, and Rests until
	// when nobody is.
	Tried bool      `json:",omitzero"`
	Asked int       `json:",omitzero"`
	Rests time.Time `json:",omitzero"`
	// Persons is how often in a row Microsoft wanted to see the person, and Person when it last did. Times
	// are the last sign-ins without a window.
	Persons int         `json:",omitzero"`
	Person  time.Time   `json:",omitzero"`
	Times   []time.Time `json:",omitzero"`
}

// sum stands for a sign-in where the sign-in itself has no business.
func sum(cookie string) string {
	all := sha256.Sum256([]byte(cookie))
	return hex.EncodeToString(all[:16])
}

// free lets the programs go on that wait.
func (g *again) free() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.over != nil {
		close(g.over)
		g.over = nil
	}
}

// now is the time on the wall. The other clock of Go stands still while the computer sleeps.
func now() time.Time { return time.Now().Round(0) }

// next says what is to be done about a sign-in that has ended, and notes that it is. mu is held.
func (g *again) next(cookie, mode string, at time.Time) (hidden, ask bool) {
	if g.Ended != sum(cookie) {
		g.Ended, g.Tried, g.Asked, g.Rests = sum(cookie), false, 0, time.Time{}
	}
	if g.Asked >= asks && at.After(g.Rests.Add(quiet)) {
		g.Asked = 0
	}
	// What lies ahead was noted while the clock of this computer was wrong, and must not stop this for years.
	if g.Rests.Sub(at) > apart {
		g.Rests = time.Time{}
	}
	if g.Person.After(at) {
		g.Person = at
	}
	var today []time.Time
	for _, t := range g.Times {
		if ago := at.Sub(t); ago >= 0 && ago <= 24*time.Hour {
			today = append(today, t)
		}
	}
	g.Times = today
	hidden = mode == config.AgainAuto && !g.Tried && len(g.Times) < aDay && (g.Persons < 2 || at.Sub(g.Person) > known)
	if hidden {
		g.Tried, g.Times = true, append(g.Times, at)
	}
	return hidden, g.Asked < asks && at.After(g.Rests)
}

// help is called by programs that wait for a server. It returns a channel that closes when there is
// nothing to wait for any more, or nil when there is nothing now.
func (s *service) help(host string) <-chan struct{} {
	s.mu.Lock()
	mode, g := s.config.Again(), s.agains[host]
	if g == nil {
		g = &again{}
		s.agains[host] = g
	}
	s.mu.Unlock()
	cookie, err := s.sessions.Cookie(host)
	if s.again == nil || mode == config.AgainOff || err != nil {
		return nil
	}
	g.mu.Lock()
	if g.stop != nil || s.ctx.Err() != nil {
		defer g.mu.Unlock()
		return g.over
	}
	if time.Now().Before(g.blind) {
		g.mu.Unlock()
		return nil
	}
	before := g.record
	hidden, ask := g.next(cookie, mode, now())
	if !hidden && !ask {
		g.mu.Unlock()
		return nil
	}
	ctx, stop := context.WithCancel(s.ctx)
	over := make(chan struct{})
	g.stop, g.over = stop, over
	g.mu.Unlock()
	go func() {
		if s.again.Able() {
			s.renew(ctx, host, g, hidden, ask)
		} else {
			// Nobody sits here, and nobody signed in with a browser of this computer.
			g.mu.Lock()
			g.record, g.blind = before, time.Now().Add(unable)
			g.mu.Unlock()
		}
		stop()
		g.free()
		s.keep()
		g.mu.Lock()
		g.stop = nil
		g.mu.Unlock()
	}()
	return over
}

// renew tries it without a window, and then asks the person.
func (s *service) renew(ctx context.Context, host string, g *again, hidden, ask bool) {
	note := func(f func()) {
		g.mu.Lock()
		f()
		g.mu.Unlock()
		s.keep()
	}
	if hidden {
		// First, so that it counts whatever happens to this computer now.
		s.keep()
		began := time.Now()
		err := s.again.SignIn(ctx, host, true)
		switch {
		case err == nil:
			note(func() { g.Persons = 0 })
			s.log.Say("Signed in to %s again without a window, in %.1f s", bare(host), time.Since(began).Seconds())
			return
		case ctx.Err() != nil:
			// It was cut off, and says nothing about the sign-in.
			note(func() { g.Tried = false })
			return
		case s.good(host, g):
			return
		case errors.Is(err, ErrPerson):
			note(func() { g.Persons, g.Person = g.Persons+1, now() })
		}
		s.log.Say("Not signed in to %s without a window: %v", bare(host), err)
	}
	if !ask {
		return
	}
	note(func() { g.Asked++ })
	defer func() {
		note(func() {
			if ctx.Err() != nil {
				// The drive took the notification away itself.
				g.Asked--
				return
			}
			g.Rests = now().Add(apart)
		})
	}()
	c, cancel := context.WithTimeout(ctx, shown)
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		tired, look := time.NewTimer(glance), time.NewTicker(time.Second)
		defer tired.Stop()
		defer look.Stop()
		for {
			select {
			case <-c.Done():
				return
			case <-tired.C:
				g.free()
			case <-look.C:
				// Somebody signed in another way, or the old sign-in works again, as in the network of the
				// company. There is nothing to press any more.
				if s.good(host, g) {
					cancel()
				}
			}
		}
	}()
	pressed, err := s.again.Notify(c, host)
	ended := c.Err() != nil
	cancel()
	<-watched
	switch {
	case ended:
		return
	case err != nil:
		s.log.Say("Nobody could be asked to sign in to %s: %v", bare(host), err)
		return
	case !pressed:
		return
	}
	// Somebody is there, and from here on it is worth waiting again.
	g.mu.Lock()
	if g.over == nil {
		g.over = make(chan struct{})
	}
	g.mu.Unlock()
	if err := s.again.SignIn(ctx, host, false); err != nil && ctx.Err() == nil {
		s.log.Say("Not signed in to %s: %v", bare(host), err)
	}
}

// good says whether nothing is to be done any more: there is another sign-in than the one that has ended, or
// that one works again.
func (s *service) good(host string, g *again) bool {
	cookie, err := s.sessions.Cookie(host)
	s.mu.Lock()
	out := s.server(host).SignedOut()
	s.mu.Unlock()
	g.mu.Lock()
	defer g.mu.Unlock()
	return err == nil && (!out || sum(cookie) != g.Ended)
}

// signedIn lets the programs go on that waited for a sign-in that is there now. The window can still be open.
func (s *service) signedIn() {
	s.mu.Lock()
	all := maps.Clone(s.agains)
	s.mu.Unlock()
	for host, g := range all {
		if s.good(host, g) {
			g.free()
		}
	}
}

// keep writes down what outlives the service, for the servers that somebody is signed in to.
func (s *service) keep() {
	if s.again == nil {
		return
	}
	s.keeping.Lock()
	defer s.keeping.Unlock()
	all := map[string]record{}
	s.mu.Lock()
	agains := maps.Clone(s.agains)
	s.mu.Unlock()
	for host, g := range agains {
		if _, err := s.sessions.Cookie(host); err != nil {
			continue
		}
		g.mu.Lock()
		if g.Ended != "" {
			one := g.record
			one.Times = slices.Clone(one.Times)
			all[host] = one
		}
		g.mu.Unlock()
	}
	path := s.places.Renewal()
	if len(all) == 0 {
		_ = os.Remove(path)
		return
	}
	data, err := json.Marshal(all)
	if err == nil {
		err = place.Write(path, data)
	}
	if err != nil {
		s.log.Again("What the drive did about sign-ins cannot be written down: %v", err)
	}
}

// recall reads what an earlier service wrote down. A file that says nothing is as good as none.
func (s *service) recall() {
	data, err := system.ReadFile(s.places.Renewal())
	if err != nil {
		return
	}
	var all map[string]record
	if json.Unmarshal(data, &all) != nil {
		return
	}
	for host, was := range all {
		s.agains[host] = &again{record: was}
	}
}

// signedOut ends what is under way for a server that somebody signed out of on purpose, and everything when
// nobody wants it any more. mu is held.
func (s *service) signedOut() {
	for host, g := range s.agains {
		if _, err := s.sessions.Cookie(host); err == nil && s.config.Again() != config.AgainOff {
			continue
		}
		g.mu.Lock()
		if g.stop != nil {
			g.stop()
		}
		g.mu.Unlock()
	}
}

// settled waits until no browser and no notification of this service is left, for a while at most.
func (s *service) settled() {
	for until := time.Now().Add(8 * time.Second); time.Now().Before(until); time.Sleep(20 * time.Millisecond) {
		s.mu.Lock()
		all := maps.Clone(s.agains)
		s.mu.Unlock()
		busy := false
		for _, g := range all {
			g.mu.Lock()
			busy = busy || g.stop != nil
			g.mu.Unlock()
		}
		if !busy {
			return
		}
	}
}

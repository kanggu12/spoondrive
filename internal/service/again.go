package service

import (
	"context"
	"errors"
	"maps"
	"sync"
	"time"

	"github.com/kanggu12/spoondrive/internal/config"
)

// Again is how the service gets a new sign-in when one has ended while programs read. All of it runs
// only when a program wants something: nobody signs in while the folder rests.
type Again struct {
	// SignIn signs in to a server with the browser and keeps what comes out. A hidden one shows no window,
	// and fails with ErrPerson when Microsoft wants to see the person.
	SignIn func(ctx context.Context, host string, hidden bool) error
	// Able says whether a window can be shown here.
	Able func() bool
	// Notify shows a notification about a server until ctx ends, and says whether somebody pressed it.
	Notify func(ctx context.Context, host string) (bool, error)
}

// ErrPerson means that a sign-in without a window came to a page that waits for a person.
var ErrPerson = errors.New("the sign-in page waits for a person")

const (
	// alone is how long a sign-in without a window may take.
	alone = 40 * time.Second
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
	// ended is the sign-in that this is about. A new one begins at zero.
	ended string
	// tried is whether it was tried without a window, asked how often somebody was asked, and rests until
	// when nobody is.
	tried bool
	asked int
	rests time.Time
	// persons is how often in a row Microsoft wanted to see the person, and person when it last did. times are
	// the last sign-ins without a window.
	persons int
	person  time.Time
	times   []time.Time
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
	if g.ended != cookie {
		g.ended, g.tried, g.asked, g.rests = cookie, false, 0, time.Time{}
	}
	if g.asked >= asks && at.After(g.rests.Add(quiet)) {
		g.asked = 0
	}
	for len(g.times) > 0 && at.Sub(g.times[0]) > 24*time.Hour {
		g.times = g.times[1:]
	}
	hidden = mode == config.AgainAuto && !g.tried && len(g.times) < aDay && (g.persons < 2 || at.Sub(g.person) > known)
	if hidden {
		g.tried, g.times = true, append(g.times, at)
	}
	return hidden, g.asked < asks && at.After(g.rests)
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
	defer g.mu.Unlock()
	if g.stop != nil || s.ctx.Err() != nil {
		return g.over
	}
	hidden, ask := g.next(cookie, mode, now())
	if !hidden && !ask {
		return nil
	}
	ctx, stop := context.WithCancel(s.ctx)
	over := make(chan struct{})
	g.stop, g.over = stop, over
	go func() {
		s.renew(ctx, host, g, hidden, ask)
		stop()
		g.free()
		g.mu.Lock()
		g.stop = nil
		g.mu.Unlock()
	}()
	return over
}

// renew tries it without a window, and then asks the person.
func (s *service) renew(ctx context.Context, host string, g *again, hidden, ask bool) {
	if hidden {
		began := time.Now()
		c, cancel := context.WithTimeout(ctx, alone)
		err := s.again.SignIn(c, host, true)
		cancel()
		if err == nil {
			g.mu.Lock()
			g.persons = 0
			g.mu.Unlock()
			s.log.Say("Signed in to %s again without a window, in %.1f s", bare(host), time.Since(began).Seconds())
			return
		}
		if ctx.Err() != nil || s.fresh(host, g) {
			return
		}
		if errors.Is(err, ErrPerson) {
			g.mu.Lock()
			g.persons, g.person = g.persons+1, now()
			g.mu.Unlock()
		}
		s.log.Say("Not signed in to %s without a window: %v", bare(host), err)
	}
	if !ask || !s.again.Able() {
		return
	}
	g.mu.Lock()
	g.asked++
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		g.rests = now().Add(apart)
		g.mu.Unlock()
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
				// Somebody signed in another way, and there is nothing to press any more.
				if s.fresh(host, g) {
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

// fresh says whether there is another sign-in than the one that has ended.
func (s *service) fresh(host string, g *again) bool {
	cookie, err := s.sessions.Cookie(host)
	g.mu.Lock()
	defer g.mu.Unlock()
	return err == nil && cookie != g.ended
}

// signedIn lets the programs go on that waited for a sign-in that is there now. The window can still be open.
func (s *service) signedIn() {
	s.mu.Lock()
	all := maps.Clone(s.agains)
	s.mu.Unlock()
	for host, g := range all {
		if s.fresh(host, g) {
			g.free()
		}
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

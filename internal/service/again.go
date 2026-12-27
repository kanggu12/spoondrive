package service

import (
	"context"
	"sync"
	"time"

	"github.com/kanggu12/spoondrive/internal/config"
)

// Again is how the service gets a new sign-in when one has ended while programs read. All of it runs
// only when a program wants something: nobody signs in while the folder rests.
type Again struct {
	// SignIn signs in to a server with the browser and keeps what comes out. A hidden one shows no window,
	// and fails when Microsoft wants to see the person.
	SignIn func(ctx context.Context, host string, hidden bool) error
	// Able says whether a window can be shown here.
	Able func() bool
	// Notify shows a notification about a server until ctx ends, and says whether somebody pressed it.
	Notify func(ctx context.Context, host string) (bool, error)
}

const (
	// alone is how long a sign-in without a window may take.
	alone = 40 * time.Second
	// glance is how long programs wait for somebody to press the notification. After that they get an
	// error, and the notification stays.
	glance = 45 * time.Second
	// shown is how long the notification stays.
	shown = 30 * time.Minute
	// apart is how long nobody is asked again after that.
	apart = 10 * time.Minute
	// aDay is how many sign-ins without a window there are in one day. A company that ends them all the
	// time wants to see the person.
	aDay = 6
	// asks is how often somebody is asked about one sign-in.
	asks = 3
)

// again is how it stands with a new sign-in to one server.
type again struct {
	mu sync.Mutex
	// under is whether something is under way, and over closes when programs need not wait for it any more.
	under bool
	over  chan struct{}
	// ended is the sign-in that this is about. A new one begins at zero.
	ended string
	// tried is whether it was tried without a window, asked how often somebody was asked, and rests until
	// when nobody is.
	tried bool
	asked int
	rests time.Time
	// times are the last sign-ins without a window.
	times []time.Time
}

// begin lets programs wait, and the function that it returns lets them go. mu is held.
func (g *again) begin() (free func()) {
	over := make(chan struct{})
	g.over = over
	var once sync.Once
	return func() {
		once.Do(func() {
			g.mu.Lock()
			defer g.mu.Unlock()
			close(over)
			if g.over == over {
				g.over = nil
			}
		})
	}
}

// help is called by programs that wait for a server. It returns a channel that closes when there is
// nothing to wait for any more, or nil when there is nothing now.
func (s *service) help(ctx context.Context, host string) <-chan struct{} {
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
	if g.under {
		return g.over
	}
	if g.ended != cookie {
		g.ended, g.tried, g.asked, g.rests = cookie, false, 0, time.Time{}
	}
	for len(g.times) > 0 && time.Since(g.times[0]) > 24*time.Hour {
		g.times = g.times[1:]
	}
	hidden := mode == config.AgainAuto && !g.tried && len(g.times) < aDay
	ask := g.asked < asks && time.Now().After(g.rests)
	if !hidden && !ask {
		return nil
	}
	g.under = true
	if hidden {
		g.tried, g.times = true, append(g.times, time.Now())
	}
	free := g.begin()
	go func() {
		s.signInAgain(ctx, host, g, hidden, ask, free)
		free()
		g.mu.Lock()
		g.under = false
		g.mu.Unlock()
	}()
	return g.over
}

// signInAgain tries it without a window, and then asks the person.
func (s *service) signInAgain(ctx context.Context, host string, g *again, hidden, ask bool, free func()) {
	if hidden {
		c, cancel := context.WithTimeout(ctx, alone)
		err := s.again.SignIn(c, host, true)
		cancel()
		if err == nil {
			s.log.Say("Signed in to %s again, without a window", bare(host))
			return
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
		g.rests = time.Now().Add(apart)
		g.mu.Unlock()
	}()
	// Somebody can sign in another way meanwhile, and then there is nothing to press any more.
	c, cancel := context.WithTimeout(ctx, shown)
	defer cancel()
	go func() {
		began := time.Now()
		for c.Err() == nil && s.signedOut(host) {
			if time.Since(began) > glance {
				free()
			}
			select {
			case <-c.Done():
			case <-time.After(time.Second):
			}
		}
		cancel()
	}()
	pressed, err := s.again.Notify(c, host)
	if c.Err() != nil {
		return
	}
	if err != nil {
		s.log.Say("Nobody could be asked to sign in to %s: %v", bare(host), err)
		return
	}
	if !pressed {
		return
	}
	// From here on it is worth waiting again.
	g.mu.Lock()
	if g.over == nil {
		defer g.begin()()
	}
	g.mu.Unlock()
	if err := s.again.SignIn(ctx, host, false); err != nil {
		s.log.Say("Not signed in to %s: %v", bare(host), err)
	}
}

func (s *service) signedOut(host string) bool {
	s.mu.Lock()
	c := s.server(host)
	s.mu.Unlock()
	return c.SignedOut()
}

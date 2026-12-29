package sharepoint

import (
	"context"
	"sync"
	"time"
)

// Microsoft takes 3,000 requests in 5 minutes from one person, from all programs of theirs together. Whoever
// sends more is told to wait, and whoever goes on all the same is blocked. This program stays below four
// fifths of that by itself: the first requests go out as fast as they can, and the rest one by one.
const (
	allowed = 3000
	within  = 5 * time.Minute
	// burst is how many go out at once after a rest, and steady is how many follow in each second. Together
	// they are 2,400 in 5 minutes.
	burst  = 1200
	steady = 4
	// spared is how many of the burst are not for the contents of files. A folder that a person opens
	// does not wait behind a program that reads thousands of them. When a program that lists thousands of
	// folders has used up those too, every second request is for a file.
	spared = 200
)

// pace counts the requests to a server.
type pace struct {
	mu sync.Mutex
	// left is how many may go out now, and at is when that was counted. Below zero are those who wait.
	left float64
	at   time.Time
	// most and each are burst and steady. Tests make them small.
	most, each float64
	// turns is when the next one for a file may go out that takes from what is spared.
	turns time.Time
	// seconds has the requests of the last 5 minutes, those of one second in each place, and since which of
	// them is the newest.
	seconds [within / time.Second]int
	newest  int64
}

func newPace() *pace { return &pace{left: burst, at: time.Now(), most: burst, each: steady} }

// turn waits until a request may go out, and counts it. file is whether it is for what is in a file.
func (p *pace) turn(ctx context.Context, file bool) error {
	p.mu.Lock()
	now := time.Now()
	p.left = min(p.most, p.left+now.Sub(p.at).Seconds()*p.each)
	p.at = now
	keep := 0.0
	if file {
		keep = p.most * spared / burst
	}
	p.left--
	// Whoever comes later finds this one counted, and waits for longer.
	until := func(left float64) time.Duration {
		return time.Duration((left - p.left) / p.each * float64(time.Second))
	}
	wait := until(keep)
	if file && wait > 0 {
		if p.turns.Before(now) {
			p.turns = now
		}
		// Only one that goes out sooner by this takes from what is spared. If the others counted too, turns would be far ahead after a
		// minute of reading, and the first file after some folders would wait for all of that.
		if sooner := max(until(0), p.turns.Sub(now)); sooner < wait {
			wait = sooner
			p.turns = p.turns.Add(time.Duration(2 / p.each * float64(time.Second)))
		}
	}
	p.mu.Unlock()
	if err := sleep(ctx, wait); err != nil {
		p.mu.Lock()
		p.left++
		p.mu.Unlock()
		return err
	}
	p.count(time.Now())
	return nil
}

// count notes a request.
func (p *pace) count(now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.move(now)
	p.seconds[p.newest%int64(len(p.seconds))]++
}

// move empties the places of the seconds since the last request. mu is held.
func (p *pace) move(now time.Time) {
	second := now.Unix()
	// After a long rest, or with a clock that was set, nothing of it is left.
	if second-p.newest >= int64(len(p.seconds)) || second < p.newest-1 {
		clear(p.seconds[:])
		p.newest = second
	}
	for ; p.newest < second; p.newest++ {
		p.seconds[(p.newest+1)%int64(len(p.seconds))] = 0
	}
}

// lately is how many requests went out in the last 5 minutes.
func (p *pace) lately() (n int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.move(time.Now())
	for _, s := range p.seconds {
		n += s
	}
	return n
}

// Thin says whether requests for what is in files wait for their turn, because so many went out lately. Whoever fetches something then that
// nobody has asked for yet makes a person wait.
func (l *Files) Thin() bool {
	p := l.server.pace
	p.mu.Lock()
	defer p.mu.Unlock()
	return min(p.most, p.left+time.Since(p.at).Seconds()*p.each) < p.most*spared/burst
}

// Allowance is how many requests may go out at once, and when that was so. More are added with the time.
type Allowance struct {
	Left float64
	At   time.Time
}

// By returns how many it is at another time.
func (a Allowance) By(at time.Time) float64 {
	return min(burst, a.Left+max(0, at.Round(0).Sub(a.At.Round(0)).Seconds())*steady)
}

// Allowance returns how many requests may go out at once now.
func (c *Server) Allowance() Allowance {
	c.pace.mu.Lock()
	defer c.pace.mu.Unlock()
	now := time.Now()
	return Allowance{Allowance{c.pace.left, c.pace.at}.By(now), now.Round(0)}
}

// Resume goes on where another run of this program was. Without it, one that starts again and again would send as
// many requests each time as one may after a rest.
func (c *Server) Resume(a Allowance) {
	c.pace.mu.Lock()
	defer c.pace.mu.Unlock()
	now := time.Now()
	// The clock may have been set back since, and nobody waits for longer than from nothing.
	c.pace.left, c.pace.at = min(c.pace.left, max(0, a.By(now))), now
}

// Requests returns how many requests went to the server in the last 5 minutes, and how many this program
// lets through in that time.
func (c *Server) Requests() (lately, most int) {
	return c.pace.lately(), burst + steady*int(within.Seconds())
}

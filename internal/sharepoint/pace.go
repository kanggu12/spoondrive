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
	// does not wait behind a program that reads thousands of them.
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
	wait := time.Duration((keep - p.left) / p.each * float64(time.Second))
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

// Requests returns how many requests went to the server in the last 5 minutes, and how many Microsoft takes
// from one person in that time.
func (c *Server) Requests() (lately, most int) { return c.pace.lately(), allowed }

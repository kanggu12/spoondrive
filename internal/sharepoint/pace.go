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
	// least is the smallest share that a program goes down to, and regain is how long it takes from nothing to all of it.
	least  = 0.25
	regain = time.Hour
)

// pace counts the requests to a server.
type pace struct {
	mu sync.Mutex
	// left is how many may go out now, and at is when that was counted. Below zero are those who wait. While the server wants a pause, at
	// is its end: that time is no rest, and whoever saves up requests in it sends them all at once afterwards, into the next pause.
	left float64
	at   time.Time
	// share is which part of most and each this program takes, 1 for all of it. The server counts all programs of a person together, and
	// does not say how many there are: a drive on Windows and one in WSL, another on the laptop. When it asks for a pause, each of them
	// takes half, and then slowly more again. halved is when that was.
	share  float64
	halved time.Time
	// most and each are burst and steady. Tests make them small.
	most, each float64
	// turns is when the next one for a file may go out that takes from what is spared.
	turns time.Time
	// line has the requests that wait for their turn.
	line map[*waiting]bool
	// seconds has the requests of the last 5 minutes, those of one second in each place, and since which of
	// them is the newest.
	seconds [within / time.Second]int
	newest  int64
}

func newPace() *pace { return &pace{left: burst, at: time.Now(), share: 1, most: burst, each: steady} }

// fill adds what the time since the last count has brought. mu is held.
func (p *pace) fill(now time.Time) {
	d := now.Sub(p.at).Seconds()
	if d <= 0 {
		return
	}
	p.share = min(1, p.share+d/regain.Seconds())
	p.left, p.at = min(p.most*p.share, p.left+d*p.each*p.share), now
}

// rest is told that the server wants no requests before a time.
func (p *pace) rest(until time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	p.fill(now)
	// Those that were under way at the same time get the same answer. And what went out before the last time still counts for 5 minutes, so
	// that another pause meanwhile says nothing about the half.
	if p.halved.IsZero() || now.Sub(p.halved) > within {
		p.share, p.halved = max(least, p.share/2), now
	}
	// What is spared is enough for a person who opens folders, and the rest comes one by one.
	p.left = min(p.left, p.most*p.share*spared/burst)
	if until.After(p.at) {
		p.at = until
	}
}

// ample says whether at least half of what goes out at once is left. Whoever fetches things that nobody waits for asks this before each request, and so
// leaves the other half to people.
func (p *pace) ample() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.fill(time.Now())
	return p.left >= p.most*p.share/2
}

// slept is told for how long the clock of this program stood still. The server counted that time, too.
func (p *pace) slept(stood time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if now := time.Now(); p.at.After(now) {
		p.at = p.at.Add(-stood)
	}
}

// waiting is a request that waits for its turn.
type waiting struct {
	// at is when that comes, and timer calls come then.
	at    time.Time
	timer *time.Timer
	// behind says whether nobody waits for what this brings, and gave is how many others it has let go first.
	behind func() bool
	gave   int
	// turn is closed when it may go out.
	turn chan struct{}
}

// polite is how many others a request lets go first that nobody waits for. So a program that asks without an end does not stop the uploads.
const polite = 2

// come is called when the turn of a request comes. If nobody waits for that one, and somebody does for another, the two change places. So
// requests go out at the same times as without this, and as many of them.
func (p *pace) come(w *waiting) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.line[w] {
		// It has changed places with another one meanwhile, or nobody wants it any more.
		return
	}
	if w.gave < polite && w.behind() {
		var first *waiting
		for o := range p.line {
			if o != w && (first == nil || o.at.Before(first.at)) && !o.behind() {
				first = o
			}
		}
		if first != nil {
			first.timer.Stop()
			w.at, w.gave = first.at, w.gave+1
			w.timer.Reset(time.Until(w.at))
			w = first
		}
	}
	delete(p.line, w)
	close(w.turn)
}

// wait returns after a while, or sooner if the request gets the turn of another one.
func (p *pace) wait(ctx context.Context, d time.Duration, behind func() bool) error {
	if d <= 0 {
		return ctx.Err()
	}
	w := &waiting{at: time.Now().Add(d), behind: behind, turn: make(chan struct{})}
	p.mu.Lock()
	if p.line == nil {
		p.line = map[*waiting]bool{}
	}
	p.line[w] = true
	// It cannot come before mu is free, and then all of this is there.
	w.timer = time.AfterFunc(d, func() { p.come(w) })
	p.mu.Unlock()
	select {
	case <-w.turn:
		return nil
	case <-ctx.Done():
		p.mu.Lock()
		defer p.mu.Unlock()
		w.timer.Stop()
		delete(p.line, w)
		return ctx.Err()
	}
}

// turn waits until a request may go out, and counts it. file is whether it is for what is in a file, and behind says whether nobody waits
// for it.
func (p *pace) turn(ctx context.Context, file bool, behind func() bool) error {
	p.mu.Lock()
	now := time.Now()
	p.fill(now)
	each, keep := p.each*p.share, 0.0
	if file {
		keep = p.most * p.share * spared / burst
	}
	p.left--
	// Whoever comes later finds this one counted, and waits for longer. During a pause nothing is added.
	pause := max(0, p.at.Sub(now))
	until := func(left float64) time.Duration {
		if left <= p.left {
			return 0
		}
		return pause + time.Duration((left-p.left)/each*float64(time.Second))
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
			p.turns = p.turns.Add(time.Duration(2 / each * float64(time.Second)))
		}
	}
	p.mu.Unlock()
	if err := p.wait(ctx, wait, behind); err != nil {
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
	p.fill(time.Now())
	return p.left < p.most*p.share*spared/burst
}

// Allowance is how many requests may go out at once, and when that was so. More are added with the time.
type Allowance struct {
	Left float64
	At   time.Time
	// Share is which part of all requests this program takes, and 0 means all of them. Until is there while the server wants a pause.
	Share float64   `json:",omitzero"`
	Until time.Time `json:",omitzero"`
}

// pace is one that goes on from there, at a time on the clock of the wall.
func (a Allowance) pace(now time.Time) *pace {
	p := &pace{left: a.Left, at: a.At.Round(0), share: a.Share, most: burst, each: steady}
	if p.share <= 0 || p.share > 1 {
		p.share = 1
	}
	// No program goes below that, whatever is on the disk.
	p.share = max(least, p.share)
	if a.Until.After(p.at) {
		p.at = a.Until.Round(0)
	}
	p.fill(now.Round(0))
	return p
}

// By returns how many it is at another time.
func (a Allowance) By(at time.Time) float64 { return a.pace(at).left }

// Allowance returns how many requests may go out at once now.
func (c *Server) Allowance() Allowance {
	c.pace.mu.Lock()
	defer c.pace.mu.Unlock()
	now := time.Now()
	c.pace.fill(now)
	a := Allowance{Left: c.pace.left, At: now.Round(0), Share: c.pace.share}
	if c.pace.at.After(now) {
		a.Until = c.pace.at.Round(0)
	}
	return a
}

// Resume goes on where another run of this program was. Without it, one that starts again and again would send as
// many requests each time as one may after a rest.
func (c *Server) Resume(a Allowance) {
	now := time.Now()
	was := a.pace(now)
	// A pause goes on too. The clock may have been set back since, and no pause is longer than the longest.
	rest := min(was.at.Sub(now.Round(0)), longestPause)
	if rest > 0 {
		c.mu.Lock()
		c.quietUntil = now.Add(rest)
		c.mu.Unlock()
	}
	c.pace.mu.Lock()
	defer c.pace.mu.Unlock()
	// Nobody waits for longer than from nothing.
	c.pace.left, c.pace.at, c.pace.share = min(c.pace.left, max(0, was.left)), now.Add(max(0, rest)), was.share
}

// Requests returns how many requests went to the server in the last 5 minutes, and how many this program
// lets through in that time.
func (c *Server) Requests() (lately, most int) {
	c.pace.mu.Lock()
	c.pace.fill(time.Now())
	share := c.pace.share
	c.pace.mu.Unlock()
	return c.pace.lately(), int(share * (burst + steady*within.Seconds()))
}

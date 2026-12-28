package drive

import (
	"sync"
	"time"
)

// echo is how long after some news a program lists the folder because of them, and not because of a person.
const echo = 3 * time.Second

// News is what a program does not know yet of a folder that it shows.
type News struct {
	Gone, Came, Changed []Entry
	// All is whether nobody knows what the program shows. It has to list the folder once more then.
	All bool
}

// Picture is what a program shows of a folder. It stays like that until the program hears what is another now.
type Picture struct {
	drive *Drive
	p     string
	// settles is how long the program could still be given the listing before when it asks again.
	settles time.Duration
	tell    func(News) (seen bool)
	// turn is held while something is told, so that nothing newer is told before it. It is taken before mu.
	turn sync.Mutex
	// mu guards what is below.
	mu sync.Mutex
	// entries are what the program has got, and at is when. known is whether that is so.
	entries []Entry
	at      time.Time
	known   bool
	// told is when there were news last, and due is whether somebody is about to look for some.
	told time.Time
	due  bool
}

// Picture returns one of a folder. The program gets a listing by itself, and tell passes on what is another after that. It returns whether
// a person sees it then.
func (d *Drive) Picture(p string, settles time.Duration, tell func(News) (seen bool)) *Picture {
	return &Picture{drive: d, p: p, settles: settles, tell: tell, at: time.Now()}
}

// Gave notes the listing that the program gets. It says whether the program asked for it by itself, and not because of some news. inView
// is whether the program has the folder on the screen already. That may be another window than the one that gets the listing, and so
// what is new in it is still told.
func (x *Picture) Gave(all []Entry, inView bool) bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.at = time.Now(); !inView || !x.known {
		x.entries, x.known = all, true
	}
	return time.Since(x.told) >= echo
}

// At is when the program got a listing last.
func (x *Picture) At() time.Time {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.at
}

// Look compares the picture with what is known of the folder, in a moment. It does not wait for that.
func (x *Picture) Look() {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.soon()
}

// soon is Look for one who holds mu.
func (x *Picture) soon() {
	if x.due {
		return
	}
	x.due = true
	pause := max(0, x.settles-time.Since(x.at))
	go func() {
		// Until then the program would get the listing that it has when it asks because of the news. This is no time.AfterFunc: the race
		// detector of Go 1.26 crashes when one ends in a test with a clock of its own.
		time.Sleep(pause)
		x.compare()
	}()
}

// compare tells the program what is another in the folder.
func (x *Picture) compare() {
	x.turn.Lock()
	defer x.turn.Unlock()
	x.mu.Lock()
	// Before the listing is taken: what comes after that is looked at once more.
	x.due = false
	x.mu.Unlock()
	now, is := x.drive.Shown(x.p)
	x.mu.Lock()
	if !is {
		x.mu.Unlock()
		return
	}
	if time.Since(x.at) < x.settles {
		// The program has listed it meanwhile.
		x.soon()
		x.mu.Unlock()
		return
	}
	n := News{All: !x.known}
	if x.known {
		n.Gone, n.Came, n.Changed = Difference(x.entries, now)
	}
	x.entries, x.known = now, true
	some := n.All || len(n.Gone)+len(n.Came)+len(n.Changed) > 0
	if some {
		x.told = time.Now()
	}
	x.mu.Unlock()
	if some && x.tell(n) {
		x.drive.saw(x.p, now)
	}
}

// Gone empties the picture of a folder that is not there any more, and hands on what was in it.
func (x *Picture) Gone(tell func(was []Entry)) {
	x.turn.Lock()
	defer x.turn.Unlock()
	x.mu.Lock()
	was := x.entries
	x.entries, x.told, x.known = nil, time.Now(), true
	x.mu.Unlock()
	tell(was)
}

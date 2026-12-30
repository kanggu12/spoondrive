package drive

import (
	"path"
	"slices"
	"sync"
	"time"
)

// echo is how long after some news a program lists the folder because of them, and not because of a person.
const echo = 3 * time.Second

// News is what a program does not know yet of a folder that it shows.
type News struct {
	Gone, Came, Changed []Entry
	// Ours are files that have another size or time because of a program on this computer, which writes to them or has just done so.
	Ours []Entry
	// All is whether nobody knows what the program shows. It has to list the folder once more then.
	All bool
}

// Heard is what came of some news.
type Heard struct {
	// Seen is whether a person sees them then.
	Seen bool
	// Missed are the names of those that could not be told. They are told later.
	Missed map[string]bool
}

// Picture is what a program shows of a folder. It stays like that until the program hears what is another now.
type Picture struct {
	drive *Drive
	p     string
	// settles is how long the program could still be given the listing before when it asks again.
	settles time.Duration
	tell    func(News) Heard
	// turn is held while something is told, so that nothing newer is told before it. It is taken before mu.
	turn sync.Mutex
	// mu guards what is below.
	mu sync.Mutex
	// entries are what the program has got, and at is when. known is whether that is so.
	entries []Entry
	at      time.Time
	known   bool
	// gave counts how often that was so.
	gave int
	// did is what the program knows beside that: what it was told of single names in another way. Nothing is there under a name with nil.
	did map[string]*Entry
	// told is when there were news last, and due is whether somebody is about to look for some.
	told time.Time
	due  bool
}

// Picture returns one of a folder. The program gets a listing by itself, and tell passes on what is another after that.
func (d *Drive) Picture(p string, settles time.Duration, tell func(News) Heard) *Picture {
	return &Picture{drive: d, p: p, settles: settles, tell: tell, at: time.Now()}
}

// Gave notes the listing that the program gets. It says whether the program asked for it by itself, and not because of some news. inView
// is whether the program has the folder on the screen already. That may be another window than the one that gets the listing, and so
// what is new in it is still told.
func (x *Picture) Gave(all []Entry, inView bool) bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.at = time.Now(); !inView || !x.known {
		x.entries, x.known, x.did = all, true, nil
		x.gave++
	}
	return time.Since(x.told) >= echo
}

// Follows takes over what a program knows of a folder that has another name now.
func (x *Picture) Follows(old *Picture) {
	old.mu.Lock()
	entries, known, at := old.has(), old.known, old.at
	old.mu.Unlock()
	x.mu.Lock()
	defer x.mu.Unlock()
	x.entries, x.known, x.at = entries, known, at
}

// At is when the program got a listing last.
func (x *Picture) At() time.Time {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.at
}

// Did notes that the program knows how it stands with a name now. Linux tells everybody itself of what is done on this computer.
func (x *Picture) Did(name string) {
	e, there := x.drive.Here(path.Join(x.p, name))
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.did == nil {
		x.did = map[string]*Entry{}
	}
	if x.did[name] = nil; there {
		x.did[name] = &e
	}
}

// has returns the entries of the picture. mu is held.
func (x *Picture) has() []Entry {
	if len(x.did) == 0 {
		return x.entries
	}
	all := make([]Entry, 0, len(x.entries)+len(x.did))
	for _, e := range x.entries {
		if _, did := x.did[e.Name]; !did {
			all = append(all, e)
		}
	}
	for _, e := range x.did {
		if e != nil {
			all = append(all, *e)
		}
	}
	return all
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
	was, gave := x.has(), x.gave
	if x.known {
		n.Gone, n.Came, n.Changed = Difference(was, now)
		n.Changed, n.Ours = split(was, n.Changed)
	}
	later := map[string]bool{}
	for _, some := range []*[]Entry{&n.Gone, &n.Came} {
		*some = slices.DeleteFunc(*some, func(e Entry) bool {
			// Then the window is told that the two are the same folder.
			going := e.Folder && x.drive.goes(path.Join(x.p, e.Name), false)
			if going {
				later[e.Name] = true
			}
			return going
		})
	}
	x.entries, x.known, x.did = now, true, nil
	some := n.All || len(n.Gone)+len(n.Came)+len(n.Changed)+len(n.Ours) > 0
	if some {
		x.told = time.Now()
	}
	x.mu.Unlock()
	if len(later) > 0 {
		x.missed(was, later, gave)
	}
	if !some {
		return
	}
	heard := x.tell(n)
	if len(heard.Missed) > 0 {
		x.missed(was, heard.Missed, gave)
	}
	if heard.Seen {
		x.drive.saw(x.p, slices.DeleteFunc(slices.Clone(now), func(e Entry) bool { return heard.Missed[e.Name] }))
	}
}

// missed notes what the program still has as it was before some news, so that the next look finds the same news again. gave is how many
// listings it had got by then: one that came since has all of it.
func (x *Picture) missed(was []Entry, names map[string]bool, gave int) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.gave != gave {
		return
	}
	before := map[string]*Entry{}
	for _, e := range was {
		before[e.Name] = &e
	}
	if x.did == nil {
		x.did = map[string]*Entry{}
	}
	for name := range names {
		if _, did := x.did[name]; !did {
			x.did[name] = before[name]
		}
	}
}

// Gone empties the picture of a folder that is not there any more, and hands on what was in it.
func (x *Picture) Gone(tell func(was []Entry)) {
	x.turn.Lock()
	defer x.turn.Unlock()
	x.mu.Lock()
	was := x.has()
	x.entries, x.told, x.known, x.did = nil, time.Now(), true, nil
	x.mu.Unlock()
	tell(was)
}

// split takes those out of the changed files that a program on this computer writes to, and those that SharePoint has as they were written
// here. Their time is another one then.
func split(was, changed []Entry) (theirs, ours []Entry) {
	if len(changed) == 0 {
		return nil, nil
	}
	before := map[string]Entry{}
	for _, e := range was {
		if e.draft != nil {
			before[e.Name] = e
		}
	}
	for _, e := range changed {
		if o, there := before[e.Name]; e.draft != nil || there && o.Size == e.Size {
			ours = append(ours, e)
		} else {
			theirs = append(theirs, e)
		}
	}
	return theirs, ours
}

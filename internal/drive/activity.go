package drive

import (
	"maps"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	// shown is how long a file stays in the activity after its last read.
	shown = 60 * time.Second
	// manyFiles is how many files the activity remembers at the most.
	manyFiles = 500
	// steady is the time over which a speed is taken. Over less it jumps with every request.
	steady = 5
)

// Activity is what is read from a library: how fast, which files, and which parts of them.
type Activity struct {
	mu sync.Mutex
	// seconds holds the bytes that came from the server in each of the last seconds.
	seconds [steady + 1]struct {
		at    int64
		bytes int64
	}
	last               time.Time
	fromServer, fromPC int64
	files              map[string]*reading
}

// reading is one version of a file that is or was open.
type reading struct {
	size  int64
	parts Parts
	// programs says how often each program has it open.
	programs map[string]int
	last     time.Time
	received int64
}

// Parts says for each part of a file, in order, whether it is here.
type Parts []bool

// MarshalJSON writes a 1 or a 0 for each part. A list of words would be a page long.
func (p Parts) MarshalJSON() ([]byte, error) {
	out := make([]byte, 0, len(p)+2)
	out = append(out, '"')
	for _, here := range p {
		if here {
			out = append(out, '1')
		} else {
			out = append(out, '0')
		}
	}
	return append(out, '"'), nil
}

// UnmarshalJSON reads what MarshalJSON wrote.
func (p *Parts) UnmarshalJSON(data []byte) error {
	*p = nil
	for _, c := range strings.Trim(string(data), `"`) {
		*p = append(*p, c == '1')
	}
	return nil
}

// Reading is a file in the activity as it is told to others.
type Reading struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
	// Parts says for each part of the file, in order, whether it was read.
	Parts Parts `json:"parts"`
	// Have is how many bytes of it were read, and Received how many of them came from the server.
	Have     int64 `json:"have"`
	Received int64 `json:"received"`
	// Programs are those that have it open.
	Programs []string  `json:"programs"`
	Last     time.Time `json:"last"`
}

// Pace is the activity of a library in numbers.
type Pace struct {
	// Speed is in bytes a second, from the server.
	Speed int64     `json:"speed"`
	Last  time.Time `json:"last,omitzero"`
	// FromServer and FromPC are the bytes since the drive was started.
	FromServer int64 `json:"from_server"`
	FromPC     int64 `json:"from_pc"`
}

func newActivity() *Activity { return &Activity{files: map[string]*reading{}} }

// got notes that a part of a file is here.
func (a *Activity) got(k blockKey, n int64, fromServer bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	a.last = now
	if fromServer {
		a.fromServer += n
		s := &a.seconds[now.Unix()%int64(len(a.seconds))]
		if s.at != now.Unix() {
			s.at, s.bytes = now.Unix(), 0
		}
		s.bytes += n
	} else {
		a.fromPC += n
	}
	r := a.files[k.path]
	// Another version of the file may be the one that is open by now.
	if r == nil || int(k.index) >= len(r.parts) {
		return
	}
	r.parts[k.index] = true
	r.last = now
	if fromServer {
		r.received += n
	}
}

// Opened notes that a program opened a file. The function it returns notes that it was closed.
func (a *Activity) Opened(p string, size int64, program string) (closed func()) {
	a.mu.Lock()
	defer a.mu.Unlock()
	r := a.files[p]
	if r == nil || r.size != size {
		a.makeRoom()
		r = &reading{size: size, parts: make(Parts, (size+blockSize-1)/blockSize), programs: map[string]int{}}
		a.files[p] = r
	}
	r.programs[program]++
	r.last = time.Now()
	return sync.OnceFunc(func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		if r.programs[program]--; r.programs[program] == 0 {
			delete(r.programs, program)
		}
	})
}

// makeRoom forgets the older half of the files that nobody has open, when there are many. A program
// that goes through a library opens more of them in a minute than anybody looks at. mu is held.
func (a *Activity) makeRoom() {
	if len(a.files) < manyFiles {
		return
	}
	var closed []time.Time
	for _, r := range a.files {
		if len(r.programs) == 0 {
			closed = append(closed, r.last)
		}
	}
	if len(closed) == 0 {
		return
	}
	slices.SortFunc(closed, time.Time.Compare)
	middle := closed[len(closed)/2]
	for p, r := range a.files {
		if len(r.programs) == 0 && !r.last.After(middle) {
			delete(a.files, p)
		}
	}
}

// Pace returns the numbers.
func (a *Activity) Pace() Pace {
	a.mu.Lock()
	defer a.mu.Unlock()
	p := Pace{Last: a.last, FromServer: a.fromServer, FromPC: a.fromPC}
	now := time.Now().Unix()
	for _, s := range a.seconds {
		// The second that is still running would pull the speed down.
		if s.at < now && s.at >= now-steady {
			p.Speed += s.bytes
		}
	}
	p.Speed /= steady
	return p
}

// Readings returns the files that are open or were read in the last minute, the newest first.
// Files of which nothing was read are left out: a file manager opens many to look at their kind.
func (a *Activity) Readings() []Reading {
	a.mu.Lock()
	defer a.mu.Unlock()
	var all []Reading
	for p, r := range a.files {
		if time.Since(r.last) > shown && len(r.programs) == 0 || !slices.Contains(r.parts, true) {
			continue
		}
		have := int64(0)
		for i, here := range r.parts {
			if here {
				have += min(blockSize, r.size-int64(i)*blockSize)
			}
		}
		all = append(all, Reading{Path: p, Size: r.size, Parts: slices.Clone(r.parts), Have: have, Received: r.received,
			Programs: slices.AppendSeq([]string{}, maps.Keys(r.programs)), Last: r.last})
		slices.Sort(all[len(all)-1].Programs)
	}
	slices.SortFunc(all, func(x, y Reading) int {
		if c := y.Last.Compare(x.Last); c != 0 {
			return c
		}
		return strings.Compare(x.Path, y.Path)
	})
	return all
}

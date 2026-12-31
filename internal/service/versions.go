package service

import (
	"encoding/json"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kanggu12/spoondrive/internal/config"
	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/place"
	"github.com/kanggu12/spoondrive/internal/system"
)

// Conflict is a file that somebody else changed at the same time as somebody here, so that there are two versions of it.
type Conflict struct {
	// Path is the one that has the name, and Yours the one from here, both with the name of the library in front.
	Path  string    `json:"path"`
	Yours string    `json:"yours"`
	Since time.Time `json:"since"`
}

const (
	// remembered is how long the status has a file with two versions, unless one of them goes before that.
	remembered = 14 * 24 * time.Hour
	// mostConflicts is how many of them it has at most, the newest.
	mostConflicts = 100
)

// pair is a conflict in a library, as the disk has it.
type pair struct {
	Library string
	// Path is in the library, and Yours is a name next to it.
	Path, Yours string
	Since       time.Time
}

// pairs are the conflicts of all libraries. A notification is easy to miss, and nothing else says that there are two versions.
type pairs struct {
	path string
	mu   sync.Mutex
	all  []pair
	// writes has one at a time write them down, and behind are all that do or are about to.
	writes sync.Mutex
	behind sync.WaitGroup
}

// openPairs reads what the last run knew. If that is damaged, there is nothing to say about old ones.
func openPairs(at string) *pairs {
	p := &pairs{path: at}
	if data, err := system.ReadFile(at); err == nil {
		_ = json.Unmarshal(data, &p.all)
	}
	return p
}

// add notes one. The engine calls it with a lock, so it does not wait for the disk.
func (p *pairs) add(one pair) {
	p.mu.Lock()
	p.all = append(p.all, one)
	p.all = p.all[max(0, len(p.all)-mostConflicts):]
	p.mu.Unlock()
	p.behind.Go(p.write)
}

// follow has those in a folder be where that is now, after somebody else has given it another name.
func (p *pairs) follow(library, was, now string) {
	p.mu.Lock()
	news := false
	for i, one := range p.all {
		if rest, in := strings.CutPrefix(one.Path, was+"/"); in && one.Library == library {
			p.all[i].Path, news = now+"/"+rest, true
		}
	}
	p.mu.Unlock()
	if news {
		p.behind.Go(p.write)
	}
}

func (p *pairs) write() {
	p.writes.Lock()
	defer p.writes.Unlock()
	p.mu.Lock()
	data, err := json.Marshal(p.all)
	p.mu.Unlock()
	if err == nil {
		// If this fails, the status has them until the drive ends.
		_ = place.Write(p.path, data)
	}
}

// still returns those that are of use. there says whether both files are there, as far as anybody knows without asking the server.
func (p *pairs) still(now time.Time, there func(pair) bool) []pair {
	p.mu.Lock()
	all := slices.Clone(p.all)
	p.mu.Unlock()
	// The engine adds one with its own lock held, and there asks the engine. With both locks they would wait for each other for ever.
	var over []pair
	for _, one := range all {
		if now.Sub(one.Since) > remembered || !there(one) {
			over = append(over, one)
		}
	}
	is := func(one pair) bool { return slices.Contains(over, one) }
	if len(over) > 0 {
		p.mu.Lock()
		p.all = slices.DeleteFunc(p.all, is)
		p.mu.Unlock()
		p.behind.Go(p.write)
	}
	return slices.DeleteFunc(all, is)
}

// Conflicts returns what the last run of the drive knew, for the time while none runs.
func Conflicts(p place.Places, c config.Config) []Conflict {
	return named(c, openPairs(p.Conflicts()).still(time.Now(), func(pair) bool { return true }))
}

// named gives them the names that their libraries have now, the newest first. Those of libraries that are off are left out.
func named(c config.Config, all []pair) (some []Conflict) {
	for _, one := range slices.Backward(all) {
		if at := slices.IndexFunc(c.On, func(l config.Library) bool { return l.ID() == one.Library }); at >= 0 {
			p := path.Join(c.On[at].Name, one.Path)
			some = append(some, Conflict{Path: p, Yours: path.Join(path.Dir(p), one.Yours), Since: seconds(one.Since)})
		}
	}
	return some
}

// conflicts are those that the status has. mu is held.
func (s *service) conflicts() []Conflict {
	return named(s.config, s.pairs.still(time.Now(), func(one pair) bool {
		d := s.drives[one.Library]
		if d == nil {
			return true
		}
		folder := path.Dir(one.Path)
		if folder == "." {
			folder = ""
		}
		entries, known := d.Shown(folder)
		has := func(name string) bool {
			return slices.ContainsFunc(entries, func(e drive.Entry) bool { return e.Name == name })
		}
		// A listing from before the copy arrived has what is here put over it, so the copy is in there from the start.
		return !known || has(one.Yours) && has(path.Base(one.Path))
	}))
}

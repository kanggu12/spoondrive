package drive

import (
	"context"
	"fmt"
	"math/rand/v2"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// city is a large library behind the limit of Microsoft: so many requests at once, and after that four in a second.
type city struct {
	mu    sync.Mutex
	in    map[string][]Entry
	items []Item
	tag   map[int64]string
	since time.Time
	each  time.Duration
	left  float64
	at    time.Time
	// lists, tags and all count the requests.
	lists, tags, all int
}

// newCity makes one with so many folders of ten files each, ten folders in each of those above. The files came there in the order of the
// folders, or the folders one after another in any order.
func newCity(folders int, mixed bool, each time.Duration) *city {
	c := &city{in: map[string][]Entry{}, tag: map[int64]string{}, since: time.Now().Add(-time.Hour).UTC().Truncate(time.Second), each: each, left: 1200, at: time.Now()}
	id := int64(0)
	order := make([]int, folders)
	for i := range order {
		order[i] = i
	}
	if mixed {
		rand.New(rand.NewPCG(1, 2)).Shuffle(folders, func(i, j int) { order[i], order[j] = order[j], order[i] })
	}
	above := map[string]bool{}
	for _, i := range order {
		up := fmt.Sprintf("%04d", i/10)
		p := path.Join(up, strconv.Itoa(i%10))
		for _, q := range []string{up, p} {
			if !above[q] {
				above[q] = true
				id++
				c.items = append(c.items, Item{ID: id, Path: q, Folder: true, Revision: 1})
				c.in[parent(q)] = append(c.in[parent(q)], Entry{Name: path.Base(q), Folder: true})
			}
		}
		for n := range 10 {
			id++
			name := strconv.Itoa(n) + ".txt"
			c.tag[id] = fmt.Sprintf(`"{%d},1"`, id)
			c.items = append(c.items, Item{ID: id, Path: path.Join(p, name), Size: 100, Modified: c.since, Revision: 1})
			c.in[p] = append(c.in[p], Entry{Name: name, Size: 100, Modified: c.since, ETag: c.tag[id]})
		}
	}
	for _, all := range c.in {
		slices.SortFunc(all, func(a, b Entry) int { return strings.Compare(a.Name, b.Name) })
	}
	return c
}

// turn waits as the pace of the server does.
func (c *city) turn(n *int, took time.Duration) {
	c.mu.Lock()
	*n++
	now := time.Now()
	c.left, c.at = min(1200, c.left+4*now.Sub(c.at).Seconds())-1, now
	wait := max(0, -c.left/4)
	c.mu.Unlock()
	time.Sleep(time.Duration(wait*float64(time.Second)) + took)
}

func (c *city) Thin() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.left+4*time.Since(c.at).Seconds() < 1
}

func (c *city) List(_ context.Context, folder string) ([]Entry, error) {
	c.turn(&c.lists, 150*time.Millisecond)
	return slices.Clone(c.in[folder]), nil
}

func (c *city) Read(context.Context, string, int64, int64) ([]byte, Version, error) {
	return nil, Version{}, ErrNotFound
}

func (c *city) Mark(context.Context) (Mark, error) {
	c.turn(&c.all, 200*time.Millisecond)
	return Mark{len(c.items), c.since, c.since, time.Now().Truncate(time.Second)}, nil
}

func (c *city) All(_ context.Context, part func([]Item)) error {
	for some := range slices.Chunk(c.items, 5000) {
		c.turn(&c.all, 3500*time.Millisecond)
		part(slices.Clone(some))
	}
	return nil
}

func (c *city) Tags(_ context.Context, first, last int64) (map[int64]Item, error) {
	c.turn(&c.tags, 100*time.Millisecond+time.Duration(last-first+1)*c.each)
	tags := map[int64]Item{}
	for id := first; id <= last; id++ {
		if one := c.items[id-1]; !one.Folder {
			one.Tag = c.tag[id]
			tags[id] = one
		}
	}
	return tags, nil
}

// TestFirstWalk goes through all folders of a large library that nobody has opened before, as ls -lR does. The names are here soon, and
// the tags of the files take long. So each folder is taken out of the index as soon as its own files have theirs, and what a listing
// says of them is not asked for once more.
func TestFirstWalk(t *testing.T) {
	for _, one := range []struct {
		folders int
		mixed   bool
		each    time.Duration
		// most is how long it may take. With all of the tags first it was 43, 181 and 263 seconds.
		most time.Duration
	}{
		{1000, false, 2500 * time.Microsecond, 38 * time.Second},
		{2000, true, 2500 * time.Microsecond, 100 * time.Second},
		{2000, true, 8 * time.Millisecond, 170 * time.Second},
	} {
		synctest.Test(t, func(t *testing.T) {
			c := newCity(one.folders, one.mixed, one.each)
			d := New(c, NewMemory(64<<20), nil, "x")
			files := 0
			var walk func(p string)
			walk = func(p string) {
				all, err := d.List(t.Context(), p)
				if err != nil || !slices.Equal(all, c.in[p]) {
					t.Fatalf("%s: %v, %v", p, all, err)
				}
				for _, e := range all {
					if e.Folder {
						walk(path.Join(p, e.Name))
					} else {
						files++
					}
				}
			}
			start := time.Now()
			walk("")
			took := time.Since(start)
			c.mu.Lock()
			t.Logf("%+v: %v, %d listings, %d requests for tags", one, took, c.lists, c.tags)
			if took > one.most || files != 10*one.folders || c.lists+c.tags > one.folders {
				t.Errorf("%d files took %v", files, took)
			}
			c.mu.Unlock()
			// All of the tags are here in the end, and nobody asks for more than fit.
			time.Sleep(time.Minute)
			walk("")
			time.Sleep(time.Minute)
			c.mu.Lock()
			defer c.mu.Unlock()
			d.index.mu.Lock()
			defer d.index.mu.Unlock()
			if have := d.index.have; have.untagged != 0 || d.index.came != nil || c.tags > len(c.items)/tagged+1 {
				t.Errorf("%d files without a tag after %d requests", have.untagged, c.tags)
			}
		})
	}
}

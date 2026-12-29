package drive

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// town is a remote that can be counted. Every answer takes a while, as from a real one.
type town struct {
	mu               sync.Mutex
	items            map[string]Item
	version          map[int64]int
	changed, deleted time.Time
	last             int64
	fail             error
	// lists, marks, all and tags count the requests.
	lists, marks, all, tags int
	// long is how much longer a census takes, and noCensus and noTags are why there is none, or no tags.
	long             time.Duration
	noCensus, noTags error
}

func newTown() *town { return &town{items: map[string]Item{}, version: map[int64]int{}} }

// put places a file, or a new version of it, with the folders above it.
func (w *town) put(p string, size int64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for at := parent(p); at != ""; at = parent(at) {
		if _, there := w.items[at]; !there {
			w.last++
			w.items[at] = Item{ID: w.last, Path: at, Folder: true, Revision: 1}
		}
	}
	i, there := w.items[p]
	if !there {
		w.last++
		i.ID = w.last
	}
	i.Path, i.Size, i.Modified, i.Revision = p, size, time.Now().UTC().Truncate(time.Second), i.Revision+1
	w.items[p], w.changed = i, time.Now()
	w.version[i.ID]++
}

func (w *town) remove(p string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.items, p)
	w.deleted = time.Now()
}

func (w *town) broken(err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.fail = err
}

// counts returns the requests since the last call: for listings, marks, censuses and tags.
func (w *town) counts() [4]int {
	w.mu.Lock()
	defer w.mu.Unlock()
	was := [4]int{w.lists, w.marks, w.all, w.tags}
	w.lists, w.marks, w.all, w.tags = 0, 0, 0, 0
	return was
}

func (w *town) answer(n *int, took time.Duration) error {
	time.Sleep(took)
	w.mu.Lock()
	defer w.mu.Unlock()
	*n++
	return w.fail
}

func (w *town) tag(i Item) string { return fmt.Sprintf(`"{%d},%d"`, i.ID, w.version[i.ID]) }

func (w *town) List(_ context.Context, folder string) ([]Entry, error) {
	if err := w.answer(&w.lists, 800*time.Millisecond); err != nil {
		return nil, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.in(folder)
}

// in returns what is in a folder. mu is held.
func (w *town) in(folder string) (all []Entry, _ error) {
	if _, there := w.items[folder]; folder != "" && !there {
		return nil, ErrNotFound
	}
	for _, p := range slices.Sorted(maps.Keys(w.items)) {
		if i := w.items[p]; parent(p) == folder {
			e := Entry{Name: path.Base(p), Folder: i.Folder}
			if !i.Folder {
				e.Size, e.Modified, e.ETag = i.Size, i.Modified, w.tag(i)
			}
			all = append(all, e)
		}
	}
	return all, nil
}

func (w *town) Read(context.Context, string, int64, int64) ([]byte, Version, error) {
	return nil, Version{}, ErrNotFound
}

func (w *town) Mark(context.Context) (Mark, error) {
	if err := w.answer(&w.marks, 200*time.Millisecond); err != nil {
		return Mark{}, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return Mark{len(w.items), w.changed.Truncate(time.Second), w.deleted.Truncate(time.Second), time.Now().Truncate(time.Second)}, nil
}

func (w *town) All(_ context.Context, part func([]Item)) error {
	if err := w.answer(&w.all, 3*time.Second); err != nil {
		return err
	}
	w.mu.Lock()
	all := slices.Collect(maps.Values(w.items))
	w.mu.Unlock()
	slices.SortFunc(all, func(a, b Item) int { return int(a.ID - b.ID) })
	for some := range slices.Chunk(all, 50) {
		part(some)
	}
	time.Sleep(w.long)
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.noCensus
}

func (w *town) Tags(_ context.Context, first, last int64) (map[int64]Item, error) {
	if err := cmp.Or(w.answer(&w.tags, time.Second), w.noTags); err != nil {
		return nil, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	tags := map[int64]Item{}
	for _, i := range w.items {
		if i.ID >= first && i.ID <= last && !i.Folder {
			i.Tag = w.tag(i)
			tags[i.ID] = i
		}
	}
	return tags, nil
}

// found are the paths that a search brings, in order.
func found(x *Index, q Query) (all []string) {
	x.Find(q, func(h Hit) bool { all = append(all, h.Path); return true })
	slices.Sort(all)
	return all
}

// index waits for an index that is true now.
func index(t *testing.T, d *Drive) *Index {
	t.Helper()
	x, _, err := d.Index(t.Context(), time.Minute)
	if err != nil || x == nil {
		t.Fatalf("no index: %v", err)
	}
	return x
}

// mac is 회의/회의록 café.docx as a Mac writes it: every letter by itself, and the accent after its letter.
const mac = "\u1112\u116c\u110b\u1174/\u1112\u116c\u110b\u1174\u1105\u1169\u11a8 cafe\u0301.docx"

func TestFind(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newTown()
		w.put("2026/Budget.xlsx", 10)
		w.put("Budget/2026 plan.docx", 200)
		w.put("Budget/old/notes.TXT", 3000)
		w.put(mac, 50)
		w.put("README", 5)
		w.put("[b] draft.txt", 20)
		time.Sleep(48 * time.Hour)
		w.put("Budget/today.docx", 70)
		time.Sleep(time.Minute)
		x := index(t, New(w, NewMemory(1<<20), nil, "x"))
		for _, c := range []struct {
			q    Query
			want string
		}{
			{Query{}, "2026|2026/Budget.xlsx|Budget|Budget/2026 plan.docx|Budget/old|Budget/old/notes.TXT|Budget/today.docx|README|[b] draft.txt|" + path.Dir(mac) + "|" + mac},
			// Not everything in a folder that is called like this, but what is called so itself.
			{Query{Words: []string{"budget"}}, "2026/Budget.xlsx|Budget"},
			{Query{Words: []string{"budget 2026"}}, "2026/Budget.xlsx|Budget/2026 plan.docx"},
			{Query{Words: []string{"2026", "BUDGET"}}, "2026/Budget.xlsx|Budget/2026 plan.docx"},
			{Query{Words: []string{"회의록"}}, mac},
			{Query{Words: []string{"CAFÉ"}}, mac},
			{Query{Words: []string{"*.docx"}}, "Budget/2026 plan.docx|Budget/today.docx|" + mac},
			{Query{Words: []string{"*.docx", "plan"}}, "Budget/2026 plan.docx"},
			{Query{Words: []string{"nothing"}}, ""},
			// Only the star and the question mark stand for something else.
			{Query{Words: []string{"[b]*"}}, "[b] draft.txt"},
			{Query{Words: []string{"?b]*.TXT"}}, "[b] draft.txt"},
			{Query{In: "Budget"}, "Budget/2026 plan.docx|Budget/old|Budget/old/notes.TXT|Budget/today.docx"},
			{Query{In: "Budget", Here: true}, "Budget/2026 plan.docx|Budget/old|Budget/today.docx"},
			{Query{Here: true}, "2026|Budget|README|[b] draft.txt|" + path.Dir(mac)},
			// The beginning of its name is no folder.
			{Query{In: "Bud"}, ""},
			{Query{Kinds: []string{"txt", ".XLSX"}}, "2026/Budget.xlsx|Budget/old/notes.TXT|[b] draft.txt"},
			{Query{Kinds: []string{"folder"}}, "2026|Budget|Budget/old|" + path.Dir(mac)},
			{Query{Kinds: []string{"file"}, In: "Budget/old"}, "Budget/old/notes.TXT"},
			{Query{After: time.Now().Add(-time.Hour)}, "Budget/today.docx"},
			{Query{Before: time.Now().Add(-time.Hour), In: "Budget"}, "Budget/2026 plan.docx|Budget/old/notes.TXT"},
			{Query{Least: 100}, "Budget/2026 plan.docx|Budget/old/notes.TXT"},
			{Query{Most: 10}, "2026/Budget.xlsx|README"},
		} {
			if got := strings.Join(found(x, c.q), "|"); got != c.want {
				t.Errorf("%+v:\n got %s\nwant %s", c.q, got, c.want)
			}
		}
		n := 0
		x.Find(Query{}, func(Hit) bool { n++; return n < 3 })
		if n != 3 {
			t.Errorf("it went on after the end: %d", n)
		}
	})
}

func TestRank(t *testing.T) {
	names := []string{"budget.xlsx", "budget 2026.xlsx", "my budget.xlsx", "subbudget.xlsx"}
	for i := range len(names) - 1 {
		if a, b := rank(names[i], []string{"budget"}), rank(names[i+1], []string{"budget"}); a <= b {
			t.Errorf("%s (%d) does not come before %s (%d)", names[i], a, names[i+1], b)
		}
	}
}

// TestIndexInAStorm has a program go through many folders. The first ones come from the server, and once the
// index is there no more do, and it says what the server says.
func TestIndexInAStorm(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newTown()
		for i := range 700 {
			w.put(fmt.Sprintf("folder %02d/sub %d/file %d.docx", i%70, i%3, i), int64(i))
		}
		w.put("top.txt", 1)
		time.Sleep(time.Minute)
		copies, err := OpenCopies(t.TempDir(), 1<<30)
		if err != nil {
			t.Fatal(err)
		}
		d := New(w, NewMemory(1<<20), copies, "x")
		var walk func(p string, look func(p string, all []Entry))
		walk = func(p string, look func(string, []Entry)) {
			all, err := d.List(t.Context(), p)
			if err != nil {
				t.Fatalf("%q: %v", p, err)
			}
			look(p, all)
			for _, e := range all {
				if e.Folder {
					walk(path.Join(p, e.Name), look)
				}
			}
		}
		n := 0
		walk("", func(string, []Entry) { n++ })
		first := w.counts()
		// 1 for the library, 70, and 3 in each.
		if n != 281 || first[2] != 1 || first[3] == 0 || first[3] > 5 {
			t.Errorf("the first walk: %d folders with %v requests", n, first)
		}
		// A day later nothing is in memory any more and all listings on the disk are old.
		synctest.Wait()
		time.Sleep(24 * time.Hour)
		d.Rest()
		began := time.Now()
		var differ []string
		walk("", func(p string, all []Entry) {
			w.mu.Lock()
			defer w.mu.Unlock()
			for _, e := range all {
				i, there := w.items[path.Join(p, e.Name)]
				if !there || i.Folder != e.Folder || !e.Folder && (i.Size != e.Size || !i.Modified.Equal(e.Modified) || w.tag(i) != e.ETag) {
					differ = append(differ, path.Join(p, e.Name))
				}
			}
		})
		if len(differ) > 0 {
			t.Errorf("not what the server says: %q", differ[:min(5, len(differ))])
		}
		synctest.Wait()
		time.Sleep(10 * time.Second)
		if c := w.counts(); c[0] > 25 || c[2] > 1 || c[3] > 0 {
			t.Errorf("the walk a day later: %v requests in %v", c, time.Since(began))
		}
		// Somebody who opens one folder gets it from the server.
		time.Sleep(time.Hour)
		if _, err := d.List(t.Context(), "folder 07"); err != nil {
			t.Error(err)
		}
		synctest.Wait()
		time.Sleep(5 * time.Second)
		if c := w.counts(); c != [4]int{1, 0, 0, 0} {
			t.Errorf("one folder: %v", c)
		}
	})
}

// TestIndexKeepsUp changes the library in every way, and looks each time for what is there and what is not.
func TestIndexKeepsUp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newTown()
		w.put("a/one.txt", 1)
		w.put("a/two.txt", 2)
		time.Sleep(time.Minute)
		d := New(w, NewMemory(1<<20), nil, "x")
		index(t, d)
		if c := w.counts(); c != [4]int{0, 1, 1, 0} {
			t.Errorf("the first time: %v", c)
		}
		// Within half a minute nobody asks at all, and after that only whether something changed.
		index(t, d)
		if c := w.counts(); c != [4]int{} {
			t.Errorf("at once again: %v", c)
		}
		time.Sleep(time.Minute)
		index(t, d)
		if c := w.counts(); c != [4]int{0, 1, 0, 0} {
			t.Errorf("a minute later: %v", c)
		}
		w.put("b/three.txt", 3)
		w.remove("a/two.txt")
		time.Sleep(time.Minute)
		if got := strings.Join(found(index(t, d), Query{Kinds: []string{"file"}}), "|"); got != "a/one.txt|b/three.txt" {
			t.Errorf("after a change: %s", got)
		}
		w.counts()
		// Two changes in the same second leave the mark as it is after the first.
		time.Sleep(time.Minute - time.Duration(time.Now().Nanosecond()))
		w.put("c.txt", 1)
		x := index(t, d)
		w.put("d.txt", 1)
		w.mu.Lock()
		w.changed = x.mark.Changed
		delete(w.items, "a/one.txt")
		w.mu.Unlock()
		time.Sleep(time.Minute)
		if got := strings.Join(found(index(t, d), Query{Kinds: []string{"file"}}), "|"); got != "b/three.txt|c.txt|d.txt" {
			t.Errorf("after two changes in one second: %s", got)
		}
		// Something moves and no mark tells of it. Whoever asks gets an answer at once, and the next one is right.
		time.Sleep(10 * time.Minute)
		w.mu.Lock()
		i := w.items["d.txt"]
		delete(w.items, "d.txt")
		i.Path = "b/moved.txt"
		w.items[i.Path] = i
		w.mu.Unlock()
		began := time.Now()
		index(t, d)
		if took := time.Since(began); took > time.Second {
			t.Errorf("it took %v", took)
		}
		time.Sleep(time.Minute)
		if got := strings.Join(found(index(t, d), Query{Words: []string{"moved"}}), "|"); got != "b/moved.txt" {
			t.Errorf("after a move: %q", got)
		}
	})
}

// TestIndexWhileTheServerIsAway has the index from before, and says why there is no newer one.
func TestIndexWhileTheServerIsAway(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newTown()
		w.put("a.txt", 1)
		time.Sleep(time.Minute)
		copies, err := OpenCopies(t.TempDir(), 1<<30)
		if err != nil {
			t.Fatal(err)
		}
		d := New(w, NewMemory(1<<20), copies, "x")
		w.broken(ErrOffline)
		if x, _, err := d.Index(t.Context(), time.Minute); x != nil || !errors.Is(err, ErrOffline) {
			t.Errorf("with none before: %v %v", x, err)
		}
		// Many who ask are no more requests than one.
		for range 20 {
			d.Index(t.Context(), time.Minute)
		}
		if c := w.counts(); c[1] != 1 {
			t.Errorf("%v requests to a server that is away", c)
		}
		w.broken(nil)
		time.Sleep(time.Minute)
		index(t, d)
		synctest.Wait()
		when := time.Now()
		w.broken(ErrSignedOut)
		time.Sleep(time.Hour)
		d.Rest()
		// The service starts again, and has it from the disk.
		again := New(w, NewMemory(1<<20), copies, "x")
		for _, d := range []*Drive{d, again} {
			x, at, err := d.Index(t.Context(), time.Minute)
			if x == nil || !errors.Is(err, ErrSignedOut) || when.Sub(at) > 10*time.Second || at.After(when) {
				t.Errorf("the one from before: %v %v %v", x, at, err)
			}
		}
		// Whoever signs out takes it along.
		again.Close()
		copies.Drop("x\x00index")
		w.broken(nil)
		if d := New(w, NewMemory(1<<20), copies, "x"); index(t, d).Len() != 1 {
			t.Error("not made anew")
		}
		synctest.Wait()
	})
}

// TestIndexIsNotTooLarge asks for no census of a library that is.
func TestIndexIsNotTooLarge(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := &crowd{town: newTown()}
		d := New(w, NewMemory(1<<20), nil, "x")
		if _, _, err := d.Index(t.Context(), time.Minute); !errors.Is(err, ErrTooMany) {
			t.Errorf("%v", err)
		}
		if c := w.counts(); c[2] != 0 {
			t.Errorf("%v", c)
		}
	})
}

type crowd struct{ *town }

func (c *crowd) Mark(ctx context.Context) (Mark, error) {
	m, err := c.town.Mark(ctx)
	m.Items = mostItems + 1
	return m, err
}

// TestAWrongIndexIsNotAskedAgain has a file move without any mark. Whoever runs into that gets the folder
// from the server from then on.
func TestAWrongIndexIsNotAskedAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newTown()
		for i := range 30 {
			w.put(fmt.Sprintf("%02d/file.txt", i), 5)
		}
		time.Sleep(time.Minute)
		d := New(w, NewMemory(1<<20), nil, "x")
		storm := func() {
			for i := range 30 {
				d.List(t.Context(), fmt.Sprintf("%02d", i))
			}
			synctest.Wait()
			time.Sleep(20 * time.Second)
			synctest.Wait()
		}
		storm()
		storm()
		w.mu.Lock()
		i := w.items["07/file.txt"]
		delete(w.items, i.Path)
		i.Path = "08/other.txt"
		w.items[i.Path] = i
		w.mu.Unlock()
		d.forget("07/file.txt")
		w.counts()
		for i := range 12 {
			d.mu.Lock()
			clear(d.folders)
			d.mu.Unlock()
			if all, err := d.List(t.Context(), "07"); err != nil || len(all) != 0 {
				t.Fatalf("time %d: %v %v", i, all, err)
			}
		}
		if c := w.counts(); c[0] != 12 {
			t.Errorf("%v", c)
		}
		time.Sleep(time.Minute)
	})
}

// TestClosedWhileItIsMade leaves nothing behind of a library that somebody signed out of meanwhile.
func TestClosedWhileItIsMade(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newTown()
		w.put("a.txt", 1)
		time.Sleep(time.Minute)
		copies, err := OpenCopies(t.TempDir(), 1<<30)
		if err != nil {
			t.Fatal(err)
		}
		d := New(w, NewMemory(1<<20), copies, "x")
		if x, _, err := d.Index(t.Context(), time.Second); x != nil || err != nil {
			t.Errorf("it is there already: %v %v", x, err)
		}
		if done, of := d.Making(); done != 0 || of != 1 {
			t.Errorf("%d of %d", done, of)
		}
		d.Close()
		time.Sleep(time.Minute)
		synctest.Wait()
		if d.index.have != nil || copies.Has("x\x00index") {
			t.Error("something stayed")
		}
	})
}

func BenchmarkFind(b *testing.B) {
	var items []Item
	for i := range 100_000 {
		items = append(items, Item{ID: int64(i), Path: fmt.Sprintf("Team %d/Project %d/Report %d for the customer.docx", i%40, i%2000, i), Size: int64(i), Modified: time.Unix(int64(i), 0)})
	}
	x := newIndex(Mark{}, time.Now(), items, nil)
	b.Run("words", func(b *testing.B) {
		for b.Loop() {
			n := 0
			x.Find(Query{Words: []string{"project 77", "customer"}}, func(Hit) bool { n++; return true })
		}
	})
	b.Run("make", func(b *testing.B) {
		for b.Loop() {
			newIndex(Mark{}, time.Now(), slices.Clone(items), x)
		}
	})
	data, _ := x.encode(time.Now(), 0)
	b.Logf("%d bytes on the disk", len(data))
	b.Run("load", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			decode(data)
		}
	})
}

// folders makes a library with a file in each of so many folders, which nobody has changed for a while.
func folders(n int) *town {
	w := newTown()
	for i := range n {
		w.put(fmt.Sprintf("%03d/file.txt", i), 5)
	}
	time.Sleep(time.Minute)
	return w
}

// TestWhoeverDoesNotWaitHearsHowOldItIs asks for less time than the server takes.
func TestWhoeverDoesNotWaitHearsHowOldItIs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := folders(3)
		d := New(w, NewMemory(1<<20), nil, "x")
		index(t, d)
		time.Sleep(24 * time.Hour)
		w.put("new.txt", 1)
		x, at, err := d.Index(t.Context(), 100*time.Millisecond)
		if x == nil || !errors.Is(err, ErrNoAnswer) || time.Since(at) < 24*time.Hour {
			t.Errorf("before the mark is here: %v %v", time.Since(at), err)
		}
		if x, _, err = d.Index(t.Context(), time.Second); x == nil || !errors.Is(err, ErrMaking) {
			t.Errorf("before the census is: %v", err)
		}
		if len(found(index(t, d), Query{Words: []string{"new"}})) != 1 {
			t.Error("the new one is not in it")
		}
	})
}

// TestNoTags has a server that does not send any. A program that goes through all folders does not make it many
// requests.
func TestNoTags(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := folders(100)
		w.noTags = errors.New("HTTP 500")
		d := New(w, NewMemory(1<<20), nil, "x")
		all := func() {
			t.Helper()
			for i := range 100 {
				if _, err := d.List(t.Context(), fmt.Sprintf("%03d", i)); err != nil {
					t.Fatal(err)
				}
			}
			synctest.Wait()
		}
		all()
		if c := w.counts(); c[3] > 4 {
			t.Errorf("%v requests", c)
		}
		w.noTags = nil
		time.Sleep(tedious)
		all()
		if c := w.counts(); c[0] > 40 || c[3] != 1 {
			t.Errorf("%v requests once they come", c)
		}
		time.Sleep(time.Minute)
	})
}

// TestTagsBesideOtherThings has the tags arrive while the mark is on its way, and while a census is.
func TestTagsBesideOtherThings(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := folders(100)
		d := New(w, NewMemory(1<<20), nil, "x")
		// The tags take a second, a mark a fifth of one, and a census three.
		for i, before := range []time.Duration{900 * time.Millisecond, 500 * time.Millisecond} {
			index(t, d)
			time.Sleep(time.Minute)
			x := d.index
			x.mu.Lock()
			x.tagging = true
			took := x.took
			go x.tag(x.have)
			x.mu.Unlock()
			if i == 1 {
				w.put("new.txt", 1)
			}
			time.Sleep(before)
			index(t, d)
			x.mu.Lock()
			if x.have.untagged != i || x.took != took {
				t.Errorf("%d: %d without a tag, and a census of %v after %v", i, x.have.untagged, x.took, took)
			}
			x.mu.Unlock()
			// The next round is without tags again.
			time.Sleep(time.Minute)
			x.forget()
		}
	})
}

// TestFoldersWithoutANetwork opens the folders again that a program went through. The index has most of them.
func TestFoldersWithoutANetwork(t *testing.T) {
	for _, why := range []error{ErrOffline, ErrSignedOut} {
		synctest.Test(t, func(t *testing.T) {
			w := folders(100)
			copies, err := OpenCopies(t.TempDir(), 1<<30)
			if err != nil {
				t.Fatal(err)
			}
			d := New(w, NewMemory(1<<20), copies, "x")
			index(t, d)
			for i := range 100 {
				d.List(t.Context(), fmt.Sprintf("%03d", i))
			}
			synctest.Wait()
			time.Sleep(time.Hour)
			w.broken(why)
			d = New(w, NewMemory(1<<20), copies, "x")
			for i := range 100 {
				if got, err := d.List(t.Context(), fmt.Sprintf("%03d", i)); err != nil || len(got) != 1 || got[0].Name != "file.txt" {
					t.Fatalf("%d: %v %v", i, got, err)
				}
			}
			if _, err := d.List(t.Context(), "elsewhere"); !errors.Is(err, why) {
				t.Errorf("one that nobody knows: %v", err)
			}
			// Asking for the same again is no other request.
			w.counts()
			d.List(t.Context(), "099")
			if c := w.counts(); c[0] != 0 {
				t.Errorf("%v requests", c)
			}
			w.broken(nil)
			w.put("001/second.txt", 5)
			time.Sleep(time.Minute)
			if got, err := d.List(t.Context(), "001"); err != nil || len(got) != 2 {
				t.Errorf("when it is back: %v %v", got, err)
			}
			time.Sleep(time.Minute)
		})
	}
}

// legible is a town whose files can be read.
type legible struct{ *town }

func (l legible) Read(_ context.Context, p string, off, n int64) ([]byte, Version, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.fail != nil {
		return nil, Version{}, l.fail
	}
	i := l.items[p]
	return make([]byte, min(n, i.Size-off)), Version{l.tag(i), i.Size}, nil
}

// TestCopiesWithoutANetwork opens a file from its copy after an index has told of it, which knows less of a file
// than a listing does.
func TestCopiesWithoutANetwork(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newTown()
		w.put("a/file.txt", 5)
		time.Sleep(time.Minute)
		copies, err := OpenCopies(t.TempDir(), 1<<30)
		if err != nil {
			t.Fatal(err)
		}
		d := New(legible{w}, NewMemory(1<<20), copies, "x")
		read := func() error {
			f, err := d.Open(t.Context(), "a/file.txt")
			if err != nil {
				return err
			}
			defer f.Done()
			_, err = f.ReadAt(t.Context(), make([]byte, 5), 0)
			return err
		}
		if err := read(); err != nil {
			t.Fatal(err)
		}
		before, err := d.Lookup(t.Context(), "a/file.txt")
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(40 * time.Second)
		w.noTags = ErrOffline
		index(t, d)
		time.Sleep(2 * time.Minute)
		// Out of memory, so that only the disk has it.
		d.blocks.rest()
		w.broken(ErrOffline)
		if all, at, old, err := d.Latest(t.Context(), "a"); err != nil || !errors.Is(old, ErrOffline) || len(all) != 1 || time.Since(at) < time.Minute {
			t.Errorf("%v from %v ago, %v, %v", all, time.Since(at), old, err)
		}
		if err := read(); err != nil {
			t.Errorf("a file that was read before: %v", err)
		}
		if now, err := d.Lookup(t.Context(), "a/file.txt"); err != nil || now != before {
			t.Errorf("%+v is %+v now, %v", before, now, err)
		}
		time.Sleep(time.Hour)
	})
}

// troubled is a server that does not answer for a while, and says for which file somebody waits.
type troubled struct {
	legible
	mu    sync.Mutex
	stuck map[string]error
	why   error
	// passing is when it answers again.
	passing time.Duration
}

func (r *troubled) set(file string, why error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stuck[file] = why
}

func (r *troubled) Trouble(file string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stuck[file]
}

func (r *troubled) Read(ctx context.Context, p string, off, n int64) ([]byte, Version, error) {
	r.set(p, r.why)
	defer r.set(p, nil)
	time.Sleep(min(r.passing, 2*time.Minute))
	if r.passing > 2*time.Minute {
		return nil, Version{}, r.why
	}
	data, v, err := r.legible.Read(ctx, p, off, n)
	return bytes.Repeat([]byte("a"), len(data)), v, err
}

// TestAskingInTime asks for the words of a file while the server is away, and does not wait as long as a program
// would.
func TestAskingInTime(t *testing.T) {
	for _, c := range []struct {
		why     error
		passing time.Duration
		want    error
		most    time.Duration
	}{
		{ErrOffline, time.Hour, ErrOffline, 6 * time.Second},
		{ErrSignedOut, time.Hour, ErrSignedOut, 21 * time.Second},
		// What comes in time is worth the wait.
		{ErrOffline, 4 * time.Second, nil, 5 * time.Second},
		{ErrSignedOut, 15 * time.Second, nil, 16 * time.Second},
		// It is slow, and nothing is wrong with it. The trouble is with another file.
		{nil, time.Minute, nil, 61 * time.Second},
	} {
		synctest.Test(t, func(t *testing.T) {
			w := newTown()
			w.put("a/file.txt", 5)
			time.Sleep(time.Minute)
			d := New(&troubled{legible: legible{w}, why: c.why, passing: c.passing, stuck: map[string]error{"a/other.txt": ErrOffline}}, NewMemory(1<<20), nil, "x")
			began := time.Now()
			_, words, _, err := d.Text(t.Context(), "a/file.txt")
			if !errors.Is(err, c.want) || err == nil && words != "aaaaa" {
				t.Errorf("%v for %v: %q, %v", c.why, c.passing, words, err)
			}
			if took := time.Since(began); took > c.most {
				t.Errorf("%v for %v: after %v", c.why, c.passing, took)
			}
			time.Sleep(3 * time.Minute)
		})
	}
}

// TestALongCensusBehindTheScenes keeps nobody waiting, and begins no second one.
func TestALongCensusBehindTheScenes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := folders(3)
		w.long = time.Minute
		d := New(w, NewMemory(1<<20), nil, "x")
		if _, _, err := d.Index(t.Context(), 5*time.Minute); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Hour)
		w.counts()
		for range 5 {
			began := time.Now()
			if _, at, err := d.Index(t.Context(), time.Minute); err != nil || time.Since(began) > time.Second || time.Since(at) > fresh {
				t.Errorf("after %v: as of %v ago, %v", time.Since(began), time.Since(at), err)
			}
			time.Sleep(fresh - time.Second)
		}
		if c := w.counts(); c[2] != 1 {
			t.Errorf("%v requests", c)
		}
		// It fails, and that is nobody's trouble while the mark is the same.
		time.Sleep(time.Hour)
		w.noCensus = errors.New("HTTP 500")
		for range 20 {
			if _, _, err := d.Index(t.Context(), time.Minute); err != nil {
				t.Error(err)
			}
			time.Sleep(fresh)
		}
		if c := w.counts(); c[2] > 3 {
			t.Errorf("%v requests in 10 minutes", c)
		}
		time.Sleep(5 * time.Minute)
	})
}

// TestACensusThatFails is not begun again and again.
func TestACensusThatFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := folders(3)
		w.long, w.noCensus = time.Minute, errors.New("HTTP 500")
		d := New(w, NewMemory(1<<20), nil, "x")
		for began := time.Now(); time.Since(began) < time.Hour; time.Sleep(5 * time.Second) {
			d.Index(t.Context(), time.Minute)
		}
		if c := w.counts(); c[2] > 13 {
			t.Errorf("%v requests in an hour", c)
		}
		time.Sleep(5 * time.Minute)
	})
}

// TestTheIndexIsNotLost clears the copies while it is in memory. It is written once more before it leaves that.
func TestTheIndexIsNotLost(t *testing.T) {
	if os.Getenv("SPOONDRIVE_THROWAWAY") == "" {
		t.Skip("deletes files: scripts/throwaway.sh runs it")
	}
	synctest.Test(t, func(t *testing.T) {
		copies, err := OpenCopies(t.TempDir(), 1<<30)
		if err != nil {
			t.Fatal(err)
		}
		w := folders(3)
		d := New(w, NewMemory(1<<20), copies, "x")
		index(t, d)
		synctest.Wait()
		copies.Clear()
		time.Sleep(2 * inMemory)
		w.counts()
		for range 2 {
			d.Rest()
			synctest.Wait()
		}
		if d.index.have != nil {
			t.Error("it is in memory still")
		}
		index(t, d)
		if c := w.counts(); c[2] != 0 {
			t.Errorf("%v requests", c)
		}
		time.Sleep(time.Minute)
	})
}

// TestTheClockIsSetBack corrects a clock that was a day ahead. The index goes on at once, and not a day later.
func TestTheClockIsSetBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newTown()
		for i := range 40 {
			w.put(fmt.Sprintf("a%d/c.txt", i), 100)
		}
		d := New(w, NewMemory(1<<20), nil, "x")
		round := func() {
			for range 12 {
				time.Sleep(5 * time.Minute)
				for i := range 40 {
					if _, err := d.List(t.Context(), fmt.Sprintf("a%d", i)); err != nil {
						t.Fatal(err)
					}
				}
			}
		}
		round()
		w.counts()
		round()
		usual := w.counts()[0]
		// Go cannot set the clock back in a test. The times that were noted before lie ahead then.
		d.index.mu.Lock()
		for _, at := range []*time.Time{&d.index.checked, &d.index.used} {
			*at = at.Round(0).Add(24 * time.Hour)
		}
		d.index.mu.Unlock()
		round()
		w.counts()
		round()
		if now := w.counts()[0]; now > usual+40 {
			t.Errorf("%d listings in an hour after the clock was set back, and %d before", now, usual)
		}
		time.Sleep(time.Hour)
	})
}

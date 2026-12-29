package drive

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// busy is what a story knows of the deletions that are put off.
type busy struct {
	mu sync.Mutex
	// orders are the files that a program has copied and deleted, by their path.
	orders map[string]*dropped
	// written has what was saved in a file after another program had deleted it.
	written []*dropped
	// goes are the files that other programs close some time later.
	goes []*File
	// wrong is what must not happen, and the numbers count how often something did, so that nobody takes an empty test for a good one.
	wrong               []string
	n, went, stays, off int
}

// dropped is a file that a program has made a copy of and deleted.
type dropped struct {
	path, line string
	// at is when it was deleted, and void is whether something else has happened to the file or to its copy since then.
	at   time.Time
	void bool
	// mine is whether it is being deleted right now.
	mine bool
	// back is whether a person heard that the file is there again.
	back bool
	// called is when deleting was turned off after that.
	called time.Time
}

// TestBusyStories tells the stories with programs that copy many files, make a copy of one more, and delete that. Others go on with the copy,
// and write into the file that is deleted. Deleting is turned off and on again. In addition to what the others look at:
//
//   - no file is deleted on the server because of such an order before its copy has been there,
//   - nor because of an order from before deleting was turned off,
//   - what was saved in a file that is there again is somewhere.
func TestBusyStories(t *testing.T) {
	from, _ := strconv.Atoi(os.Getenv("SPOONDRIVE_FROM"))
	var all busy
	t.Cleanup(func() {
		t.Logf("%d orders, %d deletions of them, %d came back, turned off %d times", all.n, all.went, all.stays, all.off)
	})
	for seed := from; seed < from+roundsOr(60); seed++ {
		t.Run(strconv.Itoa(seed), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s := newStory(t, seed)
				b := &busy{orders: map[string]*dropped{}}
				s.busy(b)
				s.run()
				all.mu.Lock()
				defer all.mu.Unlock()
				all.n, all.went, all.stays, all.off = all.n+b.n, all.went+b.went, all.stays+b.stays, all.off+b.off
			})
		})
	}
}

// later closes a file of another program some time from now, or when the drive ends before that.
func (b *busy) later(f *File, after time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.goes = append(b.goes, f)
	time.AfterFunc(after, func() { b.lets(f) })
}

// lets closes a file if nobody has done that yet.
func (b *busy) lets(f *File) {
	b.mu.Lock()
	i := slices.Index(b.goes, f)
	if i >= 0 {
		b.goes = slices.Delete(b.goes, i, i+1)
	}
	b.mu.Unlock()
	if i >= 0 {
		f.Done()
	}
}

// ends closes the files that programs have open still, as the system does when a drive ends. Windows cannot delete them before that.
func (b *busy) ends() {
	b.mu.Lock()
	all := slices.Clone(b.goes)
	b.mu.Unlock()
	for _, f := range all {
		b.lets(f)
	}
}

// hears notices which files are there again.
func (s *story) hears(tr Trouble) {
	b := s.orders
	if b == nil || tr.Stays == "" || tr.Move {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	s.note("  %s is there again: %s", tr.Path, tr.Stays)
	// A new file whose upload got no answer is gone here at once, as on any disk, and so is what somebody writes to it after that. If the
	// server has it and keeps it, it has what went out.
	ghost := strings.HasPrefix(tr.Stays, "SharePoint had it already") || strings.HasPrefix(tr.Stays, "the same file is on SharePoint")
	for _, w := range b.written {
		if w.path == tr.Path && !w.void && !ghost {
			w.back = true
		}
	}
	if o := b.orders[tr.Path]; o != nil {
		b.stays++
		o.void = true
	}
}

// busy adds to a story what this file is about.
func (s *story) busy(b *busy) {
	s.orders = b
	arrives := s.c.arrives
	s.c.arrives = func(what, p string) {
		if what == "recycle" {
			// The drive calls Trouble with its lock held, so that one comes first here too.
			out := s.d.out.Load()
			out.mu.Lock()
			ghost := out.ghosts[p] != nil
			out.mu.Unlock()
			b.mu.Lock()
			o := b.orders[p]
			if ghost && o != nil {
				// It was deleted before anybody knew whether the server had it, and never was a file there as far as a program knows.
				s.note("  %s went away before it was there", p)
				o.void = true
			}
			if o != nil && !o.void {
				b.went++
				there := false
				s.c.with(func() {
					for text := range s.c.sent {
						there = there || strings.Contains("\n"+text, "\n"+o.line)
					}
				})
				if !there {
					b.wrong = append(b.wrong, fmt.Sprintf("%s goes, and its copy with %q was never on the server", p, o.line))
				}
				if !o.called.IsZero() && time.Since(o.called) > time.Minute {
					b.wrong = append(b.wrong, fmt.Sprintf("%s goes because of an order from %v, and deleting was turned off at %v", p, o.at, o.called))
				}
			}
			b.mu.Unlock()
		}
		if arrives != nil {
			arrives(what, p)
		}
	}
	s.busier = func() {
		who := 1 + s.r.IntN(4)
		switch s.r.IntN(6) {
		case 0:
			s.turns(b)
		default:
			s.copiesAndDeletes(b, who)
		}
	}
}

// turns turns deleting off and on again.
func (s *story) turns(b *busy) {
	b.off++
	s.d.AllowDeleting(nil)
	s.note("deleting is off")
	b.mu.Lock()
	for _, o := range b.orders {
		if o.called.IsZero() {
			o.called = time.Now()
		}
	}
	b.mu.Unlock()
	time.Sleep([]time.Duration{0, time.Second, 90 * time.Second}[s.r.IntN(3)])
	s.d.AllowDeleting([]string{"open"})
	s.note("deleting is on")
}

// other notes that a file is deleted for another reason.
func (s *story) other(p string) {
	b := s.orders
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if o := b.orders[p]; o != nil && !o.mine {
		o.void = true
	}
}

// drops notes that a program deletes a file with this text on purpose. Whoever deletes a copy as well as the original wants neither.
func (s *story) drops(text string) {
	b := s.orders
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, o := range b.orders {
		o.void = o.void || strings.Contains(text, "\n"+o.line)
	}
	for _, w := range b.written {
		w.void = w.void || strings.Contains(text, "\n"+w.line)
	}
}

// voids has all that is known of a path count no more.
func (b *busy) voids(p string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if o := b.orders[p]; o != nil {
		o.void = true
	}
	for _, w := range b.written {
		w.void = w.void || w.path == p
	}
}

// copiesAndDeletes has a program copy many files and one more, and delete that. Then somebody goes on with the copy.
func (s *story) copiesAndDeletes(b *busy, who int) {
	p := somewhere(s.r)
	w := s.reads(who, p)
	if w == nil {
		return
	}
	s.leaves(who)
	var also *File
	if s.r.IntN(2) == 0 {
		if f, err := s.d.Open(By(s.Context(), 5), p); err == nil {
			// One that can write to it keeps it from being hidden. The other half only says that it reads, and writes all the same.
			if f = f.By(5); s.r.IntN(2) == 0 {
				f.Reading()
			}
			also = f.Shared()
			buf := make([]byte, 4000)
			_, _ = also.ReadAt(s.Context(), buf, 0)
		}
	}
	dir := []string{"open", "open/in", "open/out", "open/on"}[s.r.IntN(4)]
	b.n++
	slow := time.Duration(0)
	s.c.with(func() { slow = s.c.slow; s.c.slow = max(slow, 2*time.Second) })
	defer s.c.with(func() { s.c.slow = slow })
	for i := range 10 + s.r.IntN(50) {
		at := fmt.Sprintf("%s/many%d_%d.bin", dir, b.n, i)
		if f, err := s.d.Create(By(s.Context(), who), at, true); err == nil {
			_, _ = f.WriteAt(s.Context(), []byte("one of many\n"), 0)
			_ = f.Flush()
			f.Done()
		}
	}
	line := ""
	s.c.with(func() { s.n++; line = fmt.Sprintf("line %d\n", s.n) })
	to := fmt.Sprintf("%s/copy%d.txt", dir, b.n)
	f, err := s.d.Create(By(s.Context(), who), to, true)
	if err != nil {
		if also != nil {
			also.Done()
		}
		return
	}
	_, err = f.WriteAt(s.Context(), []byte(w.text+line), 0)
	err = errors.Join(err, f.Flush())
	f.Done()
	if err != nil {
		if also != nil {
			also.Done()
		}
		return
	}
	s.note("%s is a copy of %s by %d: %q", to, p, who, w.text+line)
	s.keeps(to, w.text+line, line)
	if s.r.IntN(3) == 0 {
		time.Sleep(time.Duration(s.r.IntN(20)) * time.Second)
	}
	asks := who
	if s.r.IntN(3) == 0 {
		asks = 0
	}
	// What there was of this name before is another matter.
	b.voids(p)
	o := &dropped{path: p, line: line, at: time.Now(), mine: true}
	b.mu.Lock()
	b.orders[p] = o
	b.mu.Unlock()
	err = s.deletes(p, asks)
	b.mu.Lock()
	o.mine = false
	b.mu.Unlock()
	if err != nil {
		o.void = true
		if also != nil {
			also.Done()
		}
		return
	}
	if also != nil {
		more := ""
		s.c.with(func() { s.n++; more = fmt.Sprintf("line %d\n", s.n) })
		time.Sleep(time.Duration(s.r.IntN(5000)) * time.Millisecond)
		text := w.text + more
		_, err := also.WriteAt(s.Context(), []byte(text), 0)
		if err == nil {
			err = also.Truncate(s.Context(), int64(len(text)))
		}
		if err == nil {
			err = also.Flush()
		}
		s.note("%q is written into %s after it was deleted: %v", text, p, err)
		if err == nil {
			s.under(p, more)
			b.mu.Lock()
			b.written = append(b.written, &dropped{path: p, line: more})
			b.mu.Unlock()
		}
		if s.r.IntN(2) == 0 {
			also.Done()
		} else {
			b.later(also, time.Duration(s.r.IntN(400))*time.Second)
		}
	}
	// Somebody goes on with the copy.
	other := 1 + s.r.IntN(4)
	time.Sleep(time.Duration(s.r.IntN(15)) * time.Second)
	switch s.r.IntN(5) {
	case 0:
		if w := s.reads(other, to); w != nil {
			s.saves(other, w)
		}
	case 1:
		_ = s.moves(to, strings.TrimSuffix(to, ".txt")+"_b.txt", other)
	case 2:
		if s.moves(to, to+"~", other) == nil {
			time.Sleep(time.Duration(s.r.IntN(100)) * time.Second)
			_ = s.moves(to+"~", to, other)
		}
	}
	if s.r.IntN(3) == 0 {
		s.turns(b)
	}
}

// claims looks at what was saved in files that are there again, at the end of a story.
func (s *story) claims() {
	b := s.orders
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.wrong) > 0 {
		s.fail("%q", b.wrong)
	}
	for _, w := range b.written {
		if !w.back || w.void || s.known[w.line] {
			continue
		}
		has := func(data string) bool { return strings.Contains("\n"+data, "\n"+w.line) }
		found := false
		s.c.with(func() {
			for _, f := range s.c.files {
				found = found || has(string(f.data)) || slices.ContainsFunc(f.older, has)
			}
			for _, f := range s.c.bin {
				found = found || f.file != nil && (has(string(f.file.data)) || slices.ContainsFunc(f.file.older, has))
			}
		})
		for _, dir := range []string{s.dir, s.kept} {
			_ = filepath.WalkDir(dir, func(at string, e fs.DirEntry, _ error) error {
				if e != nil && !e.IsDir() {
					data, _ := os.ReadFile(at)
					found = found || has(string(data))
				}
				return nil
			})
		}
		if !found {
			s.fail("%q was saved in %s, which is there again, and is nowhere", w.line, w.path)
		}
	}
}

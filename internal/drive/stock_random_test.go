package drive

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// library is a cabinet with a census, in which folders can get other names and whose answers fail now and then.
type library struct {
	*cabinet
	// changed is when something happened in it last, of which the times of the files say nothing.
	changed time.Time
	// once are folders of which the next listing fails, and why.
	once map[string]error
	// ever are all texts that a file with this number has had.
	ever map[int]map[string]bool
}

func (l *library) List(ctx context.Context, p string) ([]Entry, error) {
	var why error
	l.with(func() { why = l.once[p]; delete(l.once, p) })
	if why != nil {
		return nil, why
	}
	time.Sleep(200 * time.Millisecond)
	return l.cabinet.List(ctx, p)
}

func (l *library) Read(ctx context.Context, p string, off, n int64) ([]byte, Version, error) {
	select {
	case <-time.After(300 * time.Millisecond):
	case <-ctx.Done():
		return nil, Version{}, ctx.Err()
	}
	return l.cabinet.Read(ctx, p, off, n)
}

func (l *library) Mark(ctx context.Context) (Mark, error) {
	if err := l.trouble("mark", ""); err != nil {
		return Mark{}, err
	}
	m, err := surveyed{l.cabinet}.Mark(ctx)
	l.with(func() {
		if l.changed.After(m.Changed) {
			m.Changed = l.changed.Truncate(time.Second)
		}
	})
	return m, err
}

func (l *library) All(ctx context.Context, part func([]Item)) error {
	if err := l.trouble("all", ""); err != nil {
		return err
	}
	time.Sleep(2 * time.Second)
	return surveyed{l.cabinet}.All(ctx, part)
}

func (l *library) Tags(ctx context.Context, first, last int64) (map[int64]Item, error) {
	if err := l.trouble("tags", ""); err != nil {
		return nil, err
	}
	time.Sleep(time.Second)
	return surveyed{l.cabinet}.Tags(ctx, first, last)
}

// remembers notes what is in each file now. mu is held.
func (l *library) remembers() {
	for _, f := range l.files {
		if l.ever[f.id] == nil {
			l.ever[f.id] = map[string]bool{}
		}
		l.ever[f.id][string(f.data)] = true
	}
	l.changed = time.Now()
}

// tale is one story of a folder that is kept, with others, saves here, and everything that can go wrong.
type tale struct {
	*testing.T
	seed              int
	r                 *rand.Rand
	l                 *library
	d                 *Drive
	disk, state, kept string
	folder            Stocked
	mu                sync.Mutex
	moves             []Stocked
	log               []string
	n                 int
	full              atomic.Bool
	// mine is what was saved here: where, and the text.
	mine [][2]string
}

// arrived looks whether the server has got all that was saved here. What somebody has saved over at once did not have to go.
func (s *tale) arrived() {
	s.Helper()
	for i, one := range s.mine {
		later := slices.ContainsFunc(s.mine[i+1:], func(o [2]string) bool { return o[0] == one[0] })
		got := false
		s.l.with(func() { got = s.l.sent[one[1]] })
		if !got && !later {
			s.wrong("%q was saved at %s and never went out. What waits: %+v", one[1], one[0], s.d.Changes())
		}
	}
	s.mine = nil
}

func (s *tale) note(format string, args ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.log = append(s.log, time.Now().Format("15:04:05 ")+fmt.Sprintf(format, args...))
}

func (s *tale) wrong(format string, args ...any) {
	s.Helper()
	s.Errorf("seed %d: %s\n%s", s.seed, fmt.Sprintf(format, args...), strings.Join(s.log, "\n"))
}

func (s *tale) keep() {
	s.Helper()
	if err := s.d.Keeps(s.kept, []Stocked{s.folder}, func(id, now string) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.moves = append(s.moves, Stocked{Path: now, ID: id})
	}, func(p, id string) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.moves = append(s.moves, Stocked{Path: p, ID: id})
	}); err != nil {
		s.Error(err)
	}
}

// hears does what the settings do when a folder has a number or another name.
func (s *tale) hears() {
	s.mu.Lock()
	all := s.moves
	s.moves = nil
	s.mu.Unlock()
	for _, f := range all {
		if s.folder != f && (s.folder.ID == "" || s.folder.ID == f.ID) {
			s.note("the folder is %v now", f)
			s.folder = f
			s.keep()
		}
	}
}

func (s *tale) start() {
	s.Helper()
	copies, err := OpenCopies(s.disk, 1<<26)
	if err != nil {
		s.Fatal(err)
	}
	s.d = New(s.l, NewMemory(8<<20), copies, "x")
	s.d.Brake = &counter{most: 100_000}
	if err := s.d.Allow([]string{"open"}, s.state, func(format string, args ...any) { s.note("  log: "+format, args...) }); err != nil {
		s.Fatal(err)
	}
	s.d.AllowDeleting([]string{"open"})
	s.keep()
}

func (s *tale) stop() {
	if s.r.IntN(2) == 0 {
		s.d.Keep()
	}
	s.d.Close()
	stops(s.T, s.d)
}

// text is the next version of a file, which no other one is like. Some have several parts.
func (s *tale) text() string {
	s.n++
	size := []int{1, 10, 300_000, 5 << 20}[min(3, s.r.IntN(12)/3)]
	return strings.Repeat(fmt.Sprintf("%07d\n", s.n), max(1, size/8))
}

// files are those in the kept folder, and folders the folders. mu is held.
func (s *tale) inside() (files, folders []string) {
	for p := range s.l.files {
		if below(s.at(), p) {
			files = append(files, p)
		}
	}
	for p := range s.l.folders {
		if below(s.at(), p) {
			folders = append(folders, p)
		}
	}
	slices.Sort(files)
	slices.Sort(folders)
	return files, folders
}

// at is where the folder is on the server. mu is held.
func (s *tale) at() string {
	for p, id := range s.l.numbers {
		if id == "fixed" && s.l.folders[p] {
			return p
		}
	}
	return "nowhere"
}

func (s *tale) somebody() {
	s.l.mu.Lock()
	defer s.l.mu.Unlock()
	files, folders := s.inside()
	name := func() string { return anyOf(s.r, folders) + "/" + string(rune('a'+s.r.IntN(4))) + ".txt" }
	p := anyOf(s.r, files)
	switch what := s.r.IntN(12); {
	case what < 3 || p == "":
		to := name()
		s.l.store(to, []byte(s.text()))
		s.note("somebody saves %s: %d", to, s.n)
	case what < 5:
		// As large as before.
		s.n++
		size := len(s.l.files[p].data)
		s.l.store(p, []byte(strings.Repeat(fmt.Sprintf("%07d\n", s.n), size/8+1)[:size]))
		s.note("somebody saves %s with the same size: %d", p, s.n)
	case what < 7:
		delete(s.l.files, p)
		s.note("somebody deletes %s", p)
		if s.r.IntN(2) == 0 {
			s.l.store(p, []byte(s.text()))
			s.note("and makes another one: %d", s.n)
		}
	case what < 9:
		to := name()
		if s.l.files[to] != nil {
			return
		}
		f := s.l.files[p]
		delete(s.l.files, p)
		f.version++
		s.l.files[to] = f
		s.note("somebody moves %s to %s", p, to)
	case what == 9:
		to := anyOf(s.r, folders) + "/" + strconv.Itoa(s.r.IntN(5))
		if s.l.files[to] == nil && !s.l.folders[to] {
			s.l.folders[to] = true
			s.note("somebody makes the folder %s", to)
		}
	case what == 10:
		s.l.files[p].version++
		s.note("the server gives %s another tag", p)
	default:
		from := anyOf(s.r, folders)
		to := parent(from) + "/" + []string{"in", "out", "x", "y", "1", "2"}[s.r.IntN(6)]
		if s.l.folders[to] || s.l.files[to] != nil || below(from, to) {
			return
		}
		for p, f := range maps.Clone(s.l.files) {
			if below(from, p) {
				delete(s.l.files, p)
				s.l.files[to+p[len(from):]] = f
			}
		}
		for p := range maps.Clone(s.l.folders) {
			if below(from, p) {
				id := s.l.number(p)
				delete(s.l.folders, p)
				delete(s.l.numbers, p)
				s.l.folders[to+p[len(from):]], s.l.numbers[to+p[len(from):]] = true, id
			}
		}
		s.note("somebody calls the folder %s %s", from, to)
	}
	s.l.remembers()
}

// read returns what a program gets of a file, as the system opens it.
func (s *tale) read(p string) (string, error) {
	for range 3 {
		f, err := s.d.Open(s.Context(), p)
		if err != nil {
			return "", err
		}
		if !s.d.Current(s.Context(), p, f.Entry()) || !f.Still(s.Context()) {
			f.Done()
			continue
		}
		buf := make([]byte, f.Entry().Size+1)
		n, err := f.ReadAt(s.Context(), buf, 0)
		f.Done()
		if errors.Is(err, ErrChanged) {
			continue
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return "", err
		}
		return string(buf[:n]), nil
	}
	return "", ErrChanged
}

// quiet has everything be well again for a while, and then looks whether all that is there is here, without a connection.
func (s *tale) quiet() {
	s.l.with(func() { s.l.fail, s.l.once = nil, map[string]error{} })
	s.full.Store(false)
	s.note("quiet")
	for range 80 {
		time.Sleep(time.Minute)
		s.hears()
	}
	s.arrived()
	is := s.d.Stocks()[0]
	if is.Stage != Here {
		s.wrong("after a quiet hour: %+v", is)
		return
	}
	s.d.out.Load().mu.Lock()
	waits := len(s.d.out.Load().in)
	s.d.out.Load().mu.Unlock()
	s.l.with(func() { s.l.fail = func(string, string) error { return ErrOffline } })
	again := s.r.IntN(2) == 0
	if again {
		s.stop()
		s.disk = s.TempDir()
		s.start()
	}
	time.Sleep(time.Minute)
	type one struct {
		p, text string
	}
	var all []one
	var folders []string
	size, parts := int64(0), 0
	s.l.with(func() {
		files, in := s.inside()
		folders = in
		for _, p := range files {
			f := s.l.files[p]
			all = append(all, one{p, string(f.data)})
			size += int64(len(f.data))
			parts += (len(f.data) + blockSize - 1) / blockSize
		}
	})
	if is.Files != len(all) || is.Bytes != size || is.FilesHere != is.Files || is.BytesHere != is.Bytes {
		s.wrong("there are %d files with %d bytes, and it says %+v", len(all), size, is)
	}
	for _, f := range all {
		if got, err := s.read(f.p); err != nil || got != f.text {
			s.wrong("%s (another start %v): %.8q, %v, and on the server it is %.8q. %d folders have something that waits", f.p, again, got, err, f.text, waits)
			return
		}
	}
	for _, p := range folders {
		if got, err := s.d.List(s.Context(), p); err != nil {
			s.wrong("%s: %v", p, err)
		} else {
			s.l.with(func() {
				n := 0
				for at := range s.l.files {
					if parent(at) == p {
						n++
					}
				}
				for at := range s.l.folders {
					if at != "" && parent(at) == p {
						n++
					}
				}
				if n != len(got) {
					s.wrong("%s has %d files and folders, and here it is %d", p, n, len(got))
				}
			})
		}
	}
	// Nothing is left of what is not there any more. Each folder has its listing and what is here of it.
	if has := len(s.d.blocks.stock.Load().kept()); has > parts+2*len(folders)+2*strings.Count(s.folder.Path, "/")+3 {
		s.wrong("%d files are on the disk, for %d parts and %d folders", has, parts, len(folders))
	}
	s.l.with(func() { s.l.fail = nil })
	time.Sleep(time.Minute)
}

func (s *tale) goes() {
	switch what := s.r.IntN(20); {
	case what < 9:
		s.somebody()
	case what < 11:
		var p string
		s.l.with(func() { files, _ := s.inside(); p = anyOf(s.r, files) })
		if p == "" {
			return
		}
		got, err := s.read(p)
		s.note("a program reads %s: %.7s, %v", p, got, err)
		s.l.with(func() {
			if f := s.l.files[p]; err == nil && f != nil && !s.l.ever[f.id][got] && !strings.HasPrefix(got, "mine") {
				known := slices.ContainsFunc(slices.Collect(maps.Values(s.l.ever)), func(all map[string]bool) bool { return all[got] })
				if !known {
					s.wrong("%s has something that was in no version of any file: %d bytes, %.20q … %q", p, len(got), got, got[max(0, len(got)-20):])
				}
			}
		})
	case what < 13:
		var p string
		s.l.with(func() { files, _ := s.inside(); p = anyOf(s.r, files) })
		if p == "" {
			return
		}
		if s.r.IntN(2) == 0 {
			s.read(p)
		}
		s.n++
		text := fmt.Sprintf("mine %d", s.n)
		err := saves(s.T, s.d, p, text, 0, saver)
		if err == nil {
			s.mine = append(s.mine, [2]string{p, text})
		}
		s.note("%s is saved here: %s, %v", p, text, err)
	case what < 15:
		why := []error{ErrOffline, ErrSignedOut}[s.r.IntN(2)]
		s.l.with(func() {
			if s.l.fail != nil {
				s.l.fail = nil
				s.note("the connection is back")
				return
			}
			s.l.fail = func(string, string) error { return why }
			s.note("from now on: %v", why)
		})
	case what == 15:
		s.l.with(func() {
			_, folders := s.inside()
			p, why := anyOf(s.r, folders), []error{ErrNotFound, ErrDenied, errors.New("the server answered HTTP 500")}[s.r.IntN(3)]
			if p != "" {
				s.l.once[p] = why
				s.note("the next listing of %s is %v", p, why)
			}
		})
	case what == 16:
		s.full.Store(!s.full.Load())
		s.note("the disk is full: %v", s.full.Load())
	case what == 17:
		s.note("another start")
		s.stop()
		s.start()
	default:
		s.note("nothing")
	}
	s.l.with(s.l.remembers)
	time.Sleep([]time.Duration{time.Second, 7 * time.Second, 40 * time.Second, 5 * time.Minute, 20 * time.Minute}[s.r.IntN(5)])
	s.hears()
}

// TestKeptWhateverHappens tells many stories. At each quiet moment all that is on the server has to be here.
func TestKeptWhateverHappens(t *testing.T) {
	first, last := 1, roundsOr(60)
	if only := os.Getenv("SPOONDRIVE_TEST_SEED"); only != "" {
		first, _ = strconv.Atoi(only)
		last = first
		if from, to, many := strings.Cut(only, "-"); many {
			first, _ = strconv.Atoi(from)
			last, _ = strconv.Atoi(to)
		}
	}
	for seed := first; seed <= last; seed++ {
		t.Run(strconv.Itoa(seed), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				l := &library{cabinet: newCabinet(), once: map[string]error{}, ever: map[int]map[string]bool{}}
				s := &tale{T: t, seed: seed, r: rand.New(rand.NewPCG(uint64(seed), 170)), l: l, disk: t.TempDir(), state: t.TempDir(), kept: t.TempDir()}
				space = func(string) (int64, error) {
					if s.full.Load() {
						return reserve, nil
					}
					return 100 << 30, nil
				}
				l.folders["open/in"] = true
				l.numbers = map[string]string{"open/in": "fixed"}
				s.folder = Stocked{Path: "open/in"}
				// Half of them have so many folders that the names come out of the index.
				if seed%2 == 0 {
					for i := range few + 4 {
						l.folders[fmt.Sprintf("open/in/%02d", i)] = true
						l.store(fmt.Sprintf("open/in/%02d/a.txt", i), []byte(s.text()))
					}
				}
				for _, name := range []string{"a", "b"} {
					l.store("open/in/"+name+".txt", []byte(s.text()))
				}
				l.with(l.remembers)
				s.start()
				// Nobody finds a folder again that got another name before its number was known.
				time.Sleep(10 * time.Second)
				s.hears()
				for range 3 {
					for range 12 {
						s.goes()
						if t.Failed() {
							break
						}
					}
					if !t.Failed() {
						s.quiet()
					}
					if t.Failed() {
						break
					}
				}
				l.with(func() { l.fail, l.once = nil, map[string]error{} })
				s.stop()
				time.Sleep(10 * time.Minute)
			})
		})
	}
}

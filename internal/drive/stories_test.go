package drive

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// TestStories has programs here save, delete, move and rename, and others do the same on SharePoint, in any order and also in the moment
// in which a request arrives. The connection breaks, answers get lost, requests come through later, and the drive ends in the middle of
// all. At the end:
//
//   - each line that anybody saved is in a file or in the recycle bin, unless a program here has written over it or deleted it,
//   - what went into the bin from here is what a program saw when it deleted that,
//   - nothing outside of the open folder was touched (the cabinet panics),
//   - a new start alone deletes and moves nothing,
//   - the drive shows what is there.
func TestStories(t *testing.T) {
	from, _ := strconv.Atoi(os.Getenv("SPOONDRIVE_FROM"))
	for seed := from; seed < from+roundsOr(120); seed++ {
		t.Run(strconv.Itoa(seed), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) { newStory(t, seed).run() })
		})
	}
}

// TestStoriesInView tells the same stories with windows that have the folders in view. The drive lists them again and again then, while
// everything else goes on. At the end the windows show what is there, and nobody has touched them.
func TestStoriesInView(t *testing.T) {
	from, _ := strconv.Atoi(os.Getenv("SPOONDRIVE_FROM"))
	for seed := from; seed < from+roundsOr(120); seed++ {
		t.Run(strconv.Itoa(seed), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s := newStory(t, seed)
				s.windows = map[string]*window{}
				s.looksIn()
				s.run()
			})
		})
	}
}

// TestStoriesThatGoOn tells the same stories with programs that go on while the drive starts again. What they have on the screen is from before that,
// and they save it.
func TestStoriesThatGoOn(t *testing.T) {
	from, _ := strconv.Atoi(os.Getenv("SPOONDRIVE_FROM"))
	for seed := from; seed < from+roundsOr(120); seed++ {
		t.Run(strconv.Itoa(seed), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s := newStory(t, seed)
				if s.disk == "" {
					// Without copies, nothing is known after a restart.
					s.disk = t.TempDir()
					s.d.Close()
					s.start()
				}
				s.goOn = true
				s.run()
			})
		})
	}
}

// window shows a folder, as Explorer does.
type window struct {
	mu      sync.Mutex
	names   map[string]bool
	watched *Watched
	picture *Picture
}

// looksIn opens windows on all folders.
func (s *story) looksIn() {
	if s.windows == nil {
		return
	}
	for _, p := range []string{"open", "open/in", "open/out", "open/on"} {
		w := &window{names: map[string]bool{}}
		x := s.d.Picture(p, 1100*time.Millisecond, func(n News) Heard {
			w.mu.Lock()
			defer w.mu.Unlock()
			for _, e := range n.Gone {
				delete(w.names, e.Name)
			}
			for _, e := range n.Came {
				w.names[e.Name] = true
			}
			// What a program saw when it deleted something is what it has read itself, and not what is in a window.
			return Heard{}
		})
		w.picture = x
		s.windows[p] = w
		all, _ := s.d.List(s.Context(), p)
		w.mu.Lock()
		for _, e := range all {
			w.names[e.Name] = true
		}
		w.mu.Unlock()
		x.Gave(all, false)
		w.watched = s.d.Watch(p, func(gone bool) {
			if !gone {
				x.Look()
				return
			}
			go x.Gone(func([]Entry) {
				w.mu.Lock()
				defer w.mu.Unlock()
				clear(w.names)
			})
		})
		x.Look()
	}
}

// looksAway closes the windows.
func (s *story) looksAway() {
	for _, w := range s.windows {
		w.watched.Stop()
	}
}

// writer is a program here with a text on the screen.
type writer struct {
	// at is where it has read the text, and where it saves it.
	at, text string
	// open is the file, for one that keeps it open and writes to that. where follows it.
	open *File
}

// stiller goes on when its drive ends, as a server does. The real remote refuses what comes after that.
type stiller struct{ still }

func (stiller) AllowDeleting([]string) {}

type story struct {
	*testing.T
	seed int
	// r decides what the programs do, and dice what happens to the requests. Those come from several sides at once.
	r, dice *rand.Rand
	c       *cabinet
	d       *Drive
	dir     string
	// disk is where the drive keeps what it has read, or "" when it keeps nothing.
	disk  string
	brake *counter
	// said guards the log, which the drive writes to from all sides.
	said    sync.Mutex
	log     []string
	writers map[int]*writer
	// lines are those that were saved here, by the path of their file, as long as no program here has written over them.
	lines map[string][]string
	// theirs are the lines of others. Nobody here may write over them without having seen them.
	theirs []string
	// read is what each program has read or saved under each name, and known are the lines that a program has seen before it deleted
	// their file or put another one in its place. These may be in the history only.
	read  map[string]string
	known map[string]bool
	// here is the text that was saved last under each name.
	here map[string]string
	// was are all lines that were ever saved here under each name. Whoever saves there later without them has written over them.
	was map[string]map[string]bool
	// seen are the contents that the drive showed when a program deleted or moved a file, and texts are the contents of each version.
	seen  map[string]bool
	texts map[string]string
	// others are the numbers of what others have put into the bin.
	others map[string]bool
	// more is whether files get the names of backups too, and the folder is closed for a while. What was not sent then goes to kept.
	more bool
	kept string
	n    int
	// windows are those that somebody has open here, by their folder, or nil.
	windows map[string]*window
	// goOn is whether the programs go on when the drive starts again.
	goOn bool
	// busier does more between the others, or is nil.
	busier func()
	// orders are the deletions that it knows of then.
	orders *busy
	// went are the files and folders that others have moved and that the drive has followed, with both paths of each.
	went [][2]string
}

// follows notes that what was known under an old path is under a new one, because the drive has found out that somebody else has moved it.
func (s *story) follows() {
	s.said.Lock()
	all := s.went
	s.went = nil
	s.said.Unlock()
	for _, one := range all {
		at := func(p string) string { return one[1] + p[len(one[0]):] }
		for p, lines := range maps.Clone(s.was) {
			if below(one[0], p) {
				s.under(at(p), slices.Collect(maps.Keys(lines))...)
			}
		}
		for p, lines := range maps.Clone(s.lines) {
			if below(one[0], p) {
				delete(s.lines, p)
				s.lines[at(p)] = append(s.lines[at(p)], lines...)
			}
		}
		for p, text := range maps.Clone(s.here) {
			if below(one[0], p) && s.here[at(p)] == "" {
				s.here[at(p)] = text
			}
		}
		for key, text := range maps.Clone(s.read) {
			if by, p := key[:1], key[1:]; below(one[0], p) && s.read[by+at(p)] == "" {
				s.read[by+at(p)] = text
			}
		}
	}
}

// now is where a path of a program is by now.
func (s *story) now(who int, p string) string {
	s.follows()
	return s.d.leadsFor(who, p)
}

func newStory(t *testing.T, seed int) *story {
	s := &story{T: t, seed: seed, r: rand.New(rand.NewPCG(uint64(seed), 51)), dice: rand.New(rand.NewPCG(uint64(seed), 52)), c: newCabinet(), dir: t.TempDir(),
		writers: map[int]*writer{}, lines: map[string][]string{}, seen: map[string]bool{}, texts: map[string]string{}, others: map[string]bool{}, read: map[string]string{}, known: map[string]bool{}, was: map[string]map[string]bool{}, here: map[string]string{}}
	// The seeds that have found something before stay the stories that they were.
	s.more, s.kept = seed%3 == 1, t.TempDir()
	c := s.c
	c.slow = time.Duration(s.r.IntN(6000)) * time.Millisecond
	c.folders["open/in"], c.folders["open/out"] = true, true
	delete(c.files, "open/Plan.txt")
	for _, p := range []string{"open/a.txt", "open/b.txt", "open/in/a.txt", "open/in/c.txt"} {
		s.theirs = append(s.theirs, "theirs in "+p+"\n")
		c.save(p, "theirs in "+p+"\n")
	}
	// All of these are asked with the lock of the cabinet, or right after it.
	c.fail = func(what, _ string) error {
		if what != "list" && s.dice.IntN(10) == 0 {
			return []error{ErrOffline, ErrSignedOut, ErrLocked}[s.dice.IntN(3)]
		}
		return nil
	}
	c.lose = func(string, string) bool { return s.dice.IntN(10) == 0 }
	c.delays = func(string, string) (by time.Duration) {
		c.with(func() {
			if s.dice.IntN(12) == 0 {
				by = time.Duration(1+s.dice.IntN(90)) * time.Second
			}
		})
		return by
	}
	c.arrives = func(what, p string) {
		c.with(func() {
			if s.dice.IntN(12) == 0 {
				s.note("  while %s %s arrives", what, p)
				s.somebody(s.dice)
			}
		})
	}
	if seed%2 == 0 {
		s.disk = t.TempDir()
	}
	s.start()
	return s
}

func (s *story) note(format string, args ...any) {
	s.said.Lock()
	defer s.said.Unlock()
	s.log = append(s.log, time.Now().Format("15:04:05.0 ")+fmt.Sprintf(format, args...))
}

// unsaved says whether a program has heard that a file is not there when it wanted to save it. Its folder can have another name by now.
func (s *story) unsaved(p string) bool {
	s.said.Lock()
	defer s.said.Unlock()
	return slices.ContainsFunc(s.log, func(line string) bool {
		// Or it has given the last version another name, and could not take that back.
		saved := strings.Contains(line, "/"+path.Base(p)+" is saved by ") || strings.Contains(line, "/"+path.Base(p)+"~ is moved to ")
		return saved && strings.HasSuffix(line, ErrNotFound.Error())
	})
}

func (s *story) fail(format string, args ...any) {
	s.Helper()
	s.Fatalf("seed %d: %s\n%s", s.seed, fmt.Sprintf(format, args...), strings.Join(s.log, "\n"))
}

func (s *story) hearsLog(format string, args ...any) {
	s.note("  log: "+format, args...)
	if strings.HasSuffix(format, "because it was moved on SharePoint") {
		s.said.Lock()
		defer s.said.Unlock()
		s.went = append(s.went, [2]string{args[0].(string), args[1].(string)})
	}
}

func (s *story) start() {
	s.c.with(func() { s.c.open, s.c.deleting = []string{"open"}, []string{"open"} })
	var copies *Copies
	if s.disk != "" {
		var err error
		if copies, err = OpenCopies(s.disk, 1<<24); err != nil {
			s.Fatal(err)
		}
	}
	s.d, s.brake = New(stiller{still{s.c}}, NewMemory(1<<20), copies, "x"), &counter{most: 100_000}
	s.d.began = func(int) string {
		if s.goOn {
			return "long ago"
		}
		return ""
	}
	s.d.Trouble = s.hears
	s.d.Brake = s.brake
	if err := s.d.Allow([]string{"open"}, s.dir, s.hearsLog); err != nil {
		s.Fatal(err)
	}
	s.d.AllowDeleting([]string{"open"})
	// None of them ends before the drive does.
	runsHere(s.d, func(int) bool { return true })
}

// any picks one of some files or folders, in an order that is the same each time.
func anyOf(r *rand.Rand, all []string) string {
	if len(all) == 0 {
		return ""
	}
	slices.Sort(all)
	return all[r.IntN(len(all))]
}

// somewhere is a path for a file, mostly one of a few.
func somewhere(r *rand.Rand) string {
	return []string{"open", "open/in", "open/out", "open/on"}[r.IntN(4)] + "/" + []string{"a", "b", "c", "d"}[r.IntN(4)] + ".txt"
}

// somebody does something on SharePoint. The lock of the cabinet is held.
func (s *story) somebody(r *rand.Rand) {
	c := s.c
	s.remember()
	files, folders := []string{}, []string{}
	for p := range c.files {
		if below("open", p) {
			files = append(files, p)
		}
	}
	for p := range c.folders {
		if p != "open" && below("open", p) {
			folders = append(folders, p)
		}
	}
	at, to := anyOf(r, files), somewhere(r)
	switch what := r.IntN(10); {
	case what < 5:
		if r.IntN(4) == 0 {
			at = to
		}
		if at == "" || !c.folders[parent(at)] {
			return
		}
		s.n++
		line, text := fmt.Sprintf("theirs %d\n", s.n), ""
		if f := c.files[at]; f != nil {
			text = string(f.data)
		}
		s.theirs = append(s.theirs, line)
		c.store(at, []byte(text+line))
		s.note("somebody saves %s: %q", at, text+line)
	case what == 5 && at != "":
		number := fmt.Sprint("bin", len(c.bin))
		s.others[number] = true
		c.bin = append(c.bin, &binned{number: number, path: at, file: c.files[at]})
		delete(c.files, at)
		s.note("somebody deletes %s", at)
	case what == 6 && at != "" && c.folders[parent(to)] && c.files[to] == nil:
		f := c.files[at]
		delete(c.files, at)
		f.version++
		c.files[to] = f
		s.note("somebody moves %s to %s", at, to)
	case what == 7 && s.seed%5 == 2 && r.IntN(2) == 0:
		// All that is in it goes into the bin with it.
		if at := anyOf(r, folders); at != "" {
			for _, p := range slices.Sorted(maps.Keys(c.files)) {
				if below(at, p) {
					number := fmt.Sprint("bin", len(c.bin))
					s.others[number] = true
					c.bin = append(c.bin, &binned{number: number, path: p, file: c.files[p]})
					delete(c.files, p)
				}
			}
			delete(c.folders, at)
			delete(c.numbers, at)
			s.note("somebody deletes the folder %s", at)
		}
	case what == 7:
		if at, to := anyOf(r, folders), []string{"open/in", "open/on", "open/out"}[r.IntN(3)]; at != "" && !c.folders[to] {
			for p, f := range maps.Clone(c.files) {
				if below(at, p) {
					delete(c.files, p)
					c.files[to+p[len(at):]] = f
				}
			}
			delete(c.folders, at)
			c.folders[to] = true
			c.number(at)
			c.numbers[to] = c.numbers[at]
			delete(c.numbers, at)
			s.note("somebody moves the folder %s to %s", at, to)
		}
	case what == 8 && at != "":
		c.files[at].version++
		s.note("%s has a new tag", at)
	}
	s.remember()
}

// remember notes what is in each version that is there now. The lock is held.
func (s *story) remember() {
	for _, f := range s.c.files {
		s.texts[f.etag()] = string(f.data)
	}
}

// keeps notes that a text is in a file now. A program that has not read what another one here saved writes over that, as on any disk.
func (s *story) keeps(p, text, line string) {
	for one := range s.was[p] {
		if !strings.Contains("\n"+text, "\n"+one) {
			s.known[one] = true
		}
	}
	s.under(p, line)
	s.here[p] = text
	s.lines[p] = append(slices.DeleteFunc(s.lines[p], func(one string) bool { return !strings.Contains("\n"+text, "\n"+one) }), line)
	// The files that others have open under this name are not this one any more, or have another text in them.
	for _, w := range s.writers {
		if w.at == p && w.open != nil && w.text != text {
			w.open.Done()
			w.open = nil
		}
	}
}

// under notes lines that were saved here under a name.
func (s *story) under(p string, lines ...string) {
	if s.was[p] == nil {
		s.was[p] = map[string]bool{}
	}
	for _, line := range lines {
		s.was[p][line] = true
	}
}

// reads has a program take a file onto its screen.
func (s *story) reads(who int, p string) *writer {
	s.leaves(who)
	f, err := s.d.Open(s.Context(), p)
	if err != nil {
		return nil
	}
	f.By(who).Shared()
	buf := make([]byte, 8192)
	size, err := f.ReadAt(s.Context(), buf, 0)
	if !errors.Is(err, io.EOF) {
		f.Done()
		return nil
	}
	w := &writer{at: p, text: string(buf[:size])}
	if s.r.IntN(2) == 0 {
		w.open = f
	} else {
		f.Done()
	}
	s.writers[who] = w
	s.read[fmt.Sprint(who, p)] = w.text
	s.note("%s is read by %d: %q", p, who, w.text)
	return w
}

func (s *story) leaves(who int) {
	if w := s.writers[who]; w != nil && w.open != nil {
		w.open.Done()
	}
	delete(s.writers, who)
}

// saves has a program write what is on its screen, with one more line.
func (s *story) saves(who int, w *writer) {
	line := ""
	s.c.with(func() { s.n++; line = fmt.Sprintf("line %d\n", s.n) })
	text, how := w.text+line, s.r.IntN(ways+3)
	var err error
	if w.open != nil && s.r.IntN(2) == 0 {
		// Into the file that it has open, wherever that is by now.
		how = -1
		if _, err = w.open.WriteAt(s.Context(), []byte(line), int64(len(w.text))); err == nil {
			err = w.open.Flush()
		}
	} else {
		if w.open != nil {
			w.open.Done()
			w.open = nil
		}
		if s.read[fmt.Sprint(who, w.at)] == "" {
			// The file that it means was new, and got another name before it was anywhere else. If there is another one now, the
			// program writes over that like one that has read nothing.
			if e, err := s.d.Lookup(s.Context(), w.at); err == nil {
				s.shows(w.at, e)
			}
		}
		err = s.write(w.at, text, how, who)
	}
	s.note("%s is saved by %d, %d: %q: %v", w.at, who, how, text, err)
	if err != nil || how < 0 && (w.open.gone.Load() || s.dead(w.open)) {
		// On any disk, nobody sees what is written to a file that was deleted.
		return
	}
	w.text = text
	s.read[fmt.Sprint(who, w.at)] = text
	at := s.now(who, w.at)
	s.read[fmt.Sprint(who, at)] = text
	s.keeps(at, text, line)
	if how < 0 {
		// Its folder can have another name by now, also when the program that gave it that has heard of an error. Others who have the
		// same version from there go on from this one.
		s.under(w.open.here().path, line)
	}
}

// makes has a program write a file that is not there yet, and hear it if there is one after all.
func (s *story) makes(who int, p string) {
	f, err := s.d.Create(By(s.Context(), who), p, true)
	if err != nil {
		return
	}
	line := ""
	s.c.with(func() { s.n++; line = fmt.Sprintf("line %d\n", s.n) })
	put(s.T, f.Shared(), line)
	shut(s.T, f)
	s.writers[who] = &writer{at: p, text: line}
	s.read[fmt.Sprint(who, p)] = line
	s.note("%s is new, by %d: %q", p, who, line)
	at := s.now(who, p)
	s.read[fmt.Sprint(who, at)] = line
	s.keeps(at, line, line)
}

func (s *story) write(p, text string, how, who int) error {
	ctx := By(s.Context(), who)
	switch how {
	case ways:
		// It deletes the old one, and then it writes the new one.
		if err := s.deletes(p, who); err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		if over, err := s.d.Lookup(s.Context(), p); err == nil && s.read[fmt.Sprint(who, p)] == "" {
			// What it has deleted was only here, and somebody else has a file with that name. It has never read that, and writes over it.
			s.shows(p, over)
		}
	case ways + 1:
		// As sed -i.bak, and as many programs that keep one old version.
		bak := p + ".bak"
		if err := s.deletes(bak, who); err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		if err := s.moves(p, bak, who); err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
	case ways + 2:
		// A new file beside it, the old one is deleted, and the new one gets its name. Windows does not say who.
		tmp := path.Dir(p) + "/y.tmp"
		if err := saves(s.T, s.d, tmp, text, 0, who); err != nil {
			return err
		}
		if err := s.deletes(p, 0); err != nil && !errors.Is(err, ErrNotFound) {
			return errors.Join(err, s.d.Remove(ctx, tmp, nil))
		}
		return s.d.Rename(s.Context(), tmp, p, true)
	default:
		return saves(s.T, s.d, p, text, how, who)
	}
	return saves(s.T, s.d, p, text, 0, who)
}

// deletes looks at a file and deletes it, sometimes a while later.
func (s *story) deletes(p string, who int) error {
	p = s.now(who, p)
	e, err := s.d.Lookup(s.Context(), p)
	if err != nil {
		return err
	}
	if s.r.IntN(4) == 0 {
		time.Sleep(time.Duration(s.r.IntN(5000)) * time.Millisecond)
	}
	s.other(p)
	s.shows(p, e)
	isNew, ctx, beside, text := s.onlyHere(e), s.Context(), "", holds(e)
	if to := s.goes(e.draft); to != nil && to.now() == "" && strings.Contains(p, "(conflict") {
		// It has got this name because somebody else had saved the file too, and what is in it is nowhere else, also when an attempt to
		// send it got no answer.
		beside = text
	}
	if who != 0 {
		ctx = By(ctx, who)
	}
	err = s.d.Remove(ctx, p, &e)
	s.note("%s is deleted by %d: %v", p, who, err)
	if err == nil {
		s.drops(text)
		s.knows(strings.Join(slices.Collect(maps.Keys(s.was[p])), ""))
		delete(s.lines, p)
		for at, lines := range s.lines {
			s.lines[at] = slices.DeleteFunc(lines, func(line string) bool { return strings.Contains(beside, "\n"+line) })
		}
		if isNew {
			s.unread(p)
		}
		s.gone(p)
	}
	return err
}

// holds returns what is on this disk of something that was saved here, with a new line before it.
func holds(e Entry) string {
	if e.draft == nil {
		return ""
	}
	e.draft.io.RLock()
	defer e.draft.io.RUnlock()
	data, _ := os.ReadFile(e.draft.out.file(e.draft.id))
	return "\n" + string(data)
}

// onlyHere says whether nothing of a file has ever gone out. Whatever has its name later has nothing to do with it.
func (s *story) onlyHere(e Entry) bool {
	to := s.goes(e.draft)
	return to != nil && to.now() == "" && len(to.unanswered()) == 0
}

// goes is where a draft goes to, or nil.
func (s *story) goes(d *draft) *target {
	if d == nil {
		return nil
	}
	o := s.d.out.Load()
	o.mu.Lock()
	defer o.mu.Unlock()
	return d.to
}

// dead says whether nobody finds what is written to an open file.
func (s *story) dead(f *File) bool {
	d := f.draft
	if d == nil {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.dead
}

// unread has all programs forget a file.
func (s *story) unread(p string) {
	for who := range 5 {
		delete(s.read, fmt.Sprint(who, p))
	}
}

// shows notes what a program sees of a file that it is about to delete. It says whether that is another text than what was saved here
// last, which has a name of its own then.
func (s *story) shows(p string, e Entry) (other bool) {
	tag := e.ETag
	if to := s.goes(e.draft); to != nil {
		// What was saved here is on the server too, or on its way there.
		tag = to.now()
	}
	s.c.with(func() {
		s.remember()
		if text, is := s.texts[tag]; is {
			s.seen[text] = true
			s.knows(text)
			other = e.draft == nil && text != s.here[p]
		}
	})
	if e.draft != nil {
		s.knows(s.here[p])
	}
	return other
}

// knows notes the lines of a text that a program puts away on purpose.
func (s *story) knows(text string) {
	for line := range strings.Lines(text) {
		s.known[line] = true
	}
}

// gone notes that a file is not there any more. Whoever has it open writes to nothing.
func (s *story) gone(p string) {
	for _, w := range s.writers {
		if w.at == p && w.open != nil {
			w.open.Done()
			w.open = nil
		}
	}
}

// moves gives a file or a folder another place.
func (s *story) moves(from, to string, who int) error {
	from, to = s.now(who, from), s.now(who, to)
	e, err := s.d.Lookup(s.Context(), from)
	if err != nil {
		return err
	}
	other, isNew, under := false, s.onlyHere(e), ""
	if !e.Folder {
		other = s.shows(from, e)
		if over, err := s.d.Lookup(s.Context(), to); err == nil && s.read[fmt.Sprint(who, to)] == "" {
			// It has never read that, and is told to put another one in its place.
			s.shows(to, over)
			under = holds(over)
		}
	}
	ctx := s.Context()
	if who != 0 {
		ctx = By(ctx, who)
	}
	err = s.d.Rename(ctx, from, to, true)
	s.note("%s is moved to %s by %d: %v", from, to, who, err)
	if err != nil {
		if _, there := s.d.Lookup(s.Context(), to); e.Folder && errors.Is(there, ErrNotFound) {
			// The server can have done it all the same, and what was saved in it is under the new name after that.
			for p, lines := range maps.Clone(s.was) {
				if below(from, p) {
					s.under(to+p[len(from):], slices.Collect(maps.Keys(lines))...)
				}
			}
		}
		return err
	}
	s.drops(under)
	for key, text := range s.read {
		// Who has read a file there, and another one before under the name that it has now, may write over it with that.
		if by, p := key[:1], key[1:]; e.Folder && below(from, p) && s.read[by+to+p[len(from):]] != "" {
			s.knows(text)
		}
	}
	for p, text := range maps.Clone(s.here) {
		if below(from, p) {
			delete(s.here, p)
			s.here[to+p[len(from):]] = text
		}
	}
	was := s.lines
	s.lines = map[string][]string{}
	for p, lines := range was {
		switch {
		case below(from, p) && !(other && p == from):
			s.lines[to+p[len(from):]] = lines
			s.under(to+p[len(from):], lines...)
		case p != to:
			s.lines[p] = append(s.lines[p], lines...)
		}
	}
	if isNew {
		s.unread(from)
	}
	s.gone(to)
	s.knows(s.read[fmt.Sprint(who, to)])
	for _, w := range s.writers {
		// A program that has only the text goes on under the old name, and one with the file goes along.
		if w.open != nil && below(from, w.at) {
			w.at = to + w.at[len(from):]
		}
	}
	return nil
}

// clears deletes a folder with all that is in it, as rm -r does.
func (s *story) clears(p string, who int) error {
	all, err := s.d.List(s.Context(), p)
	if err != nil {
		return err
	}
	var errs []error
	for _, e := range all {
		if at := path.Join(p, e.Name); e.Folder {
			errs = append(errs, s.clears(at, who))
		} else {
			errs = append(errs, s.deletes(at, who))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	err = s.d.Remove(By(s.Context(), who), p, nil)
	s.note("the folder %s is deleted by %d: %v", p, who, err)
	return err
}

func (s *story) run() {
	for range 50 {
		time.Sleep([]time.Duration{100 * time.Millisecond, 2 * time.Second, 40 * time.Second, 15 * time.Minute}[s.r.IntN(4)])
		if s.disk != "" {
			// The service does that every other second.
			s.d.Rest()
			synctest.Wait()
		}
		s.follows()
		who, p := 1+s.r.IntN(4), somewhere(s.r)
		w := s.writers[who]
		if s.busier != nil && s.r.IntN(4) == 0 {
			s.busier()
			continue
		}
		if s.more {
			old := strings.TrimSuffix(p, ".txt") + ".old"
			switch s.r.IntN(16) {
			case 0, 1:
				_ = s.moves(p, old, []int{0, who}[s.r.IntN(2)])
				continue
			case 2:
				s.closes()
				continue
			case 3, 4, 5:
				p = old
			}
		}
		switch what := s.r.IntN(20); {
		case what < 3 || what < 9 && w == nil:
			if s.reads(who, p) == nil && s.r.IntN(2) == 0 {
				s.makes(who, p)
			}
		case what < 9:
			s.saves(who, w)
		case what == 9:
			_ = s.deletes(p, who)
		case what == 10:
			_ = s.deletes(p, 0)
		case what == 11, what == 12:
			_ = s.moves(p, somewhere(s.r), who)
		case what == 13, what == 14:
			_ = s.moves([]string{"open/in", "open/out", "open/on"}[s.r.IntN(3)], []string{"open/in", "open/out", "open/on"}[s.r.IntN(3)], who)
		case what == 15:
			if s.r.IntN(3) == 0 {
				_ = s.clears([]string{"open/in", "open/out", "open/on"}[s.r.IntN(3)], who)
			}
		case what == 16:
			_, err := s.d.Mkdir(s.Context(), []string{"open/in", "open/out", "open/on"}[s.r.IntN(3)])
			s.note("a folder is made: %v", err)
		case what < 19:
			s.c.with(func() { s.somebody(s.r) })
		case s.r.IntN(2) == 0:
			s.again()
		}
	}
	for _, who := range slices.Sorted(maps.Keys(s.writers)) {
		s.leaves(who)
	}
	s.ends()
}

// closes has somebody close the folder and open it again some time later.
func (s *story) closes() {
	tell := s.hearsLog
	if err := s.d.Allow(nil, s.dir, tell); err != nil {
		s.fail("closing: %v", err)
	}
	s.d.AllowDeleting(nil)
	at, err := s.d.Rescue(s.kept)
	s.note("the folder is closed, and %d files are kept: %v", len(at), err)
	time.Sleep([]time.Duration{time.Second, time.Minute, time.Hour}[s.r.IntN(3)])
	if err := s.d.Allow([]string{"open"}, s.dir, tell); err != nil {
		s.fail("opening: %v", err)
	}
	s.d.AllowDeleting([]string{"open"})
	s.note("the folder is open again")
}

// again ends the drive in the middle of what it does, and starts another one with what is on the disk at that moment.
func (s *story) again() {
	for _, who := range slices.Sorted(maps.Keys(s.writers)) {
		if w := s.writers[who]; s.goOn {
			// Its file is closed, and what it has on the screen stays there.
			if w.open != nil {
				w.open.Done()
				w.open = nil
			}
			continue
		}
		s.leaves(who)
	}
	if s.orders != nil {
		s.orders.ends()
	}
	if !s.goOn {
		// Those that come later are other programs, and have read nothing.
		clear(s.read)
	}
	synctest.Wait()
	s.c.with(func() { s.note("the end, and another begin") })
	// What the disk says that waits goes out at the next start, and so it has to be what waits now.
	if on, err := Unsent(s.dir, []string{"open"}); err != nil {
		s.fail("the records: %v", err)
	} else if now := s.d.Changes(); slices.ContainsFunc(on, func(one Change) bool {
		// What was saved in a file whose deletion waits is on the disk too.
		return !slices.ContainsFunc(now, func(c Change) bool { return c.Path == one.Path }) && !s.judgedNow(one.Path)
	}) {
		s.fail("the disk says that %+v waits, and of that only %+v does", on, now)
	}
	s.looksAway()
	if s.goOn {
		s.d.Keep()
	}
	was := map[string][]byte{}
	for _, at := range left(s.T, s.dir) {
		was[at], _ = os.ReadFile(at)
	}
	stops(s.T, s.d)
	o := s.d.out.Load()
	for {
		o.mu.Lock()
		busy, moved := o.busy > 0, o.moved
		for _, a := range o.aways {
			// What a program has deleted, or has given the name of a backup, may be on its way too, and goes no further than that.
			busy = busy || a.verdict != nil || a.backup
		}
		o.mu.Unlock()
		if !busy {
			break
		}
		<-moved
	}
	for on := 1; on > 0; time.Sleep(time.Second) {
		// So does a deletion that is on its way when a program saves something new in its place, and nothing above knows of that one any more.
		s.c.with(func() { on = s.c.on })
	}
	synctest.Wait()
	for _, at := range left(s.T, s.dir) {
		os.Remove(at)
	}
	for at, data := range was {
		os.WriteFile(at, data, 0o600)
	}
	s.c.requests()
	s.start()
	// A new file that somebody deleted before anybody knew whether it had arrived is still to go.
	var late []string
	next := s.d.out.Load()
	next.mu.Lock()
	for p := range next.ghosts {
		late = append(late, "recycle "+p)
	}
	next.mu.Unlock()
	s.looksIn()
	time.Sleep([]time.Duration{time.Second, time.Minute, time.Hour}[s.r.IntN(3)])
	for _, one := range s.c.requests() {
		if !strings.HasPrefix(one, "restore ") && !slices.Contains(late, one) {
			s.fail("a new start did this: %s", one)
		}
	}
}

func (s *story) ends() {
	c := s.c
	if s.busier != nil {
		defer s.claims()
	}
	synctest.Wait()
	c.with(func() {
		c.fail, c.lose, c.delays, c.arrives = nil, nil, nil, nil
		s.note("the connection is good, and nobody does anything")
	})
	s.d.Retry()
	time.Sleep(time.Hour)
	s.follows()
	// Something can wait for a folder that nobody finds any more. It is on this computer then.
	waits := ""
	in := func(dir string) {
		_ = filepath.WalkDir(dir, func(at string, e os.DirEntry, _ error) error {
			if e != nil && !e.IsDir() {
				data, _ := os.ReadFile(at)
				waits += "\n" + string(data)
			}
			return nil
		})
	}
	in(s.kept)
	if len(s.d.Changes()) > 0 {
		in(s.dir)
		// Of some, only a part is here, because the server did not answer while a program wrote. That program has heard it.
		if len(s.d.out.Load().voyages) == 0 && slices.ContainsFunc(s.d.Changes(), func(one Change) bool {
			// Or it has put the last version away, and its folder was gone when it wanted to write the new one. There may be another one by now.
			return !strings.HasPrefix(one.Why, "not all of it could be saved") && !(one.Why == errOwn.Error() && (!s.c.folders[parent(one.Path)] || s.unsaved(strings.TrimSuffix(one.Path, "~"))))
		}) {
			s.fail("%+v did not go out", s.d.Changes())
		}
	}
	c.mu.Lock()
	all, older, copies := map[string]string{}, "", ""
	for p, f := range c.files {
		all[p] = "\n" + string(f.data)
		if strings.Contains(p, "(conflict") {
			// Programs here that went by the same version have one copy together, and write over each other there. What was written over
			// before the copy went out is nowhere.
			copies += "\n" + strings.Join(f.older, "\n")
		}
		older += "\n" + strings.Join(f.older, "\n")
		if strings.Contains(p, ".tmp") || strings.Contains(p, "~") {
			defer s.fail("%s went out: %q", p, f.data)
		}
	}
	// here are the contents that came from here, and need no other reason to be in the bin than that somebody deleted them.
	here := maps.Clone(c.sent)
	for i, b := range c.bin {
		if b.file == nil || b.back {
			continue
		}
		all["bin "+strconv.Itoa(i)] = "\n" + string(b.file.data)
		older += "\n" + strings.Join(b.file.older, "\n")
		if text := string(b.file.data); !s.others[b.number] && !s.seen[text] && !here[text] {
			defer s.fail("%s was deleted with %q in it, which nobody here has seen", b.path, text)
		}
	}
	c.mu.Unlock()
	for _, line := range slices.Concat(s.theirs, slices.Concat(slices.Collect(maps.Values(s.lines))...)) {
		has := func(data string) bool { return strings.Contains(data, "\n"+line) }
		if !slices.ContainsFunc(slices.Collect(maps.Values(all)), has) && !has(waits) && !(s.known[line] && has(older)) && !(strings.HasPrefix(line, "line") && (has(copies) || s.known[line] && copies != "")) {
			s.fail("%q is gone. There is %q", line, all)
		}
	}
	if len(s.d.Changes()) == 0 {
		there := c.names()
		for _, w := range s.windows {
			// The mount does that every few seconds.
			w.picture.Look()
		}
		time.Sleep(2 * time.Second)
		for p, w := range s.windows {
			var want []string
			for _, one := range there {
				if one = "open/" + strings.TrimSuffix(one, "/"); parent(one) == p {
					want = append(want, path.Base(one))
				}
			}
			w.mu.Lock()
			shown := slices.DeleteFunc(slices.Sorted(maps.Keys(w.names)), scratch)
			w.mu.Unlock()
			if slices.Sort(want); !slices.Equal(shown, want) {
				s.fail("the window on %s shows %q, and there is %q", p, shown, want)
			}
		}
		looks(s.T, s.d)
		var shown []string
		var walk func(p string)
		walk = func(p string) {
			entries, err := s.d.List(s.Context(), p)
			if err != nil {
				s.fail("%s: %v", p, err)
			}
			for _, e := range entries {
				if at := path.Join(p, e.Name); e.Folder {
					shown = append(shown, strings.TrimPrefix(at, "open/")+"/")
					walk(at)
				} else if !scratch(e.Name) {
					// What a program could not finish stays on this computer.
					shown = append(shown, strings.TrimPrefix(at, "open/"))
				}
			}
		}
		walk("open")
		slices.Sort(shown)
		if there := c.names(); !slices.Equal(shown, there) {
			s.fail("the drive shows %q, and there is %q", shown, there)
		}
	}
	s.looksAway()
	finish(s.T, s.d)
	// A drive that ended while nobody knew what became of a backup would have gone on asking for that long.
	time.Sleep(entombed)
}

// judgedNow says whether a file waits for its deletion.
func (s *story) judgedNow(p string) bool {
	o := s.d.out.Load()
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.aways[p] != nil && o.aways[p].verdict != nil
}

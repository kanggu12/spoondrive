//go:build !windows

package mount

import (
	"bufio"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hanwen/go-fuse/v2/fs"

	"github.com/kanggu12/spoondrive/internal/drive"
)

// own is what the drive has only on a system without drive letters.
type own struct {
	herald  herald
	lookers lookers
	// taken counts how often the kernel was told that a site or a library is gone.
	taken struct {
		sync.Mutex
		out map[string]uint64
	}
	rack rack
}

const (
	// mayLook is how long after a program has listed a folder it may still begin to listen for changes in it. Those that do so do it at
	// once.
	mayLook = 20 * time.Second
	// soonest and latest are the pauses between two looks at who listens.
	soonest, latest = time.Second, 10 * time.Second
	// share is how many times as long as a look took the pause after it is at least.
	share = 50
	// mostListed is how many folders are kept that a program has listed and nobody listens to.
	mostListed = 256
	// breath is the pause after so many news. The kernel keeps a limited number of them for a program that is busy.
	breath, many = 20 * time.Millisecond, 100
)

// managers are the programs in which a person sees what is told, by the names that the kernel has for them.
var managers = []string{"nautilus", "dolphin", "thunar", "nemo", "caja", "pcmanfm", "pcmanfm-qt", "konqueror", "krusader", "doublecmd", "spacefm", "nnn", "io.elementary.f", "cosmic-files"}

// lookers knows the folders that programs have listed, and those that a program listens to.
type lookers struct {
	mu sync.Mutex
	// all are these folders, by their numbers.
	all map[uint64]*looked
	// goes is whether somebody goes round, and wake calls that one early.
	goes bool
	wake chan struct{}
	// windows is what there is of Windows, on WSL.
	windows windowsSide
}

// looked is a folder that a program has listed.
type looked struct {
	node    *node
	library Library
	path    string
	picture *drive.Picture
	// listed is when that was last. It is guarded by the lock of the lookers, as is what follows.
	listed time.Time
	// watched is what looks for changes, or nil while no program listens.
	watched *drive.Watched
	// person is whether one of these is a program in which a person sees the folder.
	person bool
	// windows is what Explorer says for it in the windows that show it.
	windows []string
	// mine is whether a program here did something in it that Explorer was not told of yet.
	mine bool
	// late is above 0 when something was new in it in this round or the one before. A window that is seen only now may not have it.
	late int
}

// listed notes what a program gets of a folder. windows is whether that is one of Windows.
func (t *tree) listed(n *node, p string, all []drive.Entry, windows bool) {
	l := &t.lookers
	l.mu.Lock()
	defer l.mu.Unlock()
	if windows {
		l.windows.listed = time.Now()
	}
	ino := n.StableAttr().Ino
	one := l.all[ino]
	if one != nil && (one.path != p || one.node != n) {
		// It has another name now, or is another folder with the same number.
		l.leave(ino)
		one = nil
	}
	if one == nil {
		if l.all == nil {
			l.all, l.wake = map[uint64]*looked{}, make(chan struct{}, 1)
		}
		l.forget()
		one = &looked{node: n, library: n.library, path: p}
		one.picture = n.library.Drive.Picture(p, 0, func(news drive.News) drive.Heard { return t.say(one, news) })
		l.all[ino] = one
	}
	one.listed = time.Now()
	if itself := one.picture.Gave(all, one.watched != nil); one.watched != nil && itself {
		one.watched.Touch()
	}
	switch {
	case !l.goes:
		l.goes = true
		go t.goRound()
	case one.watched == nil, windows && len(one.windows) == 0:
		// The second is a window of Explorer that the drive does not know yet, such as one that has just gone along.
		select {
		case l.wake <- struct{}{}:
		default:
		}
	}
}

// forget makes room for one more folder. Those that a program listens to stay. mu is held.
func (l *lookers) forget() {
	free := 0
	oldest, at := uint64(0), time.Time{}
	for ino, one := range l.all {
		if one.watched != nil {
			continue
		}
		if free++; free == 1 || one.listed.Before(at) {
			oldest, at = ino, one.listed
		}
	}
	if free >= mostListed {
		delete(l.all, oldest)
	}
}

// leave ends what is done for a folder. mu is held.
func (l *lookers) leave(ino uint64) {
	if one := l.all[ino]; one != nil && one.watched != nil {
		one.watched.Stop()
	}
	delete(l.all, ino)
}

// leaveAll ends all of it.
func (l *lookers) leaveAll() {
	l.mu.Lock()
	defer l.mu.Unlock()
	for ino := range l.all {
		l.leave(ino)
	}
	l.windows.never = true
	if l.windows.helper != nil {
		l.windows.helper.Close()
		l.windows.helper = nil
	}
}

// did notes that a program on this computer has done something with a name in a folder. The kernel tells everybody of that by itself.
func (n *node) did(name string) {
	l := &n.tree.lookers
	l.mu.Lock()
	one := l.all[n.StableAttr().Ino]
	if one != nil && one.node == n {
		n.tree.mine(one)
	}
	l.mu.Unlock()
	if one != nil && one.node == n {
		one.picture.Did(name)
	}
}

// goRound finds out who listens, for as long as somebody does or may begin to.
func (t *tree) goRound() {
	l := &t.lookers
	pause, least := soonest, time.Duration(0)
	for {
		wait := time.NewTimer(pause)
		select {
		case <-wait.C:
		case <-l.wake:
			// Another folder. A program needs a moment until it listens, and one that goes through all folders does this all the time.
			wait.Stop()
			time.Sleep(max(min(pause, soonest), least))
		}
		youngest, took, more := t.look()
		if !more {
			return
		}
		// Soon at first, and then less and less often.
		least = share * took
		pause = max(min(max(youngest, soonest), latest), least)
	}
}

// look finds out once who listens. It returns how long ago the last folder was listed that nobody listens to, how long it took this
// computer to find out, and whether there is any use in another look.
func (t *tree) look() (youngest, took time.Duration, more bool) {
	l := &t.lookers
	began := time.Now()
	listen := listeners(t.herald.folder)
	took = time.Since(began)
	explorer := t.inExplorer()
	var starts []start
	// again are windows that show a folder as it was before the news, which nobody told them.
	var again []string
	l.mu.Lock()
	youngest = latest
	for ino, one := range l.all {
		people, is := listen[ino]
		known := one.windows
		one.windows = explorer[path.Join(one.library.Name, one.path)]
		if one.late > 0 {
			one.late--
			again = append(again, slices.DeleteFunc(slices.Clone(one.windows), func(at string) bool { return slices.Contains(known, at) })...)
		}
		is = is || len(one.windows) > 0
		one.person = people || len(one.windows) > 0
		ago := time.Since(one.listed)
		switch {
		case t.ending.Load() || !t.has(one.library):
			// The library was taken off, or all of it goes.
			l.leave(ino)
		case is && one.watched == nil:
			starts = append(starts, start{one, ino})
		case is:
			// A file can come back by itself, when SharePoint did not delete it or somebody took it out of the recycle bin.
			one.picture.Look()
		case ago > mayLook:
			l.leave(ino)
		default:
			// This is also for one that somebody has listened to until now. Another program, or the same window, can have listed it since the
			// system or Windows said who listens, and nothing lists it again after that.
			youngest = min(youngest, ago)
		}
	}
	// The helper on Windows ends in a later round.
	more = len(l.all) > 0 || l.windows.helper != nil || l.windows.starts
	l.goes = more
	helper := l.windows.helper
	l.mu.Unlock()
	t.start(starts)
	if helper != nil {
		for _, at := range again {
			// When it fails, the next look finds out what is the matter.
			_ = helper.Again(at)
		}
	}
	return youngest, took, more
}

// start is a folder that a program listens to, by its number.
type start struct {
	one *looked
	ino uint64
}

// start has the drive look for changes in some folders.
func (t *tree) start(some []start) {
	l := &t.lookers
	for _, s := range some {
		w := s.one.library.Drive.Watch(s.one.path, func(gone bool) { t.heard(s.one, gone) })
		l.mu.Lock()
		still := l.all[s.ino] == s.one
		if still {
			s.one.watched = w
		}
		l.mu.Unlock()
		if !still {
			w.Stop()
			continue
		}
		// The new listing may have come before anybody listened.
		s.one.picture.Look()
	}
}

// has says whether a library is in the folder.
func (t *tree) has(lib Library) bool {
	site, name, _ := strings.Cut(lib.Name, "/")
	now, there := t.library(site, name)
	return there && now.Drive == lib.Drive
}

// out notes that the kernel has taken a site or a library out, and outs returns how often that was so.
func (t *tree) out(site, name string) {
	t.taken.Lock()
	defer t.taken.Unlock()
	if t.taken.out == nil {
		t.taken.out = map[string]uint64{}
	}
	t.taken.out[site+"/"+name]++
}

func (t *tree) outs(site, name string) uint64 {
	t.taken.Lock()
	defer t.taken.Unlock()
	return t.taken.out[site+"/"+name]
}

// rack is what open windows show of the libraries.
type rack struct {
	mu sync.Mutex
	// shown are the names of the libraries that they have heard of last, while telling. One at a time tells them: several would pile up
	// when libraries come and go in a hurry, and a window could hear last what was true first.
	shown   map[string][]string
	telling bool
}

// others tells whoever has the folder or a site of it in view that other libraries are on now, until they have heard of all.
func (t *tree) others(root *fs.Inode) {
	r := &t.rack
	for {
		r.mu.Lock()
		before, now := r.shown, t.contents()
		if maps.EqualFunc(before, now, slices.Equal) || t.ending.Load() {
			r.shown, r.telling = nil, false
			r.mu.Unlock()
			return
		}
		r.mu.Unlock()
		shown := t.othersThan(root, before, now)
		r.mu.Lock()
		r.shown = shown
		r.mu.Unlock()
	}
}

// othersThan tells them of the difference, and returns what they show after that.
func (t *tree) othersThan(root *fs.Inode, before, now map[string][]string) map[string][]string {
	listen := listeners(t.herald.folder)
	// What was true a moment ago is of no use to anybody, and to insist on it would keep the next news waiting.
	still := func() bool { return maps.EqualFunc(t.contents(), now, slices.Equal) }
	tell := func(in *fs.Inode, at string, was, is []string) []string {
		if in == nil {
			return is
		}
		if _, some := listen[in.StableAttr().Ino]; !some {
			return is
		}
		shown := slices.Clone(was)
		say := func(what deed, names, but []string) {
			for _, name := range names {
				if slices.Contains(but, name) || !t.insist(errand{order{Deed: what, Folder: true, In: at, Name: name}, in, drive.Entry{Name: name, Folder: true}}, still) {
					continue
				}
				if what == came {
					shown = append(shown, name)
				} else {
					shown = slices.DeleteFunc(shown, func(n string) bool { return n == name })
				}
			}
		}
		say(gone, was, is)
		say(came, is, was)
		slices.Sort(shown)
		return shown
	}
	shown := map[string][]string{}
	for _, site := range tell(root, t.herald.folder, slices.Sorted(maps.Keys(before)), slices.Sorted(maps.Keys(now))) {
		was, there := before[site]
		is, has := now[site]
		switch {
		case !has:
			// They could not be told that it is gone.
			shown[site] = was
		case !there:
			shown[site] = is
		default:
			shown[site] = tell(root.GetChild(site), filepath.Join(t.herald.folder, site), was, is)
		}
	}
	return shown
}

// heard passes on that a folder may have another content. It does not wait.
func (t *tree) heard(one *looked, left bool) {
	if !left {
		one.picture.Look()
		return
	}
	go one.picture.Gone(func([]drive.Entry) {
		name, above := one.node.Parent()
		if above == nil || one.path == "" {
			return
		}
		up, ok := above.Operations().(*node)
		if !ok {
			return
		}
		// Whoever listens to it hears that it is gone, and so do those that show the folder above.
		_, e := one.node.now()
		e.Name, e.Folder = name, true
		// It is told once only, and a program can keep the folder above for some seconds.
		go t.insist(errand{order{Deed: gone, Folder: true, In: t.herald.at(one.library, up.where("")), Name: name}, above, e}, func() bool { return true })
	})
}

// insist tells of something that is told only once, and tries again for some seconds when a program is in the way. It stops when that is
// not so any more, and says whether there is nothing more to tell.
func (t *tree) insist(e errand, still func() bool) bool {
	for pause := time.Second; t.herald.tell(e) != nil && pause < 20*time.Second; pause *= 2 {
		for until := time.Now().Add(pause); time.Now().Before(until); time.Sleep(100 * time.Millisecond) {
			if t.ending.Load() || !still() {
				return false
			}
		}
	}
	return true
}

// say has the herald do what is new in a folder.
func (t *tree) say(one *looked, n drive.News) drive.Heard {
	in := t.herald.at(one.library, one.node.where(""))
	told, lost, missed := 0, false, map[string]bool{}
	say := func(what deed, all []drive.Entry) {
		for _, e := range all {
			if e.Draft() && what == touched {
				// Somebody writes to it at this moment, and the kernel tells of that.
				continue
			}
			if lost = lost || t.ending.Load(); lost {
				missed[e.Name] = true
				continue
			}
			err := t.herald.tell(errand{order{Deed: what, Folder: e.Folder, In: in, Name: e.Name}, one.node.EmbeddedInode(), e})
			if err != nil {
				// One name can be another already. Without a herald there is no use in going on.
				missed[e.Name], lost = true, !isNumber(err)
			}
			if told++; told%many == 0 {
				time.Sleep(breath)
			}
		}
	}
	say(gone, n.Gone)
	say(came, n.Came)
	say(changed, n.Changed)
	say(touched, n.Ours)
	t.tellExplorer(one)
	// Of what programs here have written there is nothing that anybody has to see first, and it can be a lot.
	theirs := len(n.Gone)+len(n.Came)+len(n.Changed) > 0
	return drive.Heard{Seen: theirs && t.seen(one), Missed: missed}
}

// seen says whether a person has a folder in view at this moment. They can have closed the window since the last look, or right before the
// news came, and what counts as seen can be deleted.
func (t *tree) seen(one *looked) bool {
	l := &t.lookers
	l.mu.Lock()
	person, helper, windows := one.person, l.windows.helper, one.windows
	l.mu.Unlock()
	if !person {
		return false
	}
	if listeners(t.herald.folder)[one.node.StableAttr().Ino] {
		return true
	}
	if helper == nil || len(windows) == 0 {
		return false
	}
	// What fails here is found out by the next look too.
	now, _ := helper.Windows()
	return slices.ContainsFunc(now, func(w string) bool { return slices.Contains(windows, w) })
}

// listeners returns the numbers of the folders of a drive that programs listen to, and for each whether a person sees that program. The
// system shows it for the programs of the person who runs the drive, and for root for all.
func listeners(folder string) map[uint64]bool {
	major, minor, is := number(folder)
	if !is {
		return nil
	}
	// The kernel writes the number of a drive like this here, and the numbers of folders too.
	device := strconv.FormatUint(uint64(major)<<20|uint64(minor), 16)
	all := map[uint64]bool{}
	here := os.Getpid()
	programs, _ := os.ReadDir("/proc")
	for _, program := range programs {
		pid, err := strconv.Atoi(program.Name())
		if err != nil || pid == here {
			continue
		}
		of := filepath.Join("/proc", program.Name())
		files, err := os.ReadDir(filepath.Join(of, "fd"))
		if err != nil {
			// It is of somebody else, or gone.
			continue
		}
		for _, f := range files {
			if to, err := os.Readlink(filepath.Join(of, "fd", f.Name())); err != nil || to != "anon_inode:inotify" {
				continue
			}
			for _, ino := range listensTo(filepath.Join(of, "fdinfo", f.Name()), device) {
				all[ino] = all[ino] || slices.Contains(managers, strings.ToLower(programOf(pid)))
			}
		}
	}
	return all
}

// listensTo reads the folders of one drive out of what the kernel says about a list of them:
//
//	inotify wd:1 ino:fedcba9876543210 sdev:51 mask:fc6 ignored_mask:0 fhandle-bytes:c ...
func listensTo(about, device string) (all []uint64) {
	f, err := os.Open(about)
	if err != nil {
		return nil
	}
	defer f.Close()
	for lines := bufio.NewScanner(f); lines.Scan(); {
		line := lines.Text()
		if !strings.HasPrefix(line, "inotify ") {
			continue
		}
		var ino, on string
		for word := range strings.FieldsSeq(line) {
			if v, is := strings.CutPrefix(word, "ino:"); is {
				ino = v
			} else if v, is := strings.CutPrefix(word, "sdev:"); is {
				on = v
				break
			}
		}
		if on != device {
			continue
		}
		if n, err := strconv.ParseUint(ino, 16, 64); err == nil {
			all = append(all, n)
		}
	}
	return all
}

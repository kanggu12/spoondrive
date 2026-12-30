package mount

import (
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/kanggu12/spoondrive/internal/drive"
)

const (
	// inView is how long a folder is open until somebody seems to have it on the screen. Explorer keeps the folder of a window open,
	// and a program that only lists one closes it at once.
	inView = time.Second
	// answersItself is how long Windows gives the same listing again without asking here: DirInfoTimeout, and a little more.
	answersItself = 1100 * time.Millisecond
	// few is how many news are told one by one. With more of them Explorer reads the folder once more.
	few = 100
	// mostGone is how many things that went with their folder are told one by one.
	mostGone = 500
	// mostGiven is how many listings are remembered as they were given to programs that do not have them in view.
	mostGiven = 64
	// again is how often what is in view is held against what is known here. The server is not asked for that. A file can come back by
	// itself, when SharePoint did not delete it or somebody took it out of the recycle bin.
	again = 5 * time.Second
)

// The events of the shell, and how they are passed on: with paths, and without waiting for those who listen.
const (
	fileCame, fileGone, folderCame, folderGone, folderOther, fileOther = 0x2, 0x4, 0x8, 0x10, 0x1000, 0x2000
	// folderWent has two paths.
	folderWent = 0x20000

	asPaths = 0x0005 | 0x3000
)

// own is empty here: the drive letter has what is only of Windows.
//
//lint:ignore U1000 the drive has it on both systems
type own struct{}

// changeNotify tells all windows of Explorer that something is another now. The driver has a way too, which said that all went well
// when it was tried, and reached no program.
var changeNotify = windows.NewLazySystemDLL("shell32.dll").NewProc("SHChangeNotify")

// tellShell passes one event on. to is "" for those with one path.
func tellShell(event uintptr, at, to string) {
	p, err := windows.UTF16PtrFromString(at)
	if err != nil || changeNotify.Find() != nil {
		return
	}
	var next *uint16
	if to != "" {
		if next, err = windows.UTF16PtrFromString(to); err != nil {
			return
		}
	}
	_, _, _ = changeNotify.Call(event, asPaths, uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(next)))
}

// views are the folders that programs have open, and what those programs got of them last.
type views struct {
	mu   sync.Mutex
	open map[uint64]*view
	// given are the listings as programs got them. A window shows that until it is told of something newer.
	given map[place]*drive.Picture
	// looks is whether somebody goes through what is open.
	looks bool
	// tell passes an event on.
	tell func(event uintptr, at, to string)
}

// place is a folder in a library as one program has it. What another one lists there is not in its window.
type place struct {
	drive   *drive.Drive
	path    string
	program uint32
}

// view is a folder that a program has open.
type view struct {
	library Library
	path    string
	since   time.Time
	// program is its number, and explorer whether a person sees in it what is told to Windows.
	program  uint32
	explorer bool
	// tried is whether somebody has looked at it already, and watched is what came of that.
	tried   bool
	watched *drive.Watched
}

func (l *letters) Opendir(p string) (int, uint64) {
	defer l.broke()
	l.mu.Lock()
	l.last++
	// The numbers are those of open files too, so that no folder has the number of a file.
	n := l.last
	l.mu.Unlock()
	lib, rest, ours, no := l.find(p)
	if no != 0 || ours {
		// Which libraries there are is known here, and Windows has asked already whether this is there.
		return 0, n
	}
	// Later nobody can say any more which program it is.
	program := uint32(process())
	explorer := strings.EqualFold(programOf(program), "explorer")
	v := &l.views
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.open == nil {
		v.open = map[uint64]*view{}
	}
	v.open[n] = &view{library: lib, path: rest, since: time.Now(), program: program, explorer: explorer}
	if !v.looks {
		v.looks = true
		go l.lookAtViews()
	}
	return 0, n
}

func (l *letters) Releasedir(_ string, n uint64) int {
	defer l.broke()
	v := &l.views
	v.mu.Lock()
	one := v.open[n]
	delete(v.open, n)
	v.mu.Unlock()
	if one != nil && one.watched != nil {
		one.watched.Stop()
	}
	return 0
}

// list returns what is in a folder to the program that has opened it under a number.
func (l *letters) list(lib Library, p string, n uint64) ([]drive.Entry, error) {
	v := &l.views
	v.mu.Lock()
	one := v.open[n]
	v.mu.Unlock()
	if one == nil {
		return lib.Drive.Look(drive.By(l.ctx, process()), p)
	}
	how := lib.Drive.Look
	if one.explorer {
		// At once. What is new in it is told a moment later.
		how = lib.Drive.List
	}
	all, err := how(drive.By(l.ctx, int(one.program)), p)
	if err == nil {
		l.gave(one, lib, p, all)
	}
	return all, err
}

// lookAtViews has the drive look for changes in the folders that stay open, for as long as there are any.
func (l *letters) lookAtViews() {
	v := &l.views
	looked := time.Now()
	for {
		select {
		case <-time.After(inView / 2):
		case <-l.ctx.Done():
			return
		}
		v.mu.Lock()
		if len(v.open) == 0 {
			v.looks = false
			v.mu.Unlock()
			return
		}
		some := map[uint64]*view{}
		for n, one := range v.open {
			if !one.tried && time.Since(one.since) >= inView {
				one.tried, some[n] = true, one
			}
		}
		if time.Since(looked) >= again {
			looked = time.Now()
			for _, one := range v.open {
				if one.watched != nil {
					l.picture(one).Look()
				}
			}
		}
		v.mu.Unlock()
		for n, one := range some {
			// As it is written there. The drive knows it by that name.
			_, rest, no := l.entry(one.library, one.path)
			if no != 0 {
				continue
			}
			v.mu.Lock()
			one.path = rest
			x := l.picture(one)
			v.mu.Unlock()
			w := one.library.Drive.Watch(rest, func(gone bool) { l.news(one, x, gone) })
			v.mu.Lock()
			still := v.open[n] == one
			if still {
				one.watched = w
			}
			v.mu.Unlock()
			if !still {
				w.Stop()
				continue
			}
			// The new listing may have come before anybody listened.
			x.Look()
		}
	}
}

// picture is what the program that has opened a folder shows of it, as far as that is known. mu is held.
func (l *letters) picture(one *view) *drive.Picture {
	v, lib, p := &l.views, one.library, one.path
	at := place{lib.Drive, p, one.program}
	if x := v.given[at]; x != nil {
		return x
	}
	if v.given == nil {
		v.given = map[place]*drive.Picture{}
	}
	v.forget()
	explorer := one.explorer
	x := lib.Drive.Picture(p, answersItself, func(n drive.News) drive.Heard {
		l.say(lib, p, n)
		return drive.Heard{Seen: explorer}
	})
	v.given[at] = x
	return x
}

// leaveViews ends all of it.
func (l *letters) leaveViews() {
	v := &l.views
	v.mu.Lock()
	var all []*drive.Watched
	for _, one := range v.open {
		if one.watched != nil {
			all = append(all, one.watched)
		}
	}
	clear(v.open)
	v.mu.Unlock()
	for _, w := range all {
		w.Stop()
	}
}

// gave notes what a program gets of a folder that it has opened.
func (l *letters) gave(one *view, lib Library, p string, all []drive.Entry) {
	v := &l.views
	v.mu.Lock()
	defer v.mu.Unlock()
	x := l.picture(&view{library: lib, path: p, program: one.program, explorer: one.explorer})
	var windows []*drive.Watched
	for _, other := range v.open {
		if other.watched != nil && other.library.Drive == lib.Drive && other.path == p && other.program == one.program {
			windows = append(windows, other.watched)
		}
	}
	itself := x.Gave(all, len(windows) > 0)
	for _, w := range windows {
		if itself {
			// Somebody came back to this window, or wants to have it read again.
			w.Touch()
		}
		// Something newer may have come while this was on its way to Windows, and another window may not have it yet.
		x.Look()
	}
}

// forget makes room for one more listing. Those that somebody has in view stay. mu is held.
func (v *views) forget() {
	if len(v.given) < mostGiven {
		return
	}
	inView := map[place]bool{}
	for _, one := range v.open {
		inView[place{one.library.Drive, one.path, one.program}] = true
	}
	oldest, since := place{}, time.Time{}
	for at, x := range v.given {
		if one := x.At(); !inView[at] && (oldest.drive == nil || one.Before(since)) {
			oldest, since = at, one
		}
	}
	delete(v.given, oldest)
}

// news looks whether a folder is another than a program shows it, in a moment. It does not wait.
func (l *letters) news(one *view, x *drive.Picture, gone bool) {
	if !gone {
		x.Look()
		return
	}
	lib, p := one.library, one.path
	go x.Gone(func(was []drive.Entry) {
		// Windows 11 takes the window to the folder above. Others leave it where it is, and it is empty then.
		for _, e := range was[:min(len(was), mostGone)] {
			l.pass(either(e.Folder, folderGone, fileGone), l.where(lib, p, e.Name))
		}
		l.pass(folderGone, l.where(lib, p, ""))
	})
}

// say tells Windows what is another in a folder.
func (l *letters) say(lib Library, p string, n drive.News) {
	// Explorer does not mind who changed a file.
	changed := slices.Concat(n.Changed, n.Ours)
	if n.All || len(n.Gone)+len(n.Came)+len(changed) > few {
		l.pass(folderOther, l.where(lib, p, ""))
		return
	}
	for _, e := range n.Gone {
		l.pass(either(e.Folder, folderGone, fileGone), l.where(lib, p, e.Name))
	}
	for _, e := range n.Came {
		l.pass(either(e.Folder, folderCame, fileCame), l.where(lib, p, e.Name))
	}
	for _, e := range changed {
		l.pass(fileOther, l.where(lib, p, e.Name))
	}
}

func either(folder bool, one, other uintptr) uintptr {
	if folder {
		return one
	}
	return other
}

// pass tells the shell, or a test.
func (l *letters) pass(event uintptr, at string) { l.passBoth(event, at, "") }

func (l *letters) passBoth(event uintptr, at, to string) {
	switch {
	case l.ctx.Err() != nil:
		// The drive is on its way out, and another one may have this letter already.
	case l.views.tell != nil:
		l.views.tell(event, at, to)
	default:
		tellShell(event, at, to)
	}
}

// goesAlong is how long Explorer gets to take its windows along.
const goesAlong = 2 * time.Second

// Went has the windows on a folder go along when somebody else has moved it.
func (m *Mount) Went(d *drive.Drive, from, to string) {
	lib, on := m.tree.of(d)
	if l := m.letters; on && !m.tree.ending.Load() {
		l.passBoth(folderWent, l.where(lib, from, ""), l.where(lib, to, ""))
		v := &l.views
		v.mu.Lock()
		for at, x := range v.given {
			// Those above have heard it by this.
			for _, p := range []string{from, to} {
				if at.drive == d && at.path == parent(p) {
					x.Did(path.Base(p))
				}
			}
		}
		v.mu.Unlock()
		time.Sleep(goesAlong)
	}
}

// Stands returns nothing. Windows has no way to take a program from one folder to another.
func (m *Mount) Stands(*drive.Drive, string) []string { return nil }

// Vague is whether every new file is asked for as if the program had said that nothing may be there yet. WinFsp does so, and what the program has said does not get here.
const Vague = true

// Browses says whether a program is one with which people look through folders, or one that does so by itself. What it reads says nothing about
// what it works with.
func Browses(program int) bool { return browses(programOf(uint32(program))) }

// where is the path of something as Explorer has it.
func (l *letters) where(lib Library, p, name string) string {
	return l.letter + `\` + filepath.FromSlash(strings.TrimRight(path.Join(lib.Name, p, name), "/"))
}

// others tells Explorer that other libraries are on the drive now. Both maps have the names of the libraries by those of their sites.
func (l *letters) others(before, now map[string][]string) {
	var where []string
	for site, names := range now {
		if old, there := before[site]; there && !slices.Equal(old, names) {
			where = append(where, l.letter+`\`+site)
		}
	}
	if !maps.EqualFunc(before, now, func(_, _ []string) bool { return true }) {
		// A site came or went.
		where = append(where, l.letter+`\`)
	}
	time.AfterFunc(answersItself, func() {
		for _, at := range where {
			l.pass(folderOther, at)
		}
	})
}

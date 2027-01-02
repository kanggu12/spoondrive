package mount

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/winfsp/cgofuse/fuse"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/system"
)

// ErrNoWinFsp means that the driver is missing that shows folders as drives.
var ErrNoWinFsp = errors.New("WinFsp is missing. It comes with the installer of spoondrive")

// ErrLetter means that the letter belongs to another drive.
var ErrLetter = errors.New("another drive has this letter")

// threads is how many questions of Windows are answered at the same time.
const threads = 128

// starting is how long the letter may take to appear.
const starting = 10 * time.Second

// Mount is the drive while it has its letter.
type Mount struct {
	letter  string
	tree    *tree
	letters *letters
	host    *fuse.FileSystemHost
	// over is closed when the letter is gone, whoever took it.
	over chan struct{}
	// left is set when Close has not waited for that.
	left atomic.Bool
}

// kind is the name of the file system under which Windows lists the drive. WinFsp puts its part in front.
const kind = "FUSE-spoondrive"

// ErrOnlyRoot is for Linux. A letter is there for whoever is signed in to the computer.
var ErrOnlyRoot = errors.New("a drive is for one person on Windows")

// ForOthers says whether this person may show the drive to others.
func ForOthers() error { return ErrOnlyRoot }

// Driver finds out whether the system can show a drive to this person, and what is missing otherwise.
func Driver() error {
	_, err := library()
	return err
}

// library returns the DLL of the driver.
func library() (string, error) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\WinFsp`, registry.QUERY_VALUE|registry.WOW64_32KEY)
	if err != nil {
		return "", ErrNoWinFsp
	}
	defer k.Close()
	dir, _, err := k.GetStringValue("InstallDir")
	if err != nil {
		return "", ErrNoWinFsp
	}
	at := filepath.Join(dir, "bin", "winfsp-"+map[string]string{"amd64": "x64", "arm64": "a64", "386": "x86"}[runtime.GOARCH]+".dll")
	if _, err := os.Stat(at); err != nil {
		return "", ErrNoWinFsp
	}
	return at, nil
}

// On returns the kind of the drive that has a letter, or "" when none has it.
func On(folder string) string {
	letter, err := Letter(folder)
	if err != nil || slices.Contains(Free(), letter) {
		return ""
	}
	answer := make(chan string, 1)
	go func() {
		root, _ := windows.UTF16PtrFromString(letter + `\`)
		var name [windows.MAX_PATH + 1]uint16
		if windows.GetVolumeInformation(root, nil, 0, nil, nil, nil, &name[0], uint32(len(name))) != nil {
			answer <- "a drive that is not ready"
			return
		}
		answer <- windows.UTF16ToString(name[:])
	}()
	select {
	case found := <-answer:
		return found
	case <-time.After(2 * time.Second):
		return "a drive that does not answer"
	}
}

// Usable finds out whether a letter can be used: no drive has it, or ours does already.
func Usable(folder string) error {
	letter, err := Letter(folder)
	if err != nil {
		return err
	}
	if at := On(letter); at != "" && at != kind {
		return fmt.Errorf("%s: %w", letter, ErrLetter)
	}
	return nil
}

// Clean has nothing to do: a letter goes with the process that keeps it up.
func Clean(string) (bool, error) { return false, nil }

// up has the drives of this process, by letter.
var up sync.Map

// Users returns the programs that have a file open on a drive of this process.
func Users(folder string) (all []string) {
	letter, _ := Letter(folder)
	if l, found := up.Load(letter); found {
		all = l.(*letters).users()
	}
	return all
}

// New gives the drive a letter such as "S:", with nothing in it.
func New(folder string, who Who, trouble Trouble) (*Mount, error) {
	if who.Others {
		return nil, ErrOnlyRoot
	}
	dll, err := library()
	if err != nil {
		return nil, err
	}
	// cgofuse asks for it by its name alone, and Windows then looks into the folder that somebody happens to be in. One that
	// is loaded already is taken before any other.
	if _, err := windows.LoadLibraryEx(dll, 0, windows.LOAD_LIBRARY_SEARCH_DLL_LOAD_DIR|windows.LOAD_LIBRARY_SEARCH_SYSTEM32); err != nil {
		return nil, fmt.Errorf("WinFsp does not load: %w", err)
	}
	letter, err := Letter(folder)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(Free(), letter) {
		return nil, fmt.Errorf("%s: %w", letter, ErrLetter)
	}
	m := &Mount{letter: letter, tree: &tree{trouble: trouble, started: time.Now()}, over: make(chan struct{})}
	ctx, end := context.WithCancel(context.Background())
	l := &letters{tree: m.tree, letter: letter, ctx: ctx, end: end, open: map[uint64]*handle{}, up: make(chan struct{})}
	m.letters, m.host = l, fuse.NewFileSystemHost(l)
	// A listing brings the sizes and the times with it, and Windows need not ask for each file.
	m.host.SetCapReaddirPlus(true)
	m.host.SetCapCaseInsensitive(true)
	// Without this Windows says that a file is deleted, and it is still there.
	m.host.SetCapDeleteAccess(true)
	failed := make(chan error, 1)
	at := share()
	dress(letter, at)
	go func() {
		defer close(m.over)
		defer up.Delete(letter)
		defer undress(letter, at)
		// cgofuse panics when the DLL is not there.
		defer func() {
			if r := recover(); r != nil {
				failed <- ErrNoWinFsp
			}
		}()
		if !m.host.Mount(letter, []string{
			// As a drive in the network, Explorer reads no files for their previews, and nothing indexes it. After an -o
			// the backslashes would get lost.
			"--VolumePrefix=" + at,
			"-o", "volname=SharePoint",
			"-o", "FileSystemName=spoondrive",
			// Files belong to whoever runs this.
			"-o", "uid=-1", "-o", "gid=-1",
			// How long Windows uses a size and a listing again before it asks, in thousandths of a second.
			"-o", "FileInfoTimeout=1000", "-o", "DirInfoTimeout=1000",
			// A read that waits for the server has a thread for itself, for up to two minutes. By itself WinFsp has as many
			// as there are processors, and with all of them waiting not even a folder would open.
			"-o", "ThreadCount=" + strconv.Itoa(threads),
		}) {
			failed <- errors.New("WinFsp gave the drive no letter")
		}
	}()
	select {
	case <-l.up:
	case err := <-failed:
		end()
		return nil, err
	case <-time.After(starting):
		m.host.Unmount()
		end()
		return nil, fmt.Errorf("%s did not appear in %s", letter, starting)
	}
	// The driver says that it is up a moment before the letter is there for programs.
	for until := time.Now().Add(starting); slices.Contains(Free(), letter); time.Sleep(10 * time.Millisecond) {
		select {
		case err := <-failed:
			end()
			return nil, err
		default:
		}
		if time.Now().After(until) {
			m.host.Unmount()
			end()
			return nil, fmt.Errorf("%s did not appear in %s", letter, starting)
		}
	}
	up.Store(letter, l)
	return m, nil
}

// share returns the name of the drive in the network of this computer alone. Two people who are signed in at the same time
// need two, also when both have the same name, one on this computer and one in the company.
func share() string {
	name := cmp.Or(os.Getenv("USERNAME"), strconv.Itoa(os.Getpid()))
	if of := os.Getenv("USERDOMAIN"); of != "" && !strings.EqualFold(of, os.Getenv("COMPUTERNAME")) {
		name += "." + of
	}
	return `\spoondrive\` + name
}

// Where Explorer has the picture of a drive, and its name in the place of that of a computer.
const (
	pictures = `Software\Classes\Applications\Explorer.exe\Drives\`
	labels   = `Software\Microsoft\Windows\CurrentVersion\Explorer\MountPoints2\`
)

// dress has Explorer show the drive as "SharePoint" with the picture of this program. It works without.
func dress(letter, share string) {
	self, err := os.Executable()
	if err != nil || !strings.EqualFold(filepath.Base(self), "spoondrive.exe") {
		return
	}
	set := func(key, name, value string) {
		if k, _, err := registry.CreateKey(registry.CURRENT_USER, key, registry.SET_VALUE); err == nil {
			_ = k.SetStringValue(name, value)
			k.Close()
		}
	}
	set(pictures+letter[:1]+`\DefaultIcon`, "", `"`+self+`",0`)
	set(labels+"#"+strings.ReplaceAll(share, `\`, "#"), "_LabelFromReg", "SharePoint")
}

// undress takes the picture away, so that the next drive with the letter has its own.
func undress(letter, share string) {
	_ = registry.DeleteKey(registry.CURRENT_USER, pictures+letter[:1]+`\DefaultIcon`)
	_ = registry.DeleteKey(registry.CURRENT_USER, pictures+letter[:1])
	_ = registry.DeleteKey(registry.CURRENT_USER, labels+"#"+strings.ReplaceAll(share, `\`, "#"))
}

// Folder returns the letter with the root of the drive.
func (m *Mount) Folder() string { return m.letter + `\` }

// Set says which libraries are on the drive.
func (m *Mount) Set(all []Library) {
	before := m.tree.contents()
	m.tree.set(all)
	m.letters.others(before, m.tree.contents())
}

// Wait returns when the letter is gone, whoever took it.
func (m *Mount) Wait() { <-m.over }

// closes is how long after a program has closed a file Windows can take to say so. Nearly always it is a few hundredths of a second.
const closes = 3 * time.Second

// Settle waits until no program has a file open, for as long as that can be news that is still on its way. Somebody who saves a file and takes the
// drive down at once has closed it, and Close would still find it open.
func (m *Mount) Settle() {
	for end := time.Now().Add(closes); m.letters.busy() && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
	}
}

// patience is how long Close waits for the threads of WinFsp. The test has less.
var patience = 3 * time.Second

// lingering is set while the letter of this process is on its way off and nobody waits for that any more.
var lingering atomic.Bool

// Lingers says whether Close has come back before the letter was off. It goes with this process then, and no other drive can have it before.
func Lingers() bool { return lingering.Load() }

// Close takes the letter back. Without now it does so only when no program has a file open.
func (m *Mount) Close(now bool) error {
	if m.left.Load() {
		// It is on its way off.
		return nil
	}
	if !now && m.letters.busy() {
		return ErrBusy
	}
	m.tree.ending.Store(true)
	// A read that waits for the server would hold it up.
	m.letters.end()
	m.letters.leaveViews()
	// WinFsp ends its threads one after the other. While other programs keep all processors busy, each of them waits for its turn, and
	// all of them together for 10 seconds and more.
	defer ahead()()
	if !m.host.Unmount() {
		return errors.New("the letter was not given back")
	}
	select {
	case <-m.over:
	case <-time.After(patience):
		// Nothing gets to the drive any more, and what was changed last still has to go to SharePoint. The rest goes with this process.
		m.left.Store(true)
		lingering.Store(true)
		undress(m.letter, share())
		go func() { <-m.over; lingering.Store(false) }()
	}
	// Windows does not close what programs still have open when it is taken away from them.
	m.letters.leave()
	return nil
}

// ahead has this process come before most others, until what it returns is called.
func ahead() (back func()) {
	self := windows.CurrentProcess()
	was, err := windows.GetPriorityClass(self)
	if err != nil || windows.SetPriorityClass(self, windows.ABOVE_NORMAL_PRIORITY_CLASS) != nil {
		// It takes longer then, and nothing else.
		return func() {}
	}
	return func() { _ = windows.SetPriorityClass(self, was) }
}

// Letter reads a letter as people write it: s, S: or S:\.
func Letter(text string) (string, error) {
	l := strings.ToUpper(strings.TrimRight(strings.TrimSpace(text), `:\/`))
	if len(l) != 1 || l[0] < 'A' || l[0] > 'Z' {
		return "", fmt.Errorf("%q is not a letter for a drive", text)
	}
	return l + ":", nil
}

// Free returns the letters that no drive has. A and B are left out, because Windows keeps them for disks that nobody
// has any more, and shows them oddly.
func Free() (all []string) {
	taken, err := windows.GetLogicalDrives()
	if err != nil {
		return nil
	}
	for i := 2; i < 26; i++ {
		if taken&(1<<i) == 0 {
			all = append(all, string(rune('A'+i))+":")
		}
	}
	return all
}

// Rest takes the locks that all programs need, and so hangs where they do.
func (m *Mount) Rest() {
	m.tree.mu.Lock()
	defer m.tree.mu.Unlock()
	m.letters.mu.Lock()
	defer m.letters.mu.Unlock()
}

// broke is for the end of each answer to Windows. An error in spoondrive itself goes into the log, and then to cgofuse, which gives the
// program that asked an error and tells nobody else.
func (l *letters) broke() {
	if why := recover(); why != nil {
		l.tree.trouble("", "", system.Caught(why))
		panic(why)
	}
}

// letters answers what Windows asks about the drive.
type letters struct {
	fuse.FileSystemBase
	tree *tree
	// letter is that of the drive, such as "S:".
	letter string
	// views are the folders that somebody has on the screen.
	views views
	// ctx ends when the drive does, and then nobody goes on waiting.
	ctx context.Context
	end context.CancelFunc
	up  chan struct{}

	// mu guards what is below.
	mu    sync.Mutex
	last  uint64
	open  map[uint64]*handle
	asked map[string]asked
}

// handle is an open file.
type handle struct {
	program string
	pid     int
	library Library
	// path is where the file was when it was opened, and entry what it was.
	path   string
	entry  drive.Entry
	number uint64
	file   *drive.File
	seen   drive.Seen
	closed func()
}

// now returns what is known of the file at this moment. Whoever has it open may write to it, and Windows puts what a program adds
// at the end of it where this says that the end is.
func (h *handle) now() drive.Entry {
	if e, changed := h.file.Now(); changed {
		return e
	}
	return h.library.Drive.Now(h.path, h.entry)
}

func (l *letters) Init() { close(l.up) }
func (l *letters) Destroy() {
	defer l.broke()
	l.end()
	// Also when somebody else took the letter.
	l.leaveViews()
}

func (l *letters) busy() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.open) > 0
}

// leave closes all files that are still open.
func (l *letters) leave() {
	l.mu.Lock()
	all := slices.Collect(maps.Values(l.open))
	clear(l.open)
	l.mu.Unlock()
	for _, h := range all {
		h.leave()
	}
}

// users returns the programs that have a file open, each once.
func (l *letters) users() (all []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, h := range l.open {
		who := fmt.Sprintf("%s (%d)", cmp.Or(h.program, "a program"), h.pid)
		if !slices.Contains(all, who) {
			all = append(all, who)
		}
	}
	slices.Sort(all)
	return all
}

// named returns a name as it is written there. Windows and SharePoint take it in any case, and two names never differ
// in that alone.
func named(all []string, name string) (string, bool) {
	if slices.Contains(all, name) {
		return name, true
	}
	i := slices.IndexFunc(all, func(n string) bool { return strings.EqualFold(n, name) })
	if i < 0 {
		return "", false
	}
	return all[i], true
}

// find says what a path is: a folder of ours, with the sites or with the libraries of one, or something in a library.
func (l *letters) find(p string) (lib Library, rest string, ours bool, no int) {
	site, below, _ := strings.Cut(strings.Trim(p, "/"), "/")
	if site == "" {
		return Library{}, "", true, 0
	}
	site, found := named(l.tree.names(""), site)
	if !found {
		return Library{}, "", false, -fuse.ENOENT
	}
	name, rest, _ := strings.Cut(below, "/")
	if name == "" {
		return Library{}, site, true, 0
	}
	if name, found = named(l.tree.names(site), name); found {
		lib, found = l.tree.library(site, name)
	}
	if !found {
		return Library{}, "", false, -fuse.ENOENT
	}
	return lib, rest, false, 0
}

// written returns a path in a library as it is written there.
func (l *letters) written(lib Library, p string) (string, error) {
	at := ""
	for name := range strings.SplitSeq(p, "/") {
		names, err := lib.Drive.Names(l.ctx, at)
		if err != nil {
			return "", err
		}
		right, found := named(names, name)
		if !found {
			return "", drive.ErrNotFound
		}
		at = path.Join(at, right)
	}
	return at, nil
}

// entry looks up a path in a library, and returns it as it is written there.
func (l *letters) entry(lib Library, p string) (drive.Entry, string, int) {
	if p == "" {
		return drive.Entry{Folder: true, Modified: l.tree.started}, "", 0
	}
	// An old path leads only the programs that know it from before.
	who := drive.By(l.ctx, process())
	p = lib.Drive.Spelled(who, p)
	e, err := lib.Drive.Lookup(who, p)
	if errors.Is(err, drive.ErrNotFound) {
		// Nearly all programs write a name as a listing had it. This is for the others.
		var right string
		if right, err = l.written(lib, p); err == nil {
			p = right
			e, err = lib.Drive.Lookup(who, p)
		}
	}
	return e, p, l.failed(lib, p, err)
}

// Getpath tells Windows how a path is written.
func (l *letters) Getpath(p string, fh uint64) (int, string) {
	defer l.broke()
	lib, rest, ours, no := l.find(p)
	switch {
	case no != 0:
		return no, p
	case ours:
		return 0, "/" + rest
	}
	asked := rest
	if h := l.handle(fh); h != nil {
		rest = h.path
	} else if _, rest, no = l.entry(lib, rest); no != 0 {
		return no, p
	}
	if !strings.EqualFold(rest, asked) {
		// Somebody else has moved it, and the program has the path from before. Windows takes only another spelling here.
		rest = asked
	}
	return 0, strings.TrimRight("/"+lib.Name+"/"+rest, "/")
}

// Access is asked before something is deleted. Windows tells the program what it hears here, and not what comes of it after that.
func (l *letters) Access(p string, want uint32) int {
	defer l.broke()
	if want&fuse.DELETE_OK == 0 {
		return 0
	}
	lib, rest, no := l.mine(p)
	if no != 0 {
		return l.closed(lib, rest, no)
	}
	e, err := lib.Drive.MayRemove(l.ctx, rest)
	if err == nil {
		l.asks(lib, rest, e)
	}
	return l.failed(lib, rest, inUse(err))
}

// asked is what Windows has asked about before it deletes something, and when.
type asked struct {
	drive.Entry
	at time.Time
}

// asks keeps what a program sees while Windows asks whether it may delete that. It deletes the file when the program closes it, which
// can be much later, and by then the name may be that of another version.
func (l *letters) asks(lib Library, p string, e drive.Entry) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.asked == nil {
		l.asked = map[string]asked{}
	}
	now := time.Now()
	maps.DeleteFunc(l.asked, func(_ string, a asked) bool { return now.Sub(a.at) > 24*time.Hour })
	l.asked[lib.Name+"/"+strings.ToLower(p)] = asked{e, now}
}

// answered returns that, and forgets it.
func (l *letters) answered(lib Library, p string) *drive.Entry {
	l.mu.Lock()
	defer l.mu.Unlock()
	at := lib.Name + "/" + strings.ToLower(p)
	a, there := l.asked[at]
	delete(l.asked, at)
	if !there {
		return nil
	}
	return &a.Entry
}

func (l *letters) Getattr(p string, s *fuse.Stat_t, fh uint64) int {
	defer l.broke()
	if h := l.handle(fh); h != nil {
		l.fill(s, h.now(), h.number)
		return 0
	}
	lib, rest, ours, no := l.find(p)
	switch {
	case no != 0:
		return no
	case ours:
		l.fill(s, drive.Entry{Folder: true}, drive.Number("site", strings.ToLower(rest)))
		return 0
	}
	e, rest, no := l.entry(lib, rest)
	if no == 0 && !e.Folder && !lib.Drive.Current(l.ctx, rest, e) {
		// Somebody saved it since its folder was listed. Windows asks here before it opens a file, and keeps to this size.
		e, rest, no = l.entry(lib, rest)
	}
	if no == 0 {
		l.fill(s, e, number(lib, rest, e))
	}
	return no
}

// number is the same for a file however somebody writes the folders before it.
func number(lib Library, p string, e drive.Entry) uint64 {
	return lib.Drive.Number(strings.ToLower(p), e)
}

// fill tells what an entry is. number is the same for the same file, and programs compare files by it.
func (l *letters) fill(s *fuse.Stat_t, e drive.Entry, number uint64) {
	s.Ino = number
	// Others on this computer reach the drive under its name in the network, and may not read it.
	s.Mode, s.Nlink, s.Size = fuse.S_IFREG|0o600, 1, e.Size
	if e.Folder {
		s.Mode = fuse.S_IFDIR | 0o700
	}
	s.Blksize, s.Blocks = 4096, (e.Size+511)/512
	at := e.Modified
	if at.IsZero() {
		at = l.tree.started
	}
	t := fuse.NewTimespec(at)
	s.Atim, s.Mtim, s.Ctim, s.Birthtim = t, t, t, t
}

func (l *letters) Readdir(p string, put func(string, *fuse.Stat_t, int64) bool, _ int64, fh uint64) int {
	defer l.broke()
	lib, rest, ours, no := l.find(p)
	if no != 0 {
		return no
	}
	put(".", nil, 0)
	put("..", nil, 0)
	var all []drive.Entry
	if ours {
		for _, name := range l.tree.names(rest) {
			all = append(all, drive.Entry{Name: name, Folder: true})
		}
	} else {
		if _, rest, no = l.entry(lib, rest); no != 0 {
			return no
		}
		var err error
		if all, err = l.list(lib, rest, fh); err != nil {
			return l.failed(lib, rest, err)
		}
	}
	for _, e := range all {
		var n uint64
		switch {
		case !ours:
			n = number(lib, path.Join(rest, e.Name), e)
		case rest == "":
			n = drive.Number("site", strings.ToLower(e.Name))
		default:
			if in, found := l.tree.library(rest, e.Name); found {
				n = number(in, "", e)
			}
		}
		var s fuse.Stat_t
		l.fill(&s, e, n)
		if !put(e.Name, &s, 0) {
			break
		}
	}
	return 0
}

// Statfs answers how large the drive is. SharePoint does not say. Windows shows a drive of no size as a broken one, so
// it gets the size that SharePoint gives a site at most. How much of that is taken is not known either. With nothing
// free, Explorer would show the red bar of a full disk.
func (l *letters) Statfs(_ string, s *fuse.Statfs_t) int {
	defer l.broke()
	s.Bsize, s.Frsize, s.Namemax = 4096, 4096, 255
	s.Blocks = (25 << 40) / 4096
	if free, may := l.tree.room(); may {
		// What programs save is on the disk of this computer first, and Explorer looks whether there is room for it.
		s.Blocks = uint64(free) / 4096
	}
	s.Bfree, s.Bavail = s.Blocks, s.Blocks
	return 0
}

func (l *letters) Open(p string, how int) (int, uint64) {
	defer l.broke()
	lib, rest, ours, no := l.find(p)
	if ours {
		no = -fuse.EISDIR
	}
	if no != 0 {
		return no, none
	}
	e, rest, no := l.entry(lib, rest)
	if no != 0 {
		return no, none
	}
	if how&fuse.O_ACCMODE != fuse.O_RDONLY && !lib.Drive.May(rest) {
		// Programs then open the file for reading, where a disk that is read-only makes Word give up.
		return -fuse.EACCES, none
	}
	h := &handle{path: rest, entry: e}
	f := lib.Drive.OpenAt(rest, e, &h.seen)
	if how&fuse.O_ACCMODE == fuse.O_RDONLY {
		// This is also how a program opens a file to delete it.
		f.Reading()
	}
	return 0, l.opened(lib, h, f)
}

// none is the number of no open file.
const none = ^uint64(0)

// process returns the number of the process that asks for something, or 0. Windows says it when a file is opened, and when one takes the
// place of another.
func process() int {
	_, _, pid := fuse.Getcontext()
	return max(pid, 0)
}

// opened gives an open file its number.
func (l *letters) opened(lib Library, h *handle, f *drive.File) uint64 {
	if h.pid = process(); h.pid != 0 {
		h.program = programOf(uint32(h.pid))
	}
	h.library, h.number, h.file = lib, number(lib, h.path, h.entry), f.By(h.pid).Shared()
	h.closed = lib.Drive.Opened(h.path, h.entry.Size, h.program)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.last++
	l.open[l.last] = h
	return l.last
}

func (l *letters) handle(fh uint64) *handle {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.open[fh]
}

func (l *letters) Read(_ string, buf []byte, off int64, fh uint64) int {
	defer l.broke()
	h := l.handle(fh)
	if h == nil {
		return -fuse.EBADF
	}
	n, err := h.file.ReadAt(l.ctx, buf, off)
	// A part before a failure is one too, because the program would take it for the end of the file.
	if err != nil && n < len(buf) && !atEnd(err) {
		return l.failed(h.library, h.path, err)
	}
	return n
}

func (l *letters) Release(_ string, fh uint64) int {
	defer l.broke()
	l.mu.Lock()
	h := l.open[fh]
	delete(l.open, fh)
	l.mu.Unlock()
	if h != nil {
		h.leave()
	}
	return 0
}

func (h *handle) leave() {
	h.closed()
	h.file.Done()
}

// mine finds what a program is about to change, and refuses where the library is for reading only. What is not there yet
// comes back as the program writes it, in a folder as that is written there.
func (l *letters) mine(p string) (lib Library, rest string, no int) {
	lib, rest, ours, no := l.find(p)
	if no != 0 {
		// Beside the sites and libraries nothing can be made.
		return lib, rest, -fuse.EACCES
	}
	if !ours {
		rest = lib.Drive.Spelled(drive.By(l.ctx, process()), rest)
	}
	if ours || !lib.Drive.May(rest) {
		no = -fuse.EACCES
	}
	return lib, rest, no
}

// closed is the answer to a program that may not change what is at a path, and has the log say why.
func (l *letters) closed(lib Library, rest string, no int) int {
	if lib.Drive != nil && rest != "" {
		l.tree.refused(lib, rest, programOf(uint32(process())))
	}
	return no
}

// Create is asked only for a name that was not there a moment ago.
func (l *letters) Create(p string, _ int, _ uint32) (int, uint64) {
	defer l.broke()
	lib, rest, no := l.mine(p)
	if no != 0 {
		return l.closed(lib, rest, no), none
	}
	f, err := lib.Drive.Create(drive.By(l.ctx, process()), rest, true)
	if err != nil {
		return l.failed(lib, rest, err), none
	}
	return 0, l.opened(lib, &handle{path: rest, entry: lib.Drive.Now(rest, f.Entry())}, f)
}

func (l *letters) Mkdir(p string, _ uint32) int {
	defer l.broke()
	lib, rest, no := l.mine(p)
	if no != 0 {
		return l.closed(lib, rest, no)
	}
	_, err := lib.Drive.Mkdir(l.ctx, rest)
	return l.failed(lib, rest, err)
}

func (l *letters) Unlink(p string) int {
	defer l.broke()
	lib, rest, no := l.mine(p)
	if no != 0 {
		if lib.Drive != nil && l.answered(lib, rest) != nil {
			// Somebody closed the folder since the program had its answer.
			lib.Drive.Refused(rest, drive.ErrClosed)
		}
		return no
	}
	err := lib.Drive.Remove(l.ctx, rest, l.answered(lib, rest))
	if err != nil && !errors.Is(err, drive.ErrNotFound) {
		// The program has its answer already, and it was that this can be done.
		lib.Drive.Refused(rest, err)
	}
	return l.failed(lib, rest, inUse(err))
}

func (l *letters) Rmdir(p string) int { return l.Unlink(p) }

func (l *letters) Rename(from, to string) int {
	defer l.broke()
	lib, old, no := l.mine(from)
	if no != 0 {
		return l.closed(lib, old, no)
	}
	into, fresh, no := l.mine(to)
	switch {
	case into.Drive != nil && into.Drive != lib.Drive:
		// A program goes on with a copy after this answer, and deletes the one here then. If it may not do that, it gets no copy.
		if err := lib.Drive.MayLeave(l.ctx, old); err != nil {
			return l.failed(lib, old, inUse(err))
		}
		return -fuse.EXDEV
	case no != 0:
		return l.closed(into, fresh, no)
	case fresh == old:
		// Only the case of its letters changes.
		fresh = path.Join(path.Dir(old), path.Base(to))
	}
	return l.failed(lib, old, inUse(lib.Drive.Rename(drive.By(l.ctx, process()), old, fresh, true)))
}

func (l *letters) Write(_ string, buf []byte, off int64, fh uint64) int {
	defer l.broke()
	h := l.handle(fh)
	if h == nil {
		return -fuse.EBADF
	}
	n, err := h.file.WriteAt(l.ctx, buf, off)
	if err != nil {
		return l.failed(h.library, h.path, err)
	}
	return n
}

func (l *letters) Truncate(_ string, size int64, fh uint64) int {
	defer l.broke()
	h := l.handle(fh)
	if h == nil {
		return -fuse.EBADF
	}
	return l.failed(h.library, h.path, h.file.Truncate(l.ctx, size))
}

// Flush is called when a program closes a file, and Fsync when it wants to be sure of it.
func (l *letters) Flush(_ string, fh uint64) int {
	defer l.broke()
	h := l.handle(fh)
	if h == nil {
		return 0
	}
	return l.failed(h.library, h.path, h.file.Flush())
}

func (l *letters) Fsync(_ string, _ bool, fh uint64) int {
	defer l.broke()
	h := l.handle(fh)
	if h == nil {
		return 0
	}
	// Whoever asks need not be who wrote it.
	return l.failed(h.library, h.path, h.file.Sync())
}

// marked finds what a program is about to give another time or an attribute. Programs that copy a whole folder do that to the one
// that is open for changes too, and say that all of it failed when they cannot.
func (l *letters) marked(p string) (lib Library, rest string, no int) {
	lib, rest, no = l.mine(p)
	if no != 0 && lib.Drive != nil && lib.Drive.Holds(rest) {
		no = 0
	}
	return lib, rest, no
}

// Utimens is how a program that copies a file gives it the time of the old one.
func (l *letters) Utimens(p string, at []fuse.Timespec) int {
	defer l.broke()
	lib, rest, no := l.marked(p)
	if no != 0 {
		return no
	}
	e, rest, no := l.entry(lib, rest)
	if no == 0 && len(at) == 2 {
		lib.Drive.SetTime(rest, e, at[1].Time())
	}
	return no
}

// SharePoint has no owners, no modes and no attributes such as hidden, and programs that copy a file would stop at an error.

func (l *letters) Chmod(p string, _ uint32) int             { return l.passed(p) }
func (l *letters) Chown(p string, _, _ uint32) int          { return l.passed(p) }
func (l *letters) Chflags(p string, _ uint32) int           { return l.passed(p) }
func (l *letters) Setcrtime(p string, _ fuse.Timespec) int  { return l.passed(p) }
func (l *letters) Setchgtime(p string, _ fuse.Timespec) int { return l.passed(p) }

func (l *letters) passed(p string) int {
	_, _, no := l.marked(p)
	return no
}

// failed tells about an error, and turns it into the one that programs know.
func (l *letters) failed(lib Library, p string, err error) int {
	if err == nil {
		return 0
	}
	// What Windows says about EIO sounds like a broken disk. Of a connection that was cut, people know what it means, and
	// programs that it can work the next time.
	number := -fuse.ECONNRESET
	switch {
	case errors.Is(err, context.Canceled):
		return -fuse.EINTR
	case errors.Is(err, drive.ErrClosed):
		return -fuse.EACCES
	case errors.Is(err, drive.ErrExists):
		return -fuse.EEXIST
	case errors.Is(err, drive.ErrNotEmpty):
		return -fuse.ENOTEMPTY
	case errors.Is(err, drive.ErrBusy):
		// "The requested resource is in use."
		number = -fuse.EBUSY
	case errors.Is(err, drive.ErrStays), errors.Is(err, drive.ErrBraked), errors.Is(err, drive.ErrRefused):
		number = -fuse.EACCES
	case errors.Is(err, drive.ErrName):
		number = -fuse.EINVAL
	case errors.Is(err, drive.ErrLong):
		number = -fuse.ENAMETOOLONG
	case system.Full(err):
		number = -fuse.ENOSPC
	case errors.Is(err, drive.ErrNotFound) && p == "":
		// The library itself, and not one of many names that programs try.
		number = -fuse.ENOENT
	case errors.Is(err, drive.ErrNotFound), errors.Is(err, drive.ErrNotFolder):
		return -fuse.ENOENT
	case errors.Is(err, drive.ErrDenied):
		number = -fuse.EACCES
	case errors.Is(err, drive.ErrNotFile):
		number = -fuse.EISDIR
	case errors.Is(err, drive.ErrSignedOut), errors.Is(err, drive.ErrOffline):
		// "The remote system is not available."
		number = -fuse.ENETDOWN
	}
	l.tree.failed(lib.Name, p, err)
	return number
}

// programOf returns the name of a program, or "" when it is gone or not ours to look at.
func programOf(pid uint32) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(buf))
	if windows.QueryFullProcessImageName(h, 0, &buf[0], &n) != nil {
		return ""
	}
	name := path.Base(strings.ReplaceAll(windows.UTF16ToString(buf[:n]), `\`, "/"))
	if end := len(name) - len(".exe"); end > 0 && strings.EqualFold(name[end:], ".exe") {
		// The Explorer that Windows starts itself is Explorer.EXE.
		name = name[:end]
	}
	return name
}

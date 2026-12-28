package mount

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/winfsp/cgofuse/fuse"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/kanggu12/spoondrive/internal/drive"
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
	l := &letters{tree: m.tree, ctx: ctx, end: end, open: map[uint64]*reading{}, up: make(chan struct{})}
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
func (m *Mount) Set(all []Library) { m.tree.set(all) }

// Wait returns when the letter is gone, whoever took it.
func (m *Mount) Wait() { <-m.over }

// Close takes the letter back. Without now it does so only when no program has a file open.
func (m *Mount) Close(now bool) error {
	if !now && m.letters.busy() {
		return ErrBusy
	}
	m.tree.ending.Store(true)
	// A read that waits for the server would hold it up.
	m.letters.end()
	if !m.host.Unmount() {
		return errors.New("the letter was not given back")
	}
	<-m.over
	return nil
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

// letters answers what Windows asks about the drive.
type letters struct {
	fuse.FileSystemBase
	tree *tree
	// ctx ends when the drive does, and then nobody goes on waiting.
	ctx context.Context
	end context.CancelFunc
	up  chan struct{}

	// mu guards the two below.
	mu   sync.Mutex
	last uint64
	open map[uint64]*reading
}

// reading is an open file.
type reading struct {
	program string
	pid     int
	library string
	path    string
	entry   drive.Entry
	number  uint64
	file    *drive.File
	seen    drive.Seen
	closed  func()
}

func (l *letters) Init()    { close(l.up) }
func (l *letters) Destroy() { l.end() }

func (l *letters) busy() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.open) > 0
}

// users returns the programs that have a file open, each once.
func (l *letters) users() (all []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, r := range l.open {
		who := fmt.Sprintf("%s (%d)", cmp.Or(r.program, "a program"), r.pid)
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
		all, err := lib.Drive.List(l.ctx, at)
		if err != nil {
			return "", err
		}
		names := make([]string, len(all))
		for i, e := range all {
			names[i] = e.Name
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
	e, err := lib.Drive.Lookup(l.ctx, p)
	if errors.Is(err, drive.ErrNotFound) {
		// Nearly all programs write a name as a listing had it. This is for the others.
		var right string
		if right, err = l.written(lib, p); err == nil {
			p = right
			e, err = lib.Drive.Lookup(l.ctx, p)
		}
	}
	return e, p, l.failed(lib, p, err)
}

// Getpath tells Windows how a path is written.
func (l *letters) Getpath(p string, fh uint64) (int, string) {
	lib, rest, ours, no := l.find(p)
	switch {
	case no != 0:
		return no, p
	case ours:
		return 0, "/" + rest
	}
	if r := l.reading(fh); r != nil {
		rest = r.path
	} else if _, rest, no = l.entry(lib, rest); no != 0 {
		return no, p
	}
	return 0, strings.TrimRight("/"+lib.Name+"/"+rest, "/")
}

// Access is asked before something is deleted, and refuses that.
func (l *letters) Access(_ string, want uint32) int {
	if want&(fuse.DELETE_OK|fuse.W_OK) != 0 {
		return -fuse.EACCES
	}
	return 0
}

func (l *letters) Getattr(p string, s *fuse.Stat_t, fh uint64) int {
	if r := l.reading(fh); r != nil {
		l.fill(s, r.entry, r.number)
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

func (l *letters) Readdir(p string, put func(string, *fuse.Stat_t, int64) bool, _ int64, _ uint64) int {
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
		if all, err = lib.Drive.List(l.ctx, rest); err != nil {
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
	s.Bsize, s.Frsize, s.Namemax = 4096, 4096, 255
	s.Blocks = (25 << 40) / 4096
	s.Bfree, s.Bavail = s.Blocks, s.Blocks
	return 0
}

func (l *letters) Open(p string, how int) (int, uint64) {
	if how&fuse.O_ACCMODE != fuse.O_RDONLY || how&fuse.O_TRUNC != 0 {
		return -fuse.EACCES, ^uint64(0)
	}
	lib, rest, ours, no := l.find(p)
	if ours {
		no = -fuse.EISDIR
	}
	if no != 0 {
		return no, ^uint64(0)
	}
	e, rest, no := l.entry(lib, rest)
	if no != 0 {
		return no, ^uint64(0)
	}
	r := &reading{library: lib.Name, path: rest, entry: e, number: number(lib, rest, e)}
	if _, _, pid := fuse.Getcontext(); pid > 0 {
		r.program, r.pid = programOf(uint32(pid)), pid
	}
	r.file = lib.Drive.OpenAt(rest, e, &r.seen)
	r.closed = lib.Drive.Opened(rest, e.Size, r.program)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.last++
	l.open[l.last] = r
	return 0, l.last
}

func (l *letters) reading(fh uint64) *reading {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.open[fh]
}

func (l *letters) Read(_ string, buf []byte, off int64, fh uint64) int {
	r := l.reading(fh)
	if r == nil {
		return -fuse.EBADF
	}
	n, err := r.file.ReadAt(l.ctx, buf, off)
	// A part before a failure is one too, because the program would take it for the end of the file.
	if err != nil && n < len(buf) && !atEnd(err) {
		return l.failed(Library{Name: r.library}, r.path, err)
	}
	return n
}

func (l *letters) Release(_ string, fh uint64) int {
	l.mu.Lock()
	r := l.open[fh]
	delete(l.open, fh)
	l.mu.Unlock()
	if r != nil {
		r.closed()
		r.file.Done()
	}
	return 0
}

// What would change something is refused as a file that may not be changed. Programs then open it for reading, where a
// disk that is read-only makes Word give up.

func (l *letters) Mknod(string, uint32, uint64) int         { return -fuse.EACCES }
func (l *letters) Mkdir(string, uint32) int                 { return -fuse.EACCES }
func (l *letters) Unlink(string) int                        { return -fuse.EACCES }
func (l *letters) Rmdir(string) int                         { return -fuse.EACCES }
func (l *letters) Rename(string, string) int                { return -fuse.EACCES }
func (l *letters) Chmod(string, uint32) int                 { return -fuse.EACCES }
func (l *letters) Chown(string, uint32, uint32) int         { return -fuse.EACCES }
func (l *letters) Utimens(string, []fuse.Timespec) int      { return -fuse.EACCES }
func (l *letters) Create(string, int, uint32) (int, uint64) { return -fuse.EACCES, ^uint64(0) }
func (l *letters) Truncate(string, int64, uint64) int       { return -fuse.EACCES }
func (l *letters) Write(string, []byte, int64, uint64) int  { return -fuse.EACCES }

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
	l.tree.trouble(lib.Name, p, err)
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
	return strings.TrimSuffix(name, ".exe")
}

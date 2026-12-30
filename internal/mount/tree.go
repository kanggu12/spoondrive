//go:build !windows

package mount

import (
	"context"
	"errors"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"

	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/system"
)

// known is how long the kernel uses a name and its size again before it asks. The drive answers
// out of memory, so asking costs little, and a change shows up soon.
const known = time.Second

// shelf is the folder itself, or a site in it. Nothing in it comes from the network.
type shelf struct {
	fs.Inode
	fixed
	tree *tree
	// site is "" for the folder itself.
	site string
}

var (
	_ fs.NodeLookuper  = (*shelf)(nil)
	_ fs.NodeReaddirer = (*shelf)(nil)
	_ fs.NodeGetattrer = (*shelf)(nil)
	_ fs.NodeStatfser  = (*shelf)(nil)
	_ fs.NodeAccesser  = (*shelf)(nil)
)

func (s *shelf) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	if e, is := s.tree.herald.asks(ctx); is {
		if e.about(s.EmbeddedInode(), name, came) {
			// Then the kernel asks for it to be made.
			return nil, syscall.ENOENT
		}
		if known := s.GetChild(name); known != nil && e.about(s.EmbeddedInode(), name, gone) {
			s.fill(&out.Attr)
			return known, 0
		}
	}
	return s.on(ctx, name, out)
}

// on returns the site or the library with a name, if it is on.
func (s *shelf) on(ctx context.Context, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	// What the kernel has taken out once is of no use to it any more, and the same site or library is another one after that.
	again := s.tree.outs(s.site, name)
	if s.site == "" {
		if !slices.Contains(s.tree.names(""), name) {
			return nil, syscall.ENOENT
		}
		s.fill(&out.Attr)
		n := s.NewInode(ctx, &shelf{tree: s.tree, site: name}, fs.StableAttr{Mode: syscall.S_IFDIR, Ino: drive.Number("site", name), Gen: again})
		return n, 0
	}
	l, found := s.tree.library(s.site, name)
	if !found {
		return nil, syscall.ENOENT
	}
	s.fill(&out.Attr)
	return s.NewInode(ctx, &node{tree: s.tree, library: l, entry: drive.Entry{Folder: true, Modified: s.tree.started}},
		fs.StableAttr{Mode: syscall.S_IFDIR, Ino: l.Drive.Number("", drive.Entry{Folder: true}), Gen: again}), 0
}

func (s *shelf) Readdir(context.Context) (fs.DirStream, syscall.Errno) {
	var all []fuse.DirEntry
	for _, name := range s.tree.names(s.site) {
		ino := drive.Number("site", name)
		if s.site != "" {
			l, found := s.tree.library(s.site, name)
			if !found {
				// Switched off since the line above.
				continue
			}
			ino = l.Drive.Number("", drive.Entry{Folder: true})
		}
		all = append(all, fuse.DirEntry{Name: name, Mode: syscall.S_IFDIR, Ino: ino})
	}
	return fs.NewListDirStream(all), 0
}

func (s *shelf) Getattr(_ context.Context, _ fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	s.fill(&out.Attr)
	return 0
}

func (s *shelf) fill(a *fuse.Attr) { s.tree.fill(a, drive.Entry{Folder: true}) }

func (s *shelf) Access(ctx context.Context, want uint32) syscall.Errno {
	// The first thing that the herald asks for comes here, and shows that it is known.
	s.tree.herald.asks(ctx)
	return may(want, true)
}

func (s *shelf) Statfs(_ context.Context, out *fuse.StatfsOut) syscall.Errno {
	return size(out, s.tree.room)
}

// size answers how large the drive is. SharePoint does not say, and df leaves out what has none. File managers look whether
// there is room before they copy something here, and all that is written is on the disk of this computer first.
func size(out *fuse.StatfsOut, room func() (int64, bool)) syscall.Errno {
	*out = fuse.StatfsOut{Bsize: 4096, Frsize: 4096, NameLen: 255}
	if free, may := room(); may {
		out.Bfree = uint64(free) / 4096
		out.Blocks, out.Bavail = out.Bfree, out.Bfree
	}
	return 0
}

// node is a file or a folder of a library. A file that changed on the server becomes another node
// with another number, as if it had been replaced here. Programs that have the old one open keep
// its size, where a new size under them would cut off what they read without an error.
type node struct {
	fs.Inode
	tree    *tree
	library Library

	// seen goes with the parts that the kernel keeps of this file. Both leave together with the node.
	seen drive.Seen

	// mu guards the rest.
	mu sync.Mutex
	// path is where it is in the library. It changes when a program gives it, or a folder above it, another name.
	path  string
	entry drive.Entry
	// writers are the open files that a program may write to.
	writers map[*handle]bool
}

// now returns where a node is, and what is known of it at this moment.
func (n *node) now() (string, drive.Entry) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for h := range n.writers {
		// What these write to can have got another name, and something else can have this one.
		if e, changed := h.file.Now(); changed {
			return n.path, e
		}
	}
	return n.path, n.library.Drive.Now(n.path, n.entry)
}

// where returns the path of something in a folder.
func (n *node) where(name string) string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return path.Join(n.path, name)
}

var (
	_ fs.NodeLookuper  = (*node)(nil)
	_ fs.NodeReaddirer = (*node)(nil)
	_ fs.NodeGetattrer = (*node)(nil)
	_ fs.NodeOpener    = (*node)(nil)
	_ fs.NodeStatfser  = (*node)(nil)
	_ fs.NodeAccesser  = (*node)(nil)
)

// stable is what the number of an entry is made of.
func (n *node) stable(e drive.Entry, p string) fs.StableAttr {
	at := fs.StableAttr{Mode: syscall.S_IFREG, Ino: n.library.Drive.Number(p, e)}
	if !e.Folder {
		return at
	}
	at.Mode = syscall.S_IFDIR
	if known := n.GetChild(path.Base(p)); known != nil && known.StableAttr().Mode == at.Mode {
		// A folder that was made here gets another number when the server has it, and programs in it must not notice.
		at.Ino = known.StableAttr().Ino
	}
	return at
}

// made counts the nodes. The library that keeps them takes two with the same number for one, but a file that got another name
// here has the number still that it had under the first one, where it can come to light again.
var made atomic.Uint64

// child returns the node for something in this folder: the one that the system has already, or a new one.
func (n *node) child(ctx context.Context, p string, e drive.Entry, out *fuse.EntryOut) *fs.Inode {
	n.tree.fill(&out.Attr, e)
	at := n.stable(e, p)
	if known := n.GetChild(path.Base(p)); known != nil && known.StableAttr().Ino == at.Ino {
		if c, ok := known.Operations().(*node); ok {
			// A folder that somebody has open has to hear of its new time.
			c.mu.Lock()
			c.path, c.entry = p, e
			c.mu.Unlock()
			return known
		}
	}
	at.Gen = made.Add(1)
	return n.NewInode(ctx, &node{tree: n.tree, library: n.library, path: p, entry: e}, at)
}

func (n *node) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	if e, is := n.tree.herald.asks(ctx); is {
		return n.heraldLooks(ctx, e, name, out)
	}
	p := n.where(name)
	wait, stop := n.tree.patient(ctx)
	defer stop()
	e, err := n.library.Drive.Lookup(asking(ctx, wait), p)
	if now, goes := n.goes(p, name, err); goes {
		p = now
		e, err = n.library.Drive.Lookup(asking(ctx, wait), p)
	}
	if err != nil {
		return nil, n.failed(ctx, p, err)
	}
	return n.child(ctx, p, e, out), 0
}

// asking says who asks for something, to whom that matters.
func asking(who, ctx context.Context) context.Context {
	return drive.Whose(ctx, func() int { return processOf(who) })
}

func (n *node) Readdir(ctx context.Context) (fs.DirStream, syscall.Errno) {
	ctx, stop := n.tree.patient(ctx)
	defer stop()
	p := n.where("")
	// Not every program that lists a folder hears of what is new a moment later, and so it gets the newest there is.
	entries, err := n.library.Drive.Look(drive.By(ctx, processOf(ctx)), p)
	if now, goes := n.goes(p, "", err); goes {
		p = now
		entries, err = n.library.Drive.Look(drive.By(ctx, processOf(ctx)), p)
	}
	if err != nil {
		return nil, n.failed(ctx, p, err)
	}
	n.tree.listed(n, p, entries, n.tree.windows && ofExplorer(ctx))
	all := make([]fuse.DirEntry, 0, len(entries))
	for _, e := range entries {
		at := n.stable(e, path.Join(p, e.Name))
		all = append(all, fuse.DirEntry{Name: e.Name, Mode: at.Mode, Ino: at.Ino})
	}
	return fs.NewListDirStream(all), 0
}

func (n *node) Getattr(_ context.Context, f fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	_, e := n.now()
	if h, ok := f.(*handle); ok {
		// A program that adds something to the end of its file goes by this size.
		if now, changed := h.file.Now(); changed {
			e = now
		}
	}
	n.tree.fill(&out.Attr, e)
	return 0
}

func (t *tree) fill(a *fuse.Attr, e drive.Entry) {
	// Whether a program may write is said when it tries. Copies take these over, and one that its owner could not change or
	// delete would be a nuisance.
	a.Mode = syscall.S_IFREG | 0o644
	if e.Folder {
		a.Mode = syscall.S_IFDIR | 0o755
	}
	// The library that talks to the kernel fills this in for most answers, and not for a new file.
	a.Owner = fuse.Owner{Uid: t.who.Owner.UID, Gid: t.who.Owner.GID}
	// 0 is what a deleted file has. For folders, 1 says that nobody counted what is in them.
	a.Nlink = 1
	a.Size = uint64(e.Size)
	// du adds up blocks of 512 bytes.
	a.Blocks = (a.Size + 511) / 512
	at := e.Modified
	if at.IsZero() {
		// The server gave no date, and programs would show the year 1.
		at = t.started
	}
	a.SetTimes(&at, &at, &at)
}

func (n *node) Access(ctx context.Context, want uint32) syscall.Errno {
	p, e := n.now()
	if e.Folder && n.library.Drive.Holds(p) || n.library.Drive.May(p) {
		if n.tree.owner(ctx) {
			want &^= 2
		}
	}
	return may(want, e.Folder)
}

func (n *node) Statfs(_ context.Context, out *fuse.StatfsOut) syscall.Errno {
	return size(out, n.library.Drive.Room)
}

func (n *node) Open(ctx context.Context, how uint32) (fs.FileHandle, uint32, syscall.Errno) {
	if e, is := n.tree.herald.asks(ctx); is {
		// Without a handle there is nothing that it could write to.
		_, err := n.heraldTouches(e)
		return nil, fuse.FOPEN_KEEP_CACHE, err
	}
	p, e := n.now()
	writes := how&syscall.O_ACCMODE != syscall.O_RDONLY || how&syscall.O_TRUNC != 0
	if writes && !n.may(ctx, p) {
		if how&syscall.O_ACCMODE != syscall.O_RDWR {
			// Many programs ask for both, and open the file for reading after this answer. This one wants to write.
			return nil, 0, n.closed(ctx, p)
		}
		return nil, 0, no
	}
	wait, stop := n.tree.patient(ctx)
	defer stop()
	if !n.library.Drive.Current(asking(ctx, wait), p, e) {
		// The kernel takes this from an open, and from nothing else, as the request to look the name
		// up again. The program gets the new version, or hears that the file is gone.
		return nil, 0, syscall.ESTALE
	}
	h := n.opened(ctx, n.library.Drive.OpenAt(p, e, &n.seen), writes)
	if !writes {
		// Not for longer than a program is used to. The request goes on, and the first read waits for it.
		soon, stop := context.WithTimeout(wait, openWait)
		same := h.file.Still(soon)
		if stop(); !same {
			h.Release(ctx)
			return nil, 0, syscall.ESTALE
		}
	}
	if how&syscall.O_TRUNC != 0 {
		if err := h.file.Truncate(wait, 0); err != nil {
			h.Release(ctx)
			return nil, 0, n.failed(ctx, p, err)
		}
	}
	if how&syscall.O_ACCMODE != syscall.O_WRONLY && how&syscall.O_TRUNC == 0 && h.file.Begins(how&syscall.O_ACCMODE == syscall.O_RDONLY) {
		return h, 0, 0
	}
	// The number of this file stands for one version of it, and what is written goes through the kernel. So what that kept is
	// still right.
	return h, fuse.FOPEN_KEEP_CACHE, 0
}

// openWait is how long opening a file waits to hear whether somebody has saved it since its folder was listed.
const openWait = 5 * time.Second

// opened makes the handle of an open file.
func (n *node) opened(ctx context.Context, f *drive.File, writes bool) *handle {
	program := ""
	if c, ok := fuse.FromContext(ctx); ok {
		program = programOf(int(c.Pid))
	}
	if !writes {
		f.Reading()
	}
	h := &handle{node: n, file: f.By(processOf(ctx)).Shared()}
	h.closed = n.library.Drive.Opened(n.where(""), f.Entry().Size, program)
	if writes {
		n.mu.Lock()
		defer n.mu.Unlock()
		if n.writers == nil {
			n.writers = map[*handle]bool{}
		}
		n.writers[h] = true
	}
	return h
}

// processOf returns the number of the process that asks for something, or 0 when it cannot be seen from here, as from a container. The
// kernel says which thread it is, and many programs read with one and save with another.
func processOf(ctx context.Context) int {
	c, ok := fuse.FromContext(ctx)
	if !ok || c.Pid == 0 {
		return 0
	}
	thread, now := int(c.Pid), time.Now()
	threads.Lock()
	of, known := threads.of[thread]
	threads.Unlock()
	if known && now.Sub(of.at) < time.Second {
		return of.process
	}
	about, err := os.ReadFile("/proc/" + strconv.Itoa(thread) + "/status")
	if err != nil {
		return 0
	}
	_, rest, _ := strings.Cut(string(about), "\nTgid:")
	number, _, _ := strings.Cut(rest, "\n")
	process, _ := strconv.Atoi(strings.TrimSpace(number))
	threads.Lock()
	defer threads.Unlock()
	if threads.of == nil || len(threads.of) > 1000 {
		threads.of = map[int]asker{}
	}
	threads.of[thread] = asker{process, now}
	return process
}

// threads are those that asked for something in the last second. A program can open thousands of files in that time, and the system
// takes longer to say this than to open one. No number comes up again so soon.
var threads struct {
	sync.Mutex
	of map[int]asker
}

type asker struct {
	process int
	at      time.Time
}

// programOf returns the name of a program, or "" when it is gone or not ours to look at.
func programOf(pid int) string {
	name, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/comm")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(name))
}

// handle is an open file.
type handle struct {
	node   *node
	file   *drive.File
	closed func()
}

var (
	_ fs.FileReader   = (*handle)(nil)
	_ fs.FileReleaser = (*handle)(nil)
)

func (h *handle) Read(ctx context.Context, buf []byte, off int64) (fuse.ReadResult, syscall.Errno) {
	ctx, stop := h.node.tree.patient(ctx)
	defer stop()
	n, err := h.file.ReadAt(ctx, buf, off)
	// The end of the file is no failure. A part before one is, because the program would take it
	// for the end.
	if err != nil && n < len(buf) && !atEnd(err) {
		return nil, h.node.failed(ctx, h.node.where(""), err)
	}
	return fuse.ReadResultData(buf[:n]), 0
}

func (h *handle) Release(context.Context) syscall.Errno {
	h.node.mu.Lock()
	wrote := h.node.writers[h]
	delete(h.node.writers, h)
	h.node.mu.Unlock()
	if wrote {
		h.node.told()
	}
	h.closed()
	h.file.Done()
	return 0
}

// unseen is how long a read goes on after a signal to a program that cannot be looked at.
const unseen = 10 * time.Second

// patient makes a context that ends when the program does. The kernel tells of every signal that a
// program gets, also of one that only stops it for a moment, as Ctrl-Z does. No program expects a
// local folder to give up on that, and find and cp -r would leave out whole folders.
func (t *tree) patient(ctx context.Context) (context.Context, func()) {
	c, known := fuse.FromContext(ctx)
	if !known {
		return ctx, func() {}
	}
	out, end := context.WithCancel(context.WithoutCancel(ctx))
	stop := context.AfterFunc(ctx, func() {
		// A program in another container has no number here, and nothing can be learned about it. It
		// gets a while, because most signals end nothing.
		gone := dying
		if c.Pid == 0 {
			until := time.Now().Add(unseen)
			gone = func(uint32) bool { return time.Now().After(until) }
		}
		for out.Err() == nil && !t.ending.Load() && !gone(c.Pid) {
			time.Sleep(20 * time.Millisecond)
		}
		end()
	})
	return out, func() { stop(); end() }
}

// dying says whether a thread is gone or about to go. Whatever signal ends a program, the kernel
// has a SIGKILL waiting for each of its threads then.
func dying(thread uint32) bool {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(int(thread)) + "/status")
	if err != nil {
		return true
	}
	for line := range strings.Lines(string(data)) {
		if v, found := strings.CutPrefix(line, "SigPnd:"); found {
			waiting, err := strconv.ParseUint(strings.TrimSpace(v), 16, 64)
			return err != nil || waiting&(1<<(syscall.SIGKILL-1)) != 0
		}
	}
	return true
}

// failed tells about an error, and turns it into the one that programs know.
func (n *node) failed(ctx context.Context, p string, err error) syscall.Errno {
	number := errno(err)
	if p == "" && number == syscall.ENOENT {
		// The library itself. A program that lists a folder takes the other answer for the end of an empty one.
		number = syscall.ENODEV
	}
	if n.tree.windows && ofExplorer(ctx) {
		number = forWindows(number)
	}
	switch {
	// A name that is not there is asked for all the time, one that is there is no fault of anybody, and an interrupted read is
	// a wish.
	case number == syscall.ENOENT, number == syscall.EINTR, errors.Is(err, drive.ErrClosed), errors.Is(err, drive.ErrExists), errors.Is(err, drive.ErrNotEmpty):
	default:
		n.tree.failed(n.library.Name, p, err)
	}
	return number
}

func errno(err error) syscall.Errno {
	switch {
	case errors.Is(err, context.Canceled):
		return syscall.EINTR
	case errors.Is(err, drive.ErrNotFound):
		return syscall.ENOENT
	case errors.Is(err, drive.ErrBusy):
		return syscall.EBUSY
	case errors.Is(err, drive.ErrDenied), errors.Is(err, drive.ErrClosed), errors.Is(err, drive.ErrStays), errors.Is(err, drive.ErrBraked), errors.Is(err, drive.ErrRefused):
		return syscall.EACCES
	case errors.Is(err, drive.ErrChanged):
		return syscall.ESTALE
	case errors.Is(err, drive.ErrNotFile):
		return syscall.EISDIR
	case errors.Is(err, drive.ErrNotFolder):
		return syscall.ENOTDIR
	case errors.Is(err, drive.ErrExists):
		return syscall.EEXIST
	case errors.Is(err, drive.ErrNotEmpty):
		return syscall.ENOTEMPTY
	case errors.Is(err, drive.ErrName):
		return syscall.EINVAL
	case errors.Is(err, drive.ErrLong):
		return syscall.ENAMETOOLONG
	// The disk of this computer, on which everything is that was not sent yet.
	case system.Full(err):
		return syscall.ENOSPC
	// These two are what a person can do something about, and programs show their text: "Key has
	// expired" and "Connection timed out" say more than "Input/output error". Linux 6.19 and later
	// keep them for folders and for opening a file, and say the last for reading in one.
	case errors.Is(err, drive.ErrSignedOut):
		return syscall.EKEYEXPIRED
	case errors.Is(err, drive.ErrOffline):
		return syscall.ETIMEDOUT
	default:
		return syscall.EIO
	}
}

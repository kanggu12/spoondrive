// Package mount shows libraries as folders of a Linux system. It can only read.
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
)

// known is how long the kernel uses a name and its size again before it asks. The drive answers
// out of memory, so asking costs little, and a change shows up soon.
const known = time.Second

// Library is a library in the folder.
type Library struct {
	// Name is Site/Library.
	Name  string
	Drive *drive.Drive
}

// Trouble is told about every read that failed.
type Trouble func(library, file string, err error)

// tree is what the folder has in it: sites, and in each its libraries.
type tree struct {
	// windows is whether programs of Windows read here too.
	windows bool
	trouble Trouble
	started time.Time
	// ending is set while the folder is taken off, and then nobody goes on waiting.
	ending atomic.Bool

	// mu guards sites.
	mu    sync.Mutex
	sites map[string]map[string]Library
}

// set replaces the libraries. Files that are open stay readable until they are closed, because
// each of them holds its library.
func (t *tree) set(all []Library) {
	sites := map[string]map[string]Library{}
	for _, l := range all {
		site, name, _ := strings.Cut(l.Name, "/")
		if sites[site] == nil {
			sites[site] = map[string]Library{}
		}
		sites[site][name] = l
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.sites = sites
}

// names returns what is in the folder, or in one site of it, in order.
func (t *tree) names(site string) (all []string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if site == "" {
		for name := range t.sites {
			all = append(all, name)
		}
	}
	for name := range t.sites[site] {
		all = append(all, name)
	}
	slices.Sort(all)
	return all
}

// library returns a library of a site.
func (t *tree) library(site, name string) (Library, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	l, found := t.sites[site][name]
	return l, found
}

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
	if s.site == "" {
		if !slices.Contains(s.tree.names(""), name) {
			return nil, syscall.ENOENT
		}
		s.fill(&out.Attr)
		n := s.NewInode(ctx, &shelf{tree: s.tree, site: name}, fs.StableAttr{Mode: syscall.S_IFDIR, Ino: drive.Number("site", name)})
		return n, 0
	}
	l, found := s.tree.library(s.site, name)
	if !found {
		return nil, syscall.ENOENT
	}
	s.fill(&out.Attr)
	return s.NewInode(ctx, &node{tree: s.tree, library: l, entry: drive.Entry{Folder: true, Modified: s.tree.started}},
		fs.StableAttr{Mode: syscall.S_IFDIR, Ino: l.Drive.Number("", drive.Entry{Folder: true})}), 0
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

func (s *shelf) fill(a *fuse.Attr) {
	a.Mode = syscall.S_IFDIR | 0o755
	a.Nlink = 1
	a.SetTimes(&s.tree.started, &s.tree.started, &s.tree.started)
}

func (s *shelf) Access(_ context.Context, want uint32) syscall.Errno { return may(want, true) }

func (s *shelf) Statfs(_ context.Context, out *fuse.StatfsOut) syscall.Errno { return size(out) }

// size answers how large the drive is. SharePoint does not say, and df leaves out what has none.
func size(out *fuse.StatfsOut) syscall.Errno {
	*out = fuse.StatfsOut{Bsize: 4096, Frsize: 4096, NameLen: 255}
	return 0
}

// node is a file or a folder of a library. A file that changed on the server becomes another node
// with another number, as if it had been replaced here. Programs that have the old one open keep
// its size, where a new size under them would cut off what they read without an error.
type node struct {
	fs.Inode
	fixed
	tree    *tree
	library Library
	path    string

	// seen goes with the parts that the kernel keeps of this file. Both leave together with the node.
	seen drive.Seen

	// mu guards entry, which only a folder ever changes.
	mu    sync.Mutex
	entry drive.Entry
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
	if e.Folder {
		return fs.StableAttr{Mode: syscall.S_IFDIR, Ino: n.library.Drive.Number(p, e)}
	}
	return fs.StableAttr{Mode: syscall.S_IFREG, Ino: n.library.Drive.Number(p, e)}
}

func (n *node) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	p := path.Join(n.path, name)
	wait, stop := n.tree.patient(ctx)
	defer stop()
	e, err := n.library.Drive.Lookup(wait, p)
	if err != nil {
		return nil, n.failed(ctx, p, err)
	}
	n.tree.fill(&out.Attr, e)
	at := n.stable(e, p)
	// A folder that somebody has open is known already, and has to hear of its new time.
	if known := n.GetChild(name); known != nil && known.StableAttr().Ino == at.Ino {
		if c, ok := known.Operations().(*node); ok {
			c.mu.Lock()
			c.entry = e
			c.mu.Unlock()
			return known, 0
		}
	}
	return n.NewInode(ctx, &node{tree: n.tree, library: n.library, path: p, entry: e}, at), 0
}

func (n *node) Readdir(ctx context.Context) (fs.DirStream, syscall.Errno) {
	ctx, stop := n.tree.patient(ctx)
	defer stop()
	entries, err := n.library.Drive.List(ctx, n.path)
	if err != nil {
		return nil, n.failed(ctx, n.path, err)
	}
	all := make([]fuse.DirEntry, 0, len(entries))
	for _, e := range entries {
		at := n.stable(e, path.Join(n.path, e.Name))
		all = append(all, fuse.DirEntry{Name: e.Name, Mode: at.Mode, Ino: at.Ino})
	}
	return fs.NewListDirStream(all), 0
}

func (n *node) Getattr(_ context.Context, _ fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.tree.fill(&out.Attr, n.entry)
	return 0
}

func (t *tree) fill(a *fuse.Attr, e drive.Entry) {
	// Nothing can be written here all the same, since the whole folder is there for reading only.
	// Copies take these over, and one that its owner could not change or delete would be a nuisance.
	a.Mode = syscall.S_IFREG | 0o644
	if e.Folder {
		a.Mode = syscall.S_IFDIR | 0o755
	}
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

func (n *node) Access(_ context.Context, want uint32) syscall.Errno {
	n.mu.Lock()
	defer n.mu.Unlock()
	return may(want, n.entry.Folder)
}

func (n *node) Statfs(_ context.Context, out *fuse.StatfsOut) syscall.Errno { return size(out) }

func (n *node) Open(ctx context.Context, how uint32) (fs.FileHandle, uint32, syscall.Errno) {
	if how&syscall.O_ACCMODE != syscall.O_RDONLY || how&syscall.O_TRUNC != 0 {
		return nil, 0, no
	}
	n.mu.Lock()
	e := n.entry
	n.mu.Unlock()
	wait, stop := n.tree.patient(ctx)
	defer stop()
	if !n.library.Drive.Current(wait, n.path, e) {
		// The kernel takes this from an open, and from nothing else, as the request to look the name
		// up again. The program gets the new version, or hears that the file is gone.
		return nil, 0, syscall.ESTALE
	}
	program := ""
	if c, ok := fuse.FromContext(ctx); ok {
		program = programOf(int(c.Pid))
	}
	h := &handle{node: n, file: n.library.Drive.OpenAt(n.path, e, &n.seen)}
	h.closed = n.library.Drive.Opened(n.path, e.Size, program)
	// The number of this file stands for one version of it, so what the kernel kept is still right.
	return h, fuse.FOPEN_KEEP_CACHE, 0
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
		return nil, h.node.failed(ctx, h.node.path, err)
	}
	return fuse.ReadResultData(buf[:n]), 0
}

func (h *handle) Release(context.Context) syscall.Errno {
	h.closed()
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
	if n.tree.windows && ofExplorer(ctx) {
		number = forWindows(number)
	}
	// A name that is not there is asked for all the time, and an interrupted read is a wish.
	if number != syscall.ENOENT && number != syscall.EINTR {
		n.tree.trouble(n.library.Name, p, err)
	}
	return number
}

func errno(err error) syscall.Errno {
	switch {
	case errors.Is(err, context.Canceled):
		return syscall.EINTR
	case errors.Is(err, drive.ErrNotFound):
		return syscall.ENOENT
	case errors.Is(err, drive.ErrDenied):
		return syscall.EACCES
	case errors.Is(err, drive.ErrChanged):
		return syscall.ESTALE
	case errors.Is(err, drive.ErrNotFile):
		return syscall.EISDIR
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

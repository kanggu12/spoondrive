// Package mount shows libraries as folders of a Linux system. It can only read: the kernel turns
// every change away before it gets here.
package mount

import (
	"context"
	"errors"
	"hash/fnv"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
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
	Name string
	// ID stays the same when the name changes.
	ID    string
	Drive *drive.Drive
}

// Trouble is told about every read that failed.
type Trouble func(library, file string, err error)

// tree is what the folder has in it: sites, and in each its libraries.
type tree struct {
	trouble Trouble
	started time.Time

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

// number makes the inode number of something from what it is. A program that asks twice then sees
// the same file, also after the service was started again.
func number(parts ...string) uint64 {
	h := fnv.New64a()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	// The upper half is for the numbers that the FUSE library gives out itself, and 0 and 1 are taken.
	return h.Sum64()&^(1<<63) | 2
}

// shelf is the folder itself, or a site in it. Nothing in it comes from the network.
type shelf struct {
	fs.Inode
	tree *tree
	// site is "" for the folder itself.
	site string
}

var (
	_ fs.NodeLookuper  = (*shelf)(nil)
	_ fs.NodeReaddirer = (*shelf)(nil)
	_ fs.NodeGetattrer = (*shelf)(nil)
	_ fs.NodeStatfser  = (*shelf)(nil)
)

func (s *shelf) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	if s.site == "" {
		if !slices.Contains(s.tree.names(""), name) {
			return nil, syscall.ENOENT
		}
		s.fill(&out.Attr)
		n := s.NewInode(ctx, &shelf{tree: s.tree, site: name}, fs.StableAttr{Mode: syscall.S_IFDIR, Ino: number("site", name)})
		return n, 0
	}
	l, found := s.tree.library(s.site, name)
	if !found {
		return nil, syscall.ENOENT
	}
	s.fill(&out.Attr)
	return s.NewInode(ctx, &node{tree: s.tree, library: l, entry: drive.Entry{Folder: true, Modified: s.tree.started}},
		fs.StableAttr{Mode: syscall.S_IFDIR, Ino: number("folder", l.ID, "")}), 0
}

func (s *shelf) Readdir(context.Context) (fs.DirStream, syscall.Errno) {
	var all []fuse.DirEntry
	for _, name := range s.tree.names(s.site) {
		ino := number("site", name)
		if s.site != "" {
			l, _ := s.tree.library(s.site, name)
			ino = number("folder", l.ID, "")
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
	a.Mode = syscall.S_IFDIR | 0o555
	a.Nlink = 1
	a.SetTimes(&s.tree.started, &s.tree.started, &s.tree.started)
}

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
	tree    *tree
	library Library
	path    string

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
)

// stable is what the number of an entry is made of.
func (n *node) stable(e drive.Entry, p string) fs.StableAttr {
	if e.Folder {
		return fs.StableAttr{Mode: syscall.S_IFDIR, Ino: number("folder", n.library.ID, p)}
	}
	return fs.StableAttr{Mode: syscall.S_IFREG, Ino: number("file", n.library.ID, p, e.ETag,
		strconv.FormatInt(e.Size, 10), strconv.FormatInt(e.Modified.UnixNano(), 10))}
}

func (n *node) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	p := path.Join(n.path, name)
	e, err := n.library.Drive.Lookup(ctx, p)
	if err != nil {
		return nil, n.failed(p, err)
	}
	child := n.NewInode(ctx, &node{tree: n.tree, library: n.library, path: p, entry: e}, n.stable(e, p))
	// The folder may have been known before, and then its own node is used with what was true then.
	if c, ok := child.Operations().(*node); ok {
		c.mu.Lock()
		c.entry = e
		c.mu.Unlock()
	}
	fill(&out.Attr, e)
	return child, 0
}

func (n *node) Readdir(ctx context.Context) (fs.DirStream, syscall.Errno) {
	entries, err := n.library.Drive.List(ctx, n.path)
	if err != nil {
		return nil, n.failed(n.path, err)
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
	fill(&out.Attr, n.entry)
	return 0
}

func fill(a *fuse.Attr, e drive.Entry) {
	a.Mode = syscall.S_IFREG | 0o444
	if e.Folder {
		a.Mode = syscall.S_IFDIR | 0o555
	}
	// 0 is what a deleted file has. For folders, 1 says that nobody counted what is in them.
	a.Nlink = 1
	a.Size = uint64(e.Size)
	// du adds up blocks of 512 bytes.
	a.Blocks = (a.Size + 511) / 512
	a.SetTimes(&e.Modified, &e.Modified, &e.Modified)
}

func (n *node) Statfs(_ context.Context, out *fuse.StatfsOut) syscall.Errno { return size(out) }

func (n *node) Open(ctx context.Context, _ uint32) (fs.FileHandle, uint32, syscall.Errno) {
	n.mu.Lock()
	e := n.entry
	n.mu.Unlock()
	program := ""
	if c, ok := fuse.FromContext(ctx); ok {
		program = programOf(int(c.Pid))
	}
	h := &handle{node: n, file: n.library.Drive.OpenAt(n.path, e)}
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
	n, err := h.file.ReadAt(ctx, buf, off)
	// The end of the file is no failure. A part before one is, because the program would take it
	// for the end.
	if err != nil && n < len(buf) && !atEnd(err) {
		return nil, h.node.failed(h.node.path, err)
	}
	return fuse.ReadResultData(buf[:n]), 0
}

func (h *handle) Release(context.Context) syscall.Errno {
	h.closed()
	return 0
}

// failed tells about an error, and turns it into the one that programs know.
func (n *node) failed(p string, err error) syscall.Errno {
	number := errno(err)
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
	// expired" and "Connection timed out" say more than "Input/output error".
	case errors.Is(err, drive.ErrSignedOut):
		return syscall.EKEYEXPIRED
	case errors.Is(err, drive.ErrOffline):
		return syscall.ETIMEDOUT
	default:
		return syscall.EIO
	}
}

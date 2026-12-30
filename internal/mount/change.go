//go:build !windows

package mount

import (
	"context"
	"errors"
	"strings"
	"syscall"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"

	"github.com/kanggu12/spoondrive/internal/drive"
)

// The changes that a library takes, in the folders that are open for them. The drive says no to all others.
var (
	_ fs.NodeSetattrer = (*node)(nil)
	_ fs.NodeCreater   = (*node)(nil)
	_ fs.NodeMkdirer   = (*node)(nil)
	_ fs.NodeMknoder   = (*node)(nil)
	_ fs.NodeUnlinker  = (*node)(nil)
	_ fs.NodeRmdirer   = (*node)(nil)
	_ fs.NodeRenamer   = (*node)(nil)
	_ fs.NodeSymlinker = (*node)(nil)
	_ fs.NodeLinker    = (*node)(nil)
	_ fs.NodeFsyncer   = (*node)(nil)
	_ fs.FileWriter    = (*handle)(nil)
	_ fs.FileFlusher   = (*handle)(nil)
)

// owner says whether a request comes from the person whose files these are, or from root. When others can look into the folder,
// they still do not change anything in the name of that person.
func (t *tree) owner(ctx context.Context) bool {
	c, known := fuse.FromContext(ctx)
	return !t.who.Others || known && (c.Uid == t.who.Owner.UID || c.Uid == 0)
}

// may says whether whoever asks may change what is at a path.
func (n *node) may(ctx context.Context, p string) bool {
	if _, is := n.tree.herald.changes(ctx); is {
		// It never changes anything, and what it is there for is answered before anybody asks this.
		return false
	}
	return n.library.Drive.May(p) && n.tree.owner(ctx)
}

// closed is the answer to a program that may not change what is at a path, and has the log say why.
func (n *node) closed(ctx context.Context, p string) syscall.Errno {
	program := programOf(processOf(ctx))
	if n.tree.windows && ofExplorer(ctx) {
		// The name of what brings it here says nothing to anybody.
		program = "a program on Windows"
	}
	n.tree.refused(n.library, p, program)
	return no
}

// Mknod is what the herald does. Programs make files in another way, and SharePoint has nothing else that this could make.
func (n *node) Mknod(ctx context.Context, name string, mode, _ uint32, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	if e, is := n.tree.herald.changes(ctx); is && mode&syscall.S_IFMT == syscall.S_IFREG {
		return n.heraldMakes(ctx, e, name, false, out)
	}
	return nil, no
}

func (n *node) Create(ctx context.Context, name string, how, _ uint32, out *fuse.EntryOut) (*fs.Inode, fs.FileHandle, uint32, syscall.Errno) {
	p := n.where(name)
	if !n.may(ctx, p) {
		return nil, nil, 0, n.closed(ctx, p)
	}
	wait, stop := n.tree.patient(ctx)
	defer stop()
	f, err := n.library.Drive.Create(drive.By(wait, processOf(ctx)), p, how&syscall.O_EXCL != 0)
	if err == nil && how&syscall.O_TRUNC != 0 && f.Entry().Size > 0 {
		// Somebody else made it since the kernel looked, and it does not ask again whether it is empty.
		if err = f.Truncate(wait, 0); err != nil {
			f.Done()
		}
	}
	if err != nil {
		return nil, nil, 0, n.failed(ctx, p, err)
	}
	n.did(name)
	c := n.child(ctx, p, n.library.Drive.Now(p, f.Entry()), out)
	return c, c.Operations().(*node).opened(ctx, f, true), 0, 0
}

func (n *node) Mkdir(ctx context.Context, name string, _ uint32, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	if e, is := n.tree.herald.changes(ctx); is {
		return n.heraldMakes(ctx, e, name, true, out)
	}
	p := n.where(name)
	if !n.may(ctx, p) {
		return nil, n.closed(ctx, p)
	}
	wait, stop := n.tree.patient(ctx)
	defer stop()
	e, err := n.library.Drive.Mkdir(asking(ctx, wait), p)
	if err != nil {
		return nil, n.failed(ctx, p, err)
	}
	n.did(name)
	return n.child(ctx, p, e, out), 0
}

func (n *node) Unlink(ctx context.Context, name string) syscall.Errno { return n.remove(ctx, name) }

func (n *node) Rmdir(ctx context.Context, name string) syscall.Errno { return n.remove(ctx, name) }

func (n *node) remove(ctx context.Context, name string) syscall.Errno {
	if e, is := n.tree.herald.changes(ctx); is {
		return n.heraldDeletes(e, name)
	}
	p := n.where(name)
	if !n.may(ctx, p) {
		return n.closed(ctx, p)
	}
	wait, stop := n.tree.patient(ctx)
	defer stop()
	// What the program looked at a moment ago. Somebody may have saved a newer version since then.
	var shown *drive.Entry
	if known := n.GetChild(name); known != nil {
		if c, ok := known.Operations().(*node); ok {
			_, e := c.now()
			shown = &e
		}
	}
	if err := n.library.Drive.Remove(named(ctx, wait), p, shown); err != nil {
		return n.failed(ctx, p, inUse(err))
	}
	n.did(name)
	return 0
}

// named says who asks for a change that the log tells of.
func named(asks, ctx context.Context) context.Context {
	ctx = drive.By(ctx, processOf(asks))
	if c, ok := fuse.FromContext(asks); ok && c.Pid != 0 {
		ctx = drive.Called(ctx, programOf(int(c.Pid)))
	}
	return ctx
}

// keepOther is what renameat2(2) has as RENAME_NOREPLACE.
const keepOther = 1

func (n *node) Rename(ctx context.Context, name string, into fs.InodeEmbedder, newName string, how uint32) syscall.Errno {
	if e, is := n.tree.herald.changes(ctx); is {
		err := n.heraldMoves(e, name, into, newName)
		if err == 0 {
			n.did(name)
			into.(*node).did(newName)
		}
		return err
	}
	to, ok := into.(*node)
	from := n.where(name)
	if !ok {
		return no
	}
	if !n.may(ctx, from) {
		return n.closed(ctx, from)
	}
	wait, stop := n.tree.patient(ctx)
	defer stop()
	if to.library.Drive != n.library.Drive {
		// A program goes on with a copy after this answer, and deletes the one here then. If it may not do that, it gets no copy.
		if err := n.library.Drive.MayLeave(wait, from); err != nil {
			return n.failed(ctx, from, inUse(err))
		}
		return syscall.EXDEV
	}
	p := to.where(newName)
	switch {
	case !to.may(ctx, p):
		return to.closed(ctx, p)
	case how&^keepOther != 0:
		// To swap two files in one step takes a server that does that.
		return syscall.EINVAL
	}
	if err := n.library.Drive.Rename(named(ctx, wait), from, p, how&keepOther == 0); err != nil {
		return n.failed(ctx, from, inUse(err))
	}
	n.did(name)
	to.did(newName)
	if moved := n.GetChild(name); moved != nil {
		renamed(moved, from, p)
		// Until the system looks the new name up, it asks this node, which was about something on the server.
		if m, ok := moved.Operations().(*node); ok {
			if e, err := n.library.Drive.Lookup(wait, p); err == nil {
				m.mu.Lock()
				m.entry = e
				m.mu.Unlock()
			}
		}
	}
	return 0
}

// renamed tells a node, and all that the system knows below it, that it is somewhere else now.
func renamed(i *fs.Inode, from, to string) {
	n, ok := i.Operations().(*node)
	if !ok {
		return
	}
	n.mu.Lock()
	if n.path == from || strings.HasPrefix(n.path, from+"/") {
		n.path = to + n.path[len(from):]
	}
	n.mu.Unlock()
	for _, c := range i.Children() {
		renamed(c, from, to)
	}
}

// Symlink and Link are what SharePoint does not have. Programs know this answer, and do without.
func (n *node) Symlink(context.Context, string, string, *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	return nil, n.unknown()
}

func (n *node) Link(context.Context, fs.InodeEmbedder, string, *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	return nil, n.unknown()
}

// told is did for this one itself.
func (n *node) told() {
	if name, above := n.Parent(); above != nil {
		if up, ok := above.Operations().(*node); ok {
			up.did(name)
		}
	}
}

func (n *node) unknown() syscall.Errno {
	if n.library.Drive.Holds(n.where("")) {
		return syscall.EPERM
	}
	return no
}

func (n *node) Setattr(ctx context.Context, f fs.FileHandle, in *fuse.SetAttrIn, out *fuse.AttrOut) syscall.Errno {
	if e, is := n.tree.herald.changes(ctx); is {
		if _, set := in.GetSize(); set {
			return no
		}
		now, err := n.heraldTouches(e)
		n.tree.fill(&out.Attr, now)
		return err
	}
	p, e := n.now()
	size, set := in.GetSize()
	if !n.may(ctx, p) && (set || !e.Folder || !n.library.Drive.Holds(p) || !n.tree.owner(ctx)) {
		// Programs that copy a whole folder give its time to the one that is open for changes too, and say that all of it failed
		// when they cannot.
		return no
	}
	if set {
		wait, stop := n.tree.patient(ctx)
		defer stop()
		if err := n.cut(wait, f, int64(size)); err != nil {
			return n.failed(ctx, p, err)
		}
	}
	if at, set := in.GetMTime(); set {
		n.library.Drive.SetTime(p, e, at)
	}
	n.told()
	// SharePoint has no owners and no modes, and programs that copy a file would stop at an error.
	return n.Getattr(ctx, f, out)
}

// cut makes a file so long.
func (n *node) cut(ctx context.Context, f fs.FileHandle, size int64) error {
	p, e := n.now()
	if e.Folder {
		return drive.ErrNotFile
	}
	h, _ := f.(*handle)
	program := processOf(ctx)
	n.mu.Lock()
	for one := range n.writers {
		// The kernel does not say which, not even right after a program opened it to begin anew. The file is whole when that
		// program closes it, and not now. Through that of another program, it would go on from what that one has read.
		if h == nil && one.file.Of(program) {
			h = one
		}
	}
	n.mu.Unlock()
	if h != nil {
		// It may be closed meanwhile.
		if err := h.file.Truncate(ctx, size); !errors.Is(err, drive.ErrClosed) {
			return err
		}
	}
	own := n.library.Drive.OpenAt(p, e, &n.seen).By(program).Shared()
	defer own.Done()
	if err := own.Truncate(ctx, size); err != nil {
		return err
	}
	return own.Flush()
}

// Fsync is asked for files and for folders. A program that has the answer relies on it after a power cut.
func (n *node) Fsync(ctx context.Context, f fs.FileHandle, _ uint32) syscall.Errno {
	if h, ok := f.(*handle); ok {
		// Whoever asks need not be who wrote it.
		if err := h.file.Sync(); err != nil {
			return h.node.failed(ctx, h.node.where(""), err)
		}
		return 0
	}
	// What is in a folder is on the disk with each file in it.
	return 0
}

func (h *handle) Write(ctx context.Context, data []byte, off int64) (uint32, syscall.Errno) {
	wait, stop := h.node.tree.patient(ctx)
	defer stop()
	n, err := h.file.WriteAt(wait, data, off)
	if err != nil {
		return uint32(n), h.node.failed(ctx, h.node.where(""), err)
	}
	return uint32(n), 0
}

// Flush is called for each close(2), and whoever closes the file hears whether it is saved.
func (h *handle) Flush(ctx context.Context) syscall.Errno {
	if err := h.file.Closes(); err != nil {
		return h.node.failed(ctx, h.node.where(""), err)
	}
	return 0
}

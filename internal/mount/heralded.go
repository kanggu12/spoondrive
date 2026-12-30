//go:build !windows

package mount

import (
	"context"
	"path"
	"slices"
	"syscall"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"

	"github.com/kanggu12/spoondrive/internal/drive"
)

// What the drive answers to the herald. All of this only looks at what is known here. Nothing is asked of the server or changed on it,
// and nothing waits.

// heraldLooks answers when the herald looks for a name. The kernel does that before all else.
func (n *node) heraldLooks(ctx context.Context, e *errand, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	p := n.where(name)
	known := n.GetChild(name)
	switch {
	case e.about(n.EmbeddedInode(), name, came):
		// Then the kernel asks for it to be made.
		return nil, syscall.ENOENT
	case e.about(n.EmbeddedInode(), name, went), e.brings(n, name):
		if known == nil {
			return nil, syscall.ENOENT
		}
		if c, ok := known.Operations().(*node); ok {
			_, is := c.now()
			n.tree.fill(&out.Attr, is)
			return known, 0
		}
		return nil, syscall.ENOENT
	case e.about(n.EmbeddedInode(), name, gone):
		if now, there := n.library.Drive.Here(p); there && now.Folder == e.Folder {
			// It has come back, or a program has made another one. The kernel hears how that one is: with the size of the one before it would
			// put what a program adds to it in the wrong place. Then it hears no.
			return n.child(ctx, p, now, out), 0
		}
		if known != nil && known.IsDir() == e.Folder {
			if c, ok := known.Operations().(*node); ok {
				_, is := c.now()
				n.tree.fill(&out.Attr, is)
				return known, 0
			}
		}
		at := n.stable(e.was, p)
		at.Gen = made.Add(1)
		n.tree.fill(&out.Attr, e.was)
		return n.NewInode(ctx, &node{tree: n.tree, library: n.library, path: p, entry: e.was}, at), 0
	}
	if now, there := n.library.Drive.Here(p); there {
		return n.child(ctx, p, now, out), 0
	}
	if known != nil {
		// A folder on the way to the one of the news. Whether it is there still is not for the herald to find out.
		if c, ok := known.Operations().(*node); ok {
			_, is := c.now()
			n.tree.fill(&out.Attr, is)
			return known, 0
		}
	}
	return nil, syscall.ENOENT
}

// Mkdir and Rmdir are for the herald, when a library is on or off now. Nobody else can do that here.
func (s *shelf) Mkdir(ctx context.Context, name string, _ uint32, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	if e, is := s.tree.herald.changes(ctx); is && e.about(s.EmbeddedInode(), name, came) {
		return s.on(ctx, name, out)
	}
	return nil, no
}

func (s *shelf) Rmdir(ctx context.Context, name string) syscall.Errno {
	if e, is := s.tree.herald.changes(ctx); is && e.about(s.EmbeddedInode(), name, gone) && !slices.Contains(s.tree.names(s.site), name) {
		s.tree.out(s.site, name)
		return 0
	}
	return no
}

// heraldMakes answers when the herald makes what is there already. The kernel holds the folder now, and so no program can do anything with
// this name meanwhile.
func (n *node) heraldMakes(ctx context.Context, e *errand, name string, folder bool, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	p := n.where(name)
	now, there := n.library.Drive.Here(p)
	if !e.about(n.EmbeddedInode(), name, came) || !there || now.Folder != folder {
		return nil, no
	}
	if now.InHand() {
		// A program may write to it, and the kernel takes the size from this answer. That one can be larger by then. It is told later.
		return nil, syscall.EBUSY
	}
	return n.child(ctx, p, now, out), 0
}

// heraldDeletes answers when the herald deletes what is gone already.
func (n *node) heraldDeletes(e *errand, name string) syscall.Errno {
	if !e.about(n.EmbeddedInode(), name, gone) {
		return no
	}
	if now, there := n.library.Drive.Here(n.where(name)); there && now.Folder == e.Folder {
		// It has come back, or a program has made another one. A folder in the place of a file is told of after this.
		return no
	}
	return 0
}

// heraldTouches answers when the herald sets the time of a file or opens it, and changes nothing.
func (n *node) heraldTouches(e *errand) (drive.Entry, syscall.Errno) {
	p, _ := n.now()
	name, above := n.Parent()
	now, there := n.library.Drive.Here(p)
	switch {
	case !there || above == nil || !e.about(above, name, changed, touched) || path.Base(p) != name:
		return now, no
	case n.library.Drive.Number(p, now) != n.StableAttr().Ino:
		// The kernel still has the version before. After this answer it looks the name up anew, and a program that hears of the news gets
		// the new one.
		return now, syscall.ESTALE
	}
	return now, 0
}

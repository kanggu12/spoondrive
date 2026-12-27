//go:build !windows

package mount

import (
	"bytes"
	"context"
	"os"
	"syscall"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
)

// windows is whether programs of Windows open files here. They get "access denied" when they ask to
// write, and Word, Excel and PowerPoint then open the file for reading. A folder that the kernel
// has for reading only looks to them like a disk with a lock on it, and they give up. Linux
// programs get along with both, and there the kernel turns every change away before it gets here.
var windows = ofWindows()

// ofWindows says whether the kernel is the one of WSL. A container on WSL has it too, and its folder can
// be open in the Explorer as well.
func ofWindows() bool {
	release, err := os.ReadFile("/proc/sys/kernel/osrelease")
	if err != nil {
		return false
	}
	if bytes.Contains(bytes.ToLower(release), []byte("microsoft")) {
		return true
	}
	// Somebody built a kernel with another name.
	for _, name := range []string{"WSLInterop", "WSLInterop-late"} {
		if _, err := os.Stat("/proc/sys/fs/binfmt_misc/" + name); err == nil {
			return true
		}
	}
	return false
}

// fixed says no to every change. All that is in the folder has it.
type fixed struct{}

var (
	_ fs.NodeSetattrer = fixed{}
	_ fs.NodeCreater   = fixed{}
	_ fs.NodeMknoder   = fixed{}
	_ fs.NodeMkdirer   = fixed{}
	_ fs.NodeSymlinker = fixed{}
	_ fs.NodeLinker    = fixed{}
	_ fs.NodeUnlinker  = fixed{}
	_ fs.NodeRmdirer   = fixed{}
	_ fs.NodeRenamer   = fixed{}
)

const no = syscall.EACCES

// may answers programs that ask before they try, as editors do. The numbers are those of access(2): 2 is
// to write, and 1 to run a file or to enter a folder.
func may(want uint32, folder bool) syscall.Errno {
	if want&2 != 0 || want&1 != 0 && !folder {
		return no
	}
	return 0
}

func (fixed) Setattr(context.Context, fs.FileHandle, *fuse.SetAttrIn, *fuse.AttrOut) syscall.Errno {
	return no
}

func (fixed) Create(context.Context, string, uint32, uint32, *fuse.EntryOut) (*fs.Inode, fs.FileHandle, uint32, syscall.Errno) {
	return nil, nil, 0, no
}

func (fixed) Mknod(context.Context, string, uint32, uint32, *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	return nil, no
}

func (fixed) Mkdir(context.Context, string, uint32, *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	return nil, no
}

func (fixed) Symlink(context.Context, string, string, *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	return nil, no
}

func (fixed) Link(context.Context, fs.InodeEmbedder, string, *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	return nil, no
}

func (fixed) Unlink(context.Context, string) syscall.Errno { return no }

func (fixed) Rmdir(context.Context, string) syscall.Errno { return no }

func (fixed) Rename(context.Context, string, fs.InodeEmbedder, string, uint32) syscall.Errno {
	return no
}

// ofExplorer says whether a request comes from Windows. All of those come through one program of WSL.
func ofExplorer(ctx context.Context) bool {
	c, known := fuse.FromContext(ctx)
	return known && programOf(int(c.Pid)) == "init"
}

// forWindows turns an error into one that Windows has words for. For all that it does not know it says
// that "a device attached to the system is not functioning", and people look for a broken disk. For this
// one it says that the operation could not be completed and that one should try again.
func forWindows(number syscall.Errno) syscall.Errno {
	switch number {
	case syscall.EKEYEXPIRED, syscall.ETIMEDOUT, syscall.ESTALE, syscall.EIO:
		return syscall.EAGAIN
	}
	return number
}

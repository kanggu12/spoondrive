//go:build !windows

package mount

import (
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/hanwen/go-fuse/v2/fs"

	"github.com/kanggu12/spoondrive/internal/drive"
)

// Went has the windows on a folder and the programs that work in it go along, when somebody else has moved it. The herald does here what was
// done on the server, and so the kernel takes along all that it knows of the folder. It can take some seconds.
func (m *Mount) Went(d *drive.Drive, from, to string) {
	t := m.tree
	l, on := t.of(d)
	if !on || t.ending.Load() {
		return
	}
	if m.carries(l, from, to) {
		t.along(l, from, to)
		return
	}
	// A window of Explorer is on Windows and keeps nothing open here, so what the kernel has of the folder says nothing about it.
	t.lookers.mu.Lock()
	goes := t.lookers.inExplorerBelow(l, from, to)
	t.lookers.mu.Unlock()
	t.sends(goes)
}

// carries has the kernel take along what it knows of a folder, and says whether it did.
func (m *Mount) carries(l Library, from, to string) bool {
	t, d := m.tree, l.Drive
	above := m.known(l, parent(from))
	if above == nil || above.GetChild(path.Base(from)) == nil {
		// The kernel knows nothing of it, and so no program of Linux is in there.
		return false
	}
	e := errand{order: order{Deed: went, Folder: true, In: t.herald.at(l, parent(from)), Name: path.Base(from), To: t.herald.at(l, parent(to)), As: path.Base(to)}, in: above}
	for range mostTries {
		err := t.herald.tell(e)
		if err == nil {
			return true
		}
		into := m.known(l, parent(to))
		if !errors.Is(err, syscall.EEXIST) || into == nil || len(m.Stands(d, to)) > 0 || t.lookers.watches(d, to) {
			return false
		}
		// A program has seen it under its new name already, as one that lists the folder above all the time. Nobody is in there, and so the kernel
		// can forget that name.
		into.NotifyEntry(path.Base(to))
	}
	return false
}

// mostTries is how often the kernel is asked to take a folder along.
const mostTries = 5

// goes returns the new path of a name in a folder, when nothing was at the one before because the folder is on its way to somewhere else at this
// moment. A program that is in there would find it empty otherwise, for once.
func (n *node) goes(name string, err error) (now string, goes bool) {
	if errors.Is(err, drive.ErrNotFound) {
		now, goes = n.library.Drive.Goes(n.where(""))
	}
	return path.Join(now, name), goes
}

// known returns what the kernel has of a folder in a library, or nil when that is nothing.
func (m *Mount) known(l Library, p string) *fs.Inode {
	at := m.root
	for _, name := range strings.Split(path.Join(l.Name, p), "/") {
		if at = at.GetChild(name); at == nil {
			return nil
		}
	}
	return at
}

// watches says whether a program listens to a folder or to one below it.
func (l *lookers) watches(d *drive.Drive, p string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, one := range l.all {
		if one.watched != nil && one.library.Drive == d && (one.path == p || strings.HasPrefix(one.path, p+"/")) {
			return true
		}
	}
	return false
}

// Stands returns the folders of a library that programs are in, at a path or below it.
func (m *Mount) Stands(d *drive.Drive, p string) (all []string) {
	l, on := m.tree.of(d)
	if !on {
		return nil
	}
	root := real(m.folder) + "/" + l.Name + "/"
	links, _ := filepath.Glob("/proc/[0-9]*/cwd")
	for _, link := range links {
		// Those of other people cannot be read, and they are not in here.
		at, err := os.Readlink(link)
		if rest, in := strings.CutPrefix(at, root); err == nil && in && (p == "" || rest == p || strings.HasPrefix(rest, p+"/")) && !slices.Contains(all, rest) {
			all = append(all, rest)
		}
	}
	return all
}

// along has the drive look for changes where the windows are now.
func (t *tree) along(l Library, from, to string) {
	k := &t.lookers
	var starts []start
	k.mu.Lock()
	goes := k.inExplorerBelow(l, from, to)
	for ino, one := range k.all {
		if !one.isIn(l, from) {
			continue
		}
		next := &looked{node: one.node, library: l, path: to + one.path[len(from):], listed: one.listed, person: one.person}
		next.picture = l.Drive.Picture(next.path, 0, func(news drive.News) drive.Heard { return t.say(next, news) })
		next.picture.Follows(one.picture)
		if one.watched != nil {
			one.watched.Stop()
			starts = append(starts, start{next, ino})
		}
		k.all[ino] = next
	}
	k.mu.Unlock()
	t.start(starts)
	t.sends(goes)
}

// isIn says whether this is a folder or one below it.
func (one *looked) isIn(l Library, p string) bool {
	return one.library.Drive == l.Drive && (one.path == p || strings.HasPrefix(one.path, p+"/"))
}

// inExplorerBelow returns where the windows of Explorer on a folder that has moved, and on those below it, belong now, by the paths that they
// have. mu is held.
func (k *lookers) inExplorerBelow(l Library, from, to string) map[string]string {
	goes := map[string]string{}
	for _, one := range k.all {
		if !one.isIn(l, from) {
			continue
		}
		old, now := inWindowsStyle(l, one.path), inWindowsStyle(l, to+one.path[len(from):])
		for _, at := range one.windows {
			if is, whole := strings.CutSuffix(strings.TrimRight(at, `\`), old); whole {
				goes[at] = is + now
			}
		}
	}
	return goes
}

// sends has Explorer show other folders in some windows.
func (t *tree) sends(goes map[string]string) {
	t.lookers.mu.Lock()
	helper := t.lookers.windows.helper
	t.lookers.mu.Unlock()
	if helper == nil {
		return
	}
	for at, now := range goes {
		_ = helper.Goes(at, now)
	}
}

// inWindowsStyle is the end of a path, as Windows writes it.
func inWindowsStyle(l Library, p string) string {
	return `\` + strings.ReplaceAll(path.Join(l.Name, p), "/", `\`)
}

// heraldMoves answers when the herald moves what is somewhere else already.
func (n *node) heraldMoves(e *errand, name string, into fs.InodeEmbedder, newName string) syscall.Errno {
	to, ok := into.(*node)
	known := n.GetChild(name)
	if !ok || known == nil || !known.IsDir() || !e.about(n.EmbeddedInode(), name, went) || to.library.Drive != n.library.Drive || !e.brings(to, newName) {
		return no
	}
	renamed(known, n.where(name), to.where(newName))
	return 0
}

// brings says whether an errand is about something that has this name in a folder now.
func (e *errand) brings(in *node, name string) bool {
	return e != nil && e.Deed == went && e.As == name && e.To == in.tree.herald.at(in.library, in.where(""))
}

// Vague is whether every new file is asked for as if the program had said that nothing may be there yet. Linux passes on what the program has said.
const Vague = false

// Browses says whether a program is one with which people look through folders, or one that does so by itself. What it reads says nothing about
// what it works with.
func Browses(program int) bool {
	name := programOf(program)
	// All programs of Windows come through one on WSL, and that one never ends.
	return browses(name) || windows && name == "init"
}

// at is where something of a library is on this computer.
func (h *herald) at(l Library, p string) string {
	return filepath.Join(h.folder, filepath.FromSlash(path.Join(l.Name, p)))
}

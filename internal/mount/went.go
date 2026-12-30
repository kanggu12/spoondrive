//go:build !windows

package mount

import (
	"path"
	"path/filepath"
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
	above := m.root
	for _, name := range strings.Split(path.Join(l.Name, parent(from)), "/") {
		if above = above.GetChild(name); above == nil {
			// The kernel knows nothing of it, and so nobody is in there.
			return
		}
	}
	if above.GetChild(path.Base(from)) == nil {
		return
	}
	e := errand{order: order{Deed: went, Folder: true, In: t.herald.at(l, parent(from)), Name: path.Base(from), To: t.herald.at(l, parent(to)), As: path.Base(to)}, in: above}
	if t.herald.tell(e) == nil {
		t.along(l, from, to)
	}
}

// along has the drive look for changes where the windows are now.
func (t *tree) along(l Library, from, to string) {
	k := &t.lookers
	var starts []start
	// goes are the windows of Explorer, by the paths that they have.
	goes := map[string]string{}
	k.mu.Lock()
	for ino, one := range k.all {
		if one.library.Drive != l.Drive || one.path != from && !strings.HasPrefix(one.path, from+"/") {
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
		for _, at := range one.windows {
			old, now := inWindowsStyle(l, one.path), inWindowsStyle(l, next.path)
			if is, whole := strings.CutSuffix(strings.TrimRight(at, `\`), old); whole {
				goes[at] = is + now
			}
		}
	}
	helper := k.windows.helper
	k.mu.Unlock()
	t.start(starts)
	for at, now := range goes {
		if helper != nil {
			_ = helper.Goes(at, now)
		}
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

//go:build !windows

package mount

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"

	"github.com/kanggu12/spoondrive/internal/system"
)

// kind is the type under which the system lists the drive. It also tells our mounts from others.
const kind = "fuse.spoondrive"

// Driver finds out whether the system can show a drive to this person, and what is missing otherwise.
func Driver() error {
	if _, err := os.Stat("/dev/fuse"); err != nil {
		return ErrNoFuse
	}
	if Helper() == "" && os.Geteuid() != 0 {
		return ErrNoHelper
	}
	return nil
}

var (
	// ErrNoFuse means that the kernel does not offer what every drive like this one needs.
	ErrNoFuse = errors.New("this system has no /dev/fuse")
	// ErrNoHelper means that the program is missing that mounts for people who are not root.
	ErrNoHelper = errors.New("fusermount3 is missing")
)

// Helper returns the program that mounts for people who are not root.
func Helper() string {
	for _, name := range []string{"fusermount3", "fusermount"} {
		if _, err := exec.LookPath(name); err == nil {
			return name
		}
	}
	return ""
}

// Mount is the folder while it is on the system.
type Mount struct {
	folder string
	// entry is what the system lists this mount with: its own number and that of what is on it. Both stay when a folder above gets another
	// name. The first is given out again later, and a copy in a second place has the same second one.
	entry  string
	tree   *tree
	root   *fs.Inode
	server *fuse.Server
}

// New puts the folder on the system, with nothing in it.
func New(folder string, who Who, trouble Trouble) (*Mount, error) {
	if who.Owner == nil {
		who.Owner = &Owner{uint32(os.Getuid()), uint32(os.Getgid())}
	}
	if err := Prepare(folder); err != nil {
		return nil, err
	}
	// The helper that mounts refuses a path that ends in a link.
	folder = real(folder)
	m := &Mount{folder: folder, tree: &tree{trouble: trouble, started: time.Now(), windows: windows, who: who}}
	m.tree.herald.folder = folder
	m.tree.lookers.windows.never = !windows
	second, none := known, time.Duration(0)
	o := &fs.Options{
		EntryTimeout: &second,
		AttrTimeout:  &second,
		// A file that somebody just put there would stay hidden behind the answer that it is not.
		NegativeTimeout: &none,
		UID:             who.Owner.UID,
		GID:             who.Owner.GID,
		// The number that the kernel has for it from the beginning. Without this it changes when somebody first asks, and those who listen
		// to the folder before that are not found.
		RootStableAttr: &fs.StableAttr{Ino: 1},
		MountOptions: fuse.MountOptions{
			AllowOther: who.Others,
			FsName:     "spoondrive",
			Name:       strings.TrimPrefix(kind, "fuse."),
			// Larger reads and writes mean fewer ways between the kernel and here.
			MaxWrite:     1 << 20,
			MaxReadAhead: 1 << 20,
			// The kernel lets only 12 reads wait by itself. While somebody is signed out those of a few
			// programs wait for minutes, and nobody else could read what is here already.
			MaxBackground: 256,
			// SharePoint has nothing of the kind, and ls asks for each file.
			DisableXAttrs: true,
			// The program that asked gets an error, and all others go on.
			PanicHandler: func(why any) fuse.Status {
				trouble("", "", system.Caught(why))
				return fuse.EIO
			},
		},
	}
	if os.Geteuid() == 0 {
		// root needs no helper, and a small system has none.
		o.DirectMountStrict = true
		o.DirectMountFlags = syscall.MS_NOSUID | syscall.MS_NODEV
	}
	root := &shelf{tree: m.tree}
	server, err := fs.Mount(folder, root, o)
	if err != nil {
		return nil, explain(err)
	}
	toOurselves()
	m.server, m.root = server, root.EmbeddedInode()
	_, m.entry = listed(folder)
	return m, nil
}

// Rest takes the lock that all programs need, and so hangs where they do.
func (m *Mount) Rest() {
	m.tree.mu.Lock()
	defer m.tree.mu.Unlock()
}

// explain says what a person can do about a mount that failed.
func explain(err error) error {
	if _, missing := os.Stat("/dev/fuse"); missing != nil {
		return errors.New("there is no /dev/fuse here, which every drive like this one needs. A container gets it with --device /dev/fuse")
	}
	if _, missing := exec.LookPath("fusermount3"); missing != nil && os.Geteuid() != 0 {
		if _, missing := exec.LookPath("fusermount"); missing != nil {
			return errors.New("fusermount3 is missing. It comes with the package fuse3")
		}
	}
	if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) {
		if os.Geteuid() == 0 {
			return errors.New("this container may not mount. It needs --cap-add SYS_ADMIN and --device /dev/fuse, and on Debian and Ubuntu also --security-opt apparmor=unconfined")
		}
	}
	return fmt.Errorf("the folder cannot be put on this system: %w", err)
}

// ErrOnlyRoot means that this person may not show the folder to others.
var ErrOnlyRoot = errors.New("only root may let others read the folder, unless /etc/fuse.conf has the line user_allow_other")

// ForOthers says whether this person may show the folder to others. The program that mounts says the
// same later, in words of its own.
func ForOthers() error {
	if os.Geteuid() == 0 {
		return nil
	}
	conf, err := os.ReadFile("/etc/fuse.conf")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if !slices.ContainsFunc(strings.Split(string(conf), "\n"), func(l string) bool { return strings.TrimSpace(l) == "user_allow_other" }) {
		return ErrOnlyRoot
	}
	return nil
}

// Folder returns where it is.
func (m *Mount) Folder() string { return m.folder }

// toOurselves keeps the way to the kernel from the programs that are started here. As root the library opens it so that they all get it.
// The folder of a service that crashed would then hang for as long as one of them runs, and with it whoever looks into it.
func toOurselves() {
	const all = "/proc/self/fd"
	files, _ := os.ReadDir(all)
	for _, f := range files {
		if to, _ := os.Readlink(filepath.Join(all, f.Name())); to != "/dev/fuse" {
			continue
		}
		if n, err := strconv.Atoi(f.Name()); err == nil {
			syscall.CloseOnExec(n)
		}
	}
}

// Set says which libraries are in the folder.
func (m *Mount) Set(all []Library) {
	r := &m.tree.rack
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.telling {
		r.shown = m.tree.contents()
	}
	m.tree.set(all)
	if !r.telling {
		r.telling = true
		go m.tree.others(m.root)
	}
}

// Settle is for Windows, which says only some time later that a program has closed a file.
func (m *Mount) Settle() {}

// Lingers is for Windows too. Here the folder is off when Close says so.
func Lingers() bool { return false }

// Close takes the folder off the system. With now it also does so under programs that use it.
func (m *Mount) Close(now bool) error {
	// A read that nobody waits for any more would hold it up.
	m.tree.ending.Store(true)
	m.tree.herald.end(true)
	if now {
		// The folder goes at once, and what programs have open fails when the service ends.
		return detach(m.folder)
	}
	ended := make(chan error, 1)
	go func() { ended <- m.server.Unmount() }()
	select {
	case err := <-ended:
		// It also fails when somebody else was faster.
		if err != nil && !m.off() {
			m.tree.ending.Store(false)
			m.tree.herald.end(false)
			return why(err)
		}
	case <-m.away(50 * time.Millisecond):
	}
	return nil
}

// off says whether the folder is not on the system any more.
func (m *Mount) off() bool {
	data, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil || m.entry == "" {
		// Nobody knows, and then it is the kernel that says so.
		return false
	}
	for line := range strings.Lines(string(data)) {
		if fields := strings.Fields(line); len(fields) > 2 && fields[0]+" "+fields[2] == m.entry {
			return false
		}
	}
	return true
}

// away is closed when the folder has been off the system for a second. It looks once in each of the times given, and never
// goes by one look alone: a list that changes while it is read can miss a line.
//
// The kernel says it at once, but only when nobody has the folder any more. A container or a service with its own view of
// the system gets a copy of all that is there when it starts, and can keep it for days. So can a second place of the same
// system. Whoever waits for the kernel then waits as long, and the drive neither ends nor comes up again.
func (m *Mount) away(each time.Duration) <-chan struct{} {
	gone := make(chan struct{})
	go func() {
		defer close(gone)
		for since := (time.Time{}); ; time.Sleep(each) {
			switch {
			case !m.off():
				since = time.Time{}
			case since.IsZero():
				since = time.Now()
			case time.Since(since) >= time.Second:
				return
			}
		}
	}()
	return gone
}

// why tells a folder that a program uses from one that the system does not let go. Nearly always it is the
// first, and so it is also the answer for what is not known.
func why(err error) error {
	said, _, _ := strings.Cut(strings.TrimSpace(err.Error()), "\n")
	said, _, _ = strings.Cut(said, " (code ")
	for _, no := range []error{syscall.EACCES, syscall.EPERM, exec.ErrNotFound} {
		if errors.Is(err, no) || strings.Contains(strings.ToLower(said), no.Error()) {
			return errors.New(said)
		}
	}
	return ErrBusy
}

// Wait returns when the folder is off the system, whoever took it off.
func (m *Mount) Wait() {
	ended := make(chan struct{})
	go func() { m.server.Wait(); close(ended) }()
	select {
	case <-ended:
	// This goes on for as long as the drive is up, and so it looks rarely.
	case <-m.away(2 * time.Second):
	}
	m.tree.lookers.leaveAll()
	m.tree.herald.end(true)
}

// Prepare makes sure that the folder is there and can be used. Only the one service that runs may
// call it.
func Prepare(folder string) error {
	if _, err := Clean(folder); errors.Is(err, ErrTaken) {
		return err
	} else if err != nil {
		return fmt.Errorf("the folder of the last run is still there: %w", err)
	}
	if err := Usable(folder); err != nil {
		return err
	}
	// The place that a link leads to, because a link to nothing is in the way of a new folder.
	return os.MkdirAll(real(folder), 0o755)
}

// alive says whether somebody answers for the folder. The question is one that the kernel hands on
// each time, where it would answer others by itself for a while.
func alive(folder string) bool {
	answer := make(chan error, 1)
	go func() { var s syscall.Statfs_t; answer <- syscall.Statfs(real(folder), &s) }()
	select {
	case err := <-answer:
		return err == nil
	case <-time.After(2 * time.Second):
		// Somebody is there, and hangs.
		return true
	}
}

// Clean takes off what a service left that died. It answers no more, and hides the folder. The
// result says whether there was anything.
func Clean(folder string) (bool, error) {
	found := false
	// Each service that died may have left its own on top of the one before.
	for On(folder) == kind {
		if alive(folder) {
			return found, ErrTaken
		}
		if err := detach(folder); err != nil {
			return found, err
		}
		found = true
	}
	return found, nil
}

// real returns the path under which the system lists a folder, without any links. The folder
// itself is not opened: one that a dead service left answers nothing.
func real(folder string) string {
	folder, err := filepath.Abs(folder)
	if err != nil {
		return folder
	}
	// Links can lead to links, and in a circle.
	for range 20 {
		above, err := filepath.EvalSymlinks(filepath.Dir(folder))
		if err != nil {
			return folder
		}
		folder = filepath.Join(above, filepath.Base(folder))
		to, err := os.Readlink(folder)
		if err != nil {
			return folder
		}
		if !filepath.IsAbs(to) {
			to = filepath.Join(above, to)
		}
		folder = to
	}
	return folder
}

// Usable finds out whether a folder can be used: it is not there yet, or empty, or ours already.
func Usable(folder string) error {
	switch at := On(folder); at {
	case "":
	case kind:
		return nil
	default:
		return fmt.Errorf("%s has another drive on it (%s)", folder, at)
	}
	entries, err := os.ReadDir(folder)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	// The files in it would be hidden for as long as the drive is on.
	if len(entries) > 0 {
		return fmt.Errorf("%s: %w", folder, ErrFiles)
	}
	return nil
}

// On returns the type of what is mounted on a folder, or "" when nothing is.
func On(folder string) string {
	kind, _ := listed(folder)
	return kind
}

// listed returns what the system says about the place of a folder: the kind of what is there, and the entry it has.
func listed(folder string) (kind, entry string) {
	folder = real(folder)
	data, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return "", ""
	}
	for line := range strings.Lines(string(data)) {
		// 36 35 98:0 /root /folder rw,nosuid shared:1 - type source options
		fields := strings.Fields(line)
		at := slices.Index(fields, "-")
		if at < 6 || at+1 >= len(fields) || unescape(fields[4]) != folder {
			continue
		}
		// A later line lies on top of an earlier one.
		kind, entry = fields[at+1], fields[0]+" "+fields[2]
	}
	return kind, entry
}

// unescape reads a path of the mount table, where a space is \040.
func unescape(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// detach takes a folder of ours off the system, whatever uses it.
func detach(folder string) error {
	folder = real(folder)
	if at := On(folder); at != kind {
		return fmt.Errorf("%s is not a drive of spoondrive", folder)
	}
	if os.Geteuid() == 0 {
		return syscall.Unmount(folder, syscall.MNT_DETACH)
	}
	for _, helper := range []string{"fusermount3", "fusermount"} {
		if p, err := exec.LookPath(helper); err == nil {
			out, err := exec.Command(p, "-u", "-z", "--", folder).CombinedOutput()
			if err != nil {
				return errors.New(strings.TrimSpace(string(out)))
			}
			return nil
		}
	}
	return errors.New("fusermount3 is missing")
}

// Users returns the programs that use something in a folder: an open file, or the folder they are in.
func Users(folder string) []string {
	folder = real(folder)
	var found []string
	processes, _ := filepath.Glob("/proc/[0-9]*")
	for _, p := range processes {
		if filepath.Base(p) == strconv.Itoa(os.Getpid()) {
			continue
		}
		links, _ := filepath.Glob(p + "/fd/*")
		// Programs of other people cannot be looked into, and they cannot use the folder either.
		for _, l := range append(links, p+"/cwd", p+"/exe") {
			to, err := os.Readlink(l)
			if err != nil || to != folder && !strings.HasPrefix(to, folder+"/") {
				continue
			}
			pid, _ := strconv.Atoi(filepath.Base(p))
			found = append(found, fmt.Sprintf("%s (%d)", programOf(pid), pid))
			break
		}
	}
	return found
}

package mount

import (
	"errors"
	"fmt"
	"io"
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
)

// kind is the type under which the system lists the drive. It also tells our mounts from others.
const kind = "fuse.spoondrive"

// ErrBusy means that a program still uses the folder.
var ErrBusy = errors.New("the folder is in use")

// Mount is the folder while it is on the system.
type Mount struct {
	folder string
	tree   *tree
	server *fuse.Server
}

func atEnd(err error) bool { return errors.Is(err, io.EOF) }

// New puts the folder on the system, with nothing in it.
func New(folder string, trouble Trouble) (*Mount, error) {
	if err := Prepare(folder); err != nil {
		return nil, err
	}
	m := &Mount{folder: folder, tree: &tree{trouble: trouble, started: time.Now()}}
	second, none := known, time.Duration(0)
	o := &fs.Options{
		EntryTimeout: &second,
		AttrTimeout:  &second,
		// A file that somebody just put there would stay hidden behind the answer that it is not.
		NegativeTimeout: &none,
		UID:             uint32(os.Getuid()),
		GID:             uint32(os.Getgid()),
		MountOptions: fuse.MountOptions{
			FsName: "spoondrive",
			Name:   strings.TrimPrefix(kind, "fuse."),
			// Larger reads mean fewer ways between the kernel and here.
			MaxWrite:     1 << 20,
			MaxReadAhead: 1 << 20,
			// SharePoint has nothing of the kind, and ls asks for each file.
			DisableXAttrs: true,
		},
	}
	if os.Geteuid() == 0 {
		// root needs no helper, and a small system has none.
		o.DirectMountStrict = true
		o.DirectMountFlags = syscall.MS_RDONLY | syscall.MS_NOSUID | syscall.MS_NODEV
	} else {
		o.Options = []string{"ro"}
	}
	server, err := fs.Mount(folder, &shelf{tree: m.tree}, o)
	if err != nil {
		return nil, explain(err)
	}
	m.server = server
	return m, nil
}

// explain says what a person can do about a mount that failed.
func explain(err error) error {
	if _, missing := os.Stat("/dev/fuse"); missing != nil {
		return errors.New("this system has no /dev/fuse, which every drive like this one needs")
	}
	if _, missing := exec.LookPath("fusermount3"); missing != nil && os.Geteuid() != 0 {
		if _, missing := exec.LookPath("fusermount"); missing != nil {
			return errors.New("fusermount3 is missing. It comes with the package fuse3")
		}
	}
	return fmt.Errorf("the folder cannot be put on this system: %w", err)
}

// Folder returns where it is.
func (m *Mount) Folder() string { return m.folder }

// Set says which libraries are in the folder.
func (m *Mount) Set(all []Library) { m.tree.set(all) }

// Close takes the folder off the system. With now it also does so under programs that use it.
func (m *Mount) Close(now bool) error {
	if now {
		// The folder goes at once, and what programs have open fails when the service ends.
		return detach(m.folder)
	}
	if err := m.server.Unmount(); err != nil {
		return ErrBusy
	}
	return nil
}

// Wait returns when the folder is off the system, whoever took it off.
func (m *Mount) Wait() { m.server.Wait() }

// Prepare makes sure that the folder is there and can be used.
func Prepare(folder string) error {
	if On(folder) == kind {
		// What is left of a service that died answers no more, and hides the folder.
		if err := detach(folder); err != nil {
			return fmt.Errorf("the folder of the last run is still there: %w", err)
		}
	}
	if err := Usable(folder); err != nil {
		return err
	}
	return os.MkdirAll(folder, 0o755)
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
		return fmt.Errorf("%s has files in it", folder)
	}
	return nil
}

// On returns the type of what is mounted on a folder, or "" when nothing is.
func On(folder string) (kind string) {
	folder, err := filepath.Abs(folder)
	if err != nil {
		return ""
	}
	data, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return ""
	}
	for line := range strings.Lines(string(data)) {
		// 36 35 98:0 /root /folder rw,nosuid shared:1 - type source options
		fields := strings.Fields(line)
		at := slices.Index(fields, "-")
		if at < 6 || at+1 >= len(fields) || unescape(fields[4]) != folder {
			continue
		}
		// A later line lies on top of an earlier one.
		kind = fields[at+1]
	}
	return kind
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

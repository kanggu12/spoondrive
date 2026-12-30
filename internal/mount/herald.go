//go:build !windows

package mount

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
	"golang.org/x/sys/unix"

	"github.com/kanggu12/spoondrive/internal/drive"
)

// Linux tells the programs that have a folder on the screen what somebody on this computer does in it. A drive has no way to have it tell
// them what somebody else does on the server. So a small process, the herald, does each of these things once more here: it makes the file
// that came, and deletes the one that is gone. The kernel asks this drive to do that, the drive knows who asks, does nothing and says that
// it is done, and the kernel tells everybody. Nothing of this reaches SharePoint.
//
// That the herald deletes nothing in earnest has three reasons, and each is enough:
//   - What it asks for is answered in heralded.go and went.go, and no path leads from there to the drive.
//   - It is told one thing at a time, and all else that comes from it is refused.
//   - Nothing is told before a question has shown that the drive knows it when it asks.
//
// And should one of them outlive its drive, the next drive knows it by its name.
//
// It is a process of its own because the system cannot end one that waits for its own drive.

// deed is what the herald does with a name in a folder.
type deed int

const (
	// meets only looks, so that the drive can see who the herald is.
	meets deed = iota
	came
	gone
	// changed is for a file that somebody else saved, and touched for one that only has another time.
	changed
	touched
	// went is for a folder that somebody else has moved.
	went
)

// order is what the herald is told, and reply is what it says then.
type order struct {
	Deed   deed
	Folder bool
	// In is the folder, and Name what is in it.
	In, Name string
	// To is the folder that it is in now, and As the name that it has there.
	To, As string `json:",omitempty"`
	// Major and Minor are the number of the drive. Under a folder that was taken off the system there is a real one.
	Major, Minor uint32
}

type reply struct {
	// Thread is the one that does it all, as the kernel tells it to the drive.
	Thread int
	Error  int
}

// ourName is what the kernel calls the thread. It keeps 15 letters.
const ourName = "spoondrive-news"

// Herald is the process. It ends when the drive does, or has nothing more to say.
func Herald(in io.Reader, out io.Writer) error {
	// The drive knows it by the number of this thread.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := os.WriteFile("/proc/thread-self/comm", []byte(ourName), 0); err != nil {
		return err
	}
	orders, replies := json.NewDecoder(in), json.NewEncoder(out)
	if err := replies.Encode(reply{Thread: unix.Gettid()}); err != nil {
		return err
	}
	for {
		var o order
		if err := orders.Decode(&o); errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return err
		}
		var number syscall.Errno
		if err := o.do(); err != nil && !errors.As(err, &number) {
			number = syscall.EIO
		}
		if err := replies.Encode(reply{Error: int(number)}); err != nil {
			return err
		}
	}
}

// do does what the order says.
func (o order) do() error {
	in, err := unix.Open(o.In, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(in)
	var is unix.Stat_t
	if err := unix.Fstat(in, &is); err != nil {
		return err
	}
	if unix.Major(is.Dev) != o.Major || unix.Minor(is.Dev) != o.Minor {
		return syscall.ENODEV
	}
	switch o.Deed {
	case meets:
		return unix.Faccessat(in, ".", unix.R_OK, 0)
	case came:
		if o.Folder {
			return unix.Mkdirat(in, o.Name, 0o755)
		}
		return unix.Mknodat(in, o.Name, unix.S_IFREG|0o644, 0)
	case gone:
		return unix.Unlinkat(in, o.Name, either(o.Folder, unix.AT_REMOVEDIR, 0))
	case went:
		to, err := unix.Open(o.To, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
		if err != nil {
			return err
		}
		defer unix.Close(to)
		// When somebody has found it under its new name already, all of it is known there, and nothing is to take its place.
		return unix.Renameat2(in, o.Name, to, o.As, unix.RENAME_NOREPLACE)
	case touched:
		// With both times the kernel says that something about the file is another, and with one that its content is.
		return unix.UtimesNanoAt(in, o.Name, []unix.Timespec{{Nsec: unix.UTIME_NOW}, {Nsec: unix.UTIME_NOW}}, unix.AT_SYMLINK_NOFOLLOW)
	case changed:
		if err := unix.UtimesNanoAt(in, o.Name, []unix.Timespec{{Nsec: unix.UTIME_OMIT}, {Nsec: unix.UTIME_NOW}}, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			return err
		}
		// Many wait until whoever writes a file closes it.
		f, err := unix.Openat(in, o.Name, unix.O_WRONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			return err
		}
		return unix.Close(f)
	}
	return syscall.EINVAL
}

func either(is bool, one, other int) int {
	if is {
		return one
	}
	return other
}

// quick is how long the herald may take for one thing. It answers in much less, and waits only where a program holds the folder.
const quick = 10 * time.Second

// idle is after how long without news it ends.
const idle = time.Minute

// itself is the process: this program, also after another version of it was installed.
func itself() *exec.Cmd { return exec.Command("/proc/self/exe", "herald") }

// herald is what the drive has of it.
type herald struct {
	// folder is the one of the whole drive.
	folder string

	// thread is the number of the herald while there is one, and also while one that was told to end has not done so.
	thread atomic.Int64
	// errand is what it was told last, until it says that this is done.
	errand atomic.Pointer[errand]
	// met is whether the drive has seen it ask for something.
	met atomic.Bool

	// mu is held while it does something. The fields below are guarded by it.
	mu    sync.Mutex
	runs  *running
	major uint32
	minor uint32
	// never is set when it is of no use here.
	never bool
	// waits and is are something else than quick and itself only in tests.
	waits time.Duration
	is    func() *exec.Cmd
	// ended is whether the drive goes. It has no lock.
	ended atomic.Bool
}

// errand is something that the herald was told to do.
type errand struct {
	order
	// in is the folder as the kernel knows it.
	in *fs.Inode
	// was is the entry of something that is gone.
	was drive.Entry
}

// running is one process.
type running struct {
	c *exec.Cmd
	// thread is its number, once it has said that.
	thread  int64
	orders  io.WriteCloser
	replies chan reply
	rest    *time.Timer
}

// errLeaving means that the process before this one still ends.
var errLeaving = errors.New("the herald before still ends")

// tell has the herald do one thing, and waits for that. It is never called while the kernel waits for an answer of the drive.
func (h *herald) tell(e errand) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.start(); err != nil {
		return err
	}
	e.Major, e.Minor = h.major, h.minor
	return h.order(e)
}

// order tells it one thing. mu is held.
func (h *herald) order(e errand) error {
	r := h.runs
	h.errand.Store(&e)
	defer h.errand.Store(nil)
	data, err := json.Marshal(e.order)
	if err == nil {
		_, err = r.orders.Write(append(data, '\n'))
	}
	if err != nil {
		h.stop()
		return err
	}
	late := time.NewTimer(cmp.Or(h.waits, quick))
	defer late.Stop()
	select {
	case got, is := <-r.replies:
		if !is {
			h.stop()
			return io.ErrUnexpectedEOF
		}
		r.rest.Reset(idle)
		if got.Error != 0 {
			return syscall.Errno(got.Error)
		}
		return nil
	case <-late.C:
		// It can hang behind a program that waits for the server with the folder in its hands.
		h.stop()
		return os.ErrDeadlineExceeded
	}
}

// start starts the process unless it runs already. mu is held.
func (h *herald) start() error {
	switch {
	case h.never || h.ended.Load():
		return os.ErrClosed
	case h.runs != nil:
		return nil
	case h.thread.Load() != 0:
		// It may hang in the kernel with something that it was told, and must be known for what it is until it is gone.
		return errLeaving
	}
	var is bool
	if h.major, h.minor, is = number(h.folder); !is {
		return os.ErrNotExist
	}
	c := itself()
	if h.is != nil {
		c = h.is()
	}
	// Of the drive it needs only the way to its folder. Ctrl-C is not for it.
	c.Dir, c.SysProcAttr = "/", &syscall.SysProcAttr{Setpgid: true}
	orders, err := c.StdinPipe()
	if err != nil {
		return err
	}
	answers, err := c.StdoutPipe()
	if err != nil {
		return err
	}
	if err := c.Start(); err != nil {
		return err
	}
	r := &running{c: c, orders: orders, replies: make(chan reply, 1)}
	r.rest = time.AfterFunc(idle, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.runs == r {
			h.stop()
		}
	})
	go func() {
		for d := json.NewDecoder(answers); ; {
			var one reply
			if d.Decode(&one) != nil {
				break
			}
			r.replies <- one
		}
		close(r.replies)
		// It has ended by itself, or somebody did that. Another program can get its number.
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.runs == r {
			h.stop()
		}
	}()
	h.runs = r
	late := time.NewTimer(cmp.Or(h.waits, quick))
	defer late.Stop()
	select {
	case hello, is := <-r.replies:
		if !is || hello.Thread == 0 {
			h.stop()
			return io.ErrUnexpectedEOF
		}
		h.met.Store(false)
		r.thread = int64(hello.Thread)
		h.thread.Store(r.thread)
	case <-late.C:
		h.stop()
		return os.ErrDeadlineExceeded
	}
	err = h.order(errand{order: order{Deed: meets, In: h.folder, Major: h.major, Minor: h.minor}})
	if err == nil && !h.met.Load() {
		// The kernel counts processes in another way here, and the drive would not know it.
		h.never = true
		h.stop()
		return os.ErrClosed
	}
	return err
}

// stop ends the process. What it still asks for is refused. mu is held.
func (h *herald) stop() {
	r := h.runs
	if r == nil {
		return
	}
	h.runs = nil
	r.rest.Stop()
	r.orders.Close()
	_ = r.c.Process.Kill()
	go func() {
		// The channel ends with the output, and that before anybody waits for the process.
		for range r.replies {
		}
		_ = r.c.Wait()
		// All that it asked for has an answer, and its number can be that of another program from here on. One that never said its number was
		// never known, and there can be another herald by now.
		h.thread.CompareAndSwap(r.thread, 0)
	}()
}

// end is for a drive that goes, and with false for one that stays after all. The folder is in nobody's hands after it, or nearly always: a
// program can keep the herald waiting, and that one uses the folder itself.
func (h *herald) end(ended bool) {
	h.ended.Store(ended)
	for until := time.Now().Add(time.Second); time.Now().Before(until); time.Sleep(5 * time.Millisecond) {
		if h.mu.TryLock() {
			defer h.mu.Unlock()
			h.stop()
			return
		}
	}
}

// asks says whether the herald asks for something, and if so what it was told to do.
func (h *herald) asks(ctx context.Context) (*errand, bool) {
	thread := h.thread.Load()
	if thread == 0 {
		return nil, false
	}
	c, known := fuse.FromContext(ctx)
	if !known || int64(c.Pid) != thread {
		return nil, false
	}
	h.met.Store(true)
	return h.errand.Load(), true
}

// changes is asks for what would change something. A herald of a drive before this one is one too, and has no errand here.
func (h *herald) changes(ctx context.Context) (*errand, bool) {
	if e, is := h.asks(ctx); is {
		return e, true
	}
	return nil, ours(ctx)
}

// ours says whether a program is a herald, of this drive or of one before it. No program of anybody else has that name.
func ours(ctx context.Context) bool {
	c, known := fuse.FromContext(ctx)
	return known && c.Pid != 0 && programOf(int(c.Pid)) == ourName
}

// isNumber says whether an error is only the word of the kernel about one name, or none at all. One inside of another error is about the
// herald itself, as when it cannot be started.
func isNumber(err error) bool {
	_, is := err.(syscall.Errno)
	return err == nil || is
}

// about says whether an errand is about a name in a folder.
func (e *errand) about(in *fs.Inode, name string, deeds ...deed) bool {
	return e != nil && e.in == in && e.Name == name && slices.Contains(deeds, e.Deed)
}

// number returns the number of the drive that is mounted on a folder. To ask for the folder itself would be to ask ourselves.
func number(folder string) (major, minor uint32, is bool) {
	data, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return 0, 0, false
	}
	for line := range strings.Lines(string(data)) {
		fields := strings.Fields(line)
		if len(fields) < 5 || unescape(fields[4]) != folder {
			continue
		}
		one, other, _ := strings.Cut(fields[2], ":")
		a, wrong := strconv.ParseUint(one, 10, 32)
		b, err := strconv.ParseUint(other, 10, 32)
		// A later line lies on top of an earlier one.
		major, minor, is = uint32(a), uint32(b), wrong == nil && err == nil
	}
	return major, minor, is
}

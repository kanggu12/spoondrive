//go:build !windows

package system

import (
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// Lock waits for the lock on an open file. It goes with the file, however the process ends.
func Lock(f *os.File) error { return syscall.Flock(int(f.Fd()), syscall.LOCK_EX) }

// TryLock takes the lock on an open file, or returns ErrLocked. A shared one keeps out only those that are not.
func TryLock(f *os.File, shared bool) error {
	how := syscall.LOCK_EX
	if shared {
		how = syscall.LOCK_SH
	}
	for {
		switch err := syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB); {
		case errors.Is(err, syscall.EWOULDBLOCK):
			return ErrLocked
		case !errors.Is(err, syscall.EINTR):
			return err
		}
	}
}

// Replace puts a file in the place of another one, in one step.
func Replace(from, to string) error { return os.Rename(from, to) }

// Settle returns when a power cut does not take back any more that a file got its name.
func Settle(path string) error {
	folder, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer folder.Close()
	if err := folder.Sync(); err != nil && !errors.Is(err, syscall.EINVAL) && !errors.Is(err, syscall.ENOTSUP) {
		return err
	}
	// Some file systems in a network have no such thing for a folder.
	return nil
}

// Stood says for how long the clock that programs measure time with has stood still since the computer started, because it slept.
func Stood() time.Duration {
	var all, awake unix.Timespec
	if unix.ClockGettime(unix.CLOCK_BOOTTIME, &all) != nil || unix.ClockGettime(unix.CLOCK_MONOTONIC, &awake) != nil {
		return 0
	}
	return time.Duration(all.Nano() - awake.Nano())
}

// Apart keeps the Ctrl-C of a terminal from a program that is about to start.
func Apart(c *exec.Cmd) { c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

// Outlive has a program that is about to start go on when the terminal is closed.
func Outlive(c *exec.Cmd) {
	c.Dir = "/"
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

// Stop asks a program to end.
func Stop(p *os.Process) { _ = p.Signal(syscall.SIGTERM) }

// Interrupt asks a program to end as Ctrl-C does.
func Interrupt(p *os.Process) { _ = p.Signal(syscall.SIGINT) }

// Kill ends a process and waits until it is gone.
func Kill(pid int) error {
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return err
	}
	for end := time.Now().Add(5 * time.Second); syscall.Kill(pid, 0) == nil && time.Now().Before(end); {
		time.Sleep(20 * time.Millisecond)
	}
	return nil
}

// Ended waits until a process is gone, which need not be a child of this one, and says whether it is.
func Ended(p *os.Process, within time.Duration) bool {
	for end := time.Now().Add(within); p.Signal(syscall.Signal(0)) == nil && !dead(p.Pid); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			return false
		}
	}
	return true
}

// Runs says whether there is a process with this number, whoever it belongs to.
func Runs(pid int) bool { return !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) }

// Began tells a process from all others that ever had its number, on this computer. It is "" when there is none, or when nobody may know.
func Began(pid int) string {
	about, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return ""
	}
	// The name can have anything in it. After it come the state and 18 other fields, and then the time since the computer started.
	fields := strings.Fields(string(about[strings.LastIndexByte(string(about), ')')+1:]))
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil || len(fields) < 20 || fields[0] == "Z" {
		// One that has ended is there until its parent asks how.
		return ""
	}
	return strings.TrimSpace(string(boot)) + "/" + fields[19]
}

// dead says whether a process has ended and only waits until its parent asks how. Some never do, such as the first one
// of a container.
func dead(pid int) bool {
	about, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	// The state comes after the name, which can have anything in it, a bracket too.
	_, state, found := strings.Cut(string(about[strings.LastIndexByte(string(about), ')')+1:]), " ")
	return err == nil && found && strings.HasPrefix(state, "Z")
}

// Peer returns the number of the process at the other end of a socket. The system knows it, also when that process
// does nothing any more. It is 0 for one that cannot be seen from here, such as one in a container.
func Peer(c *net.UnixConn) (int, error) {
	raw, err := c.SyscallConn()
	if err != nil {
		return 0, err
	}
	var who *unix.Ucred
	var asked error
	if err := raw.Control(func(fd uintptr) { who, asked = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED) }); err != nil {
		return 0, err
	}
	if asked != nil {
		return 0, asked
	}
	return int(who.Pid), nil
}

// Nobody says whether an error of a connection means that nobody listens there.
func Nobody(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.EINVAL)
}

// Left says whether an error of a connection means that the other end went away.
func Left(err error) bool { return errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE) }

// Full says whether a file could not be written because there is no room.
func Full(err error) bool { return errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT) }

// Unnamed returns a file that goes when nobody has it open any more.
func Unnamed() (*os.File, error) {
	f, err := os.CreateTemp("", "spoondrive")
	if err == nil {
		os.Remove(f.Name())
	}
	return f, err
}

// Remove deletes a file.
func Remove(path string) error { return os.Remove(path) }

// ReadFile reads a file. Here it is the old one or the new one while somebody puts something else in its place.
func ReadFile(path string) ([]byte, error) { return os.ReadFile(path) }

// Locks says that this system has nothing to lock files with that is there on every computer, also on one without a screen. The
// permissions of a file keep other people out.
const Locks = false

var errNoLock = errors.New("only Windows can do this")

// Lockup is for Windows.
func Lockup([]byte) ([]byte, error) { return nil, errNoLock }

// Unlock is for Windows. A file from there is of no use here.
func Unlock([]byte) ([]byte, error) { return nil, errNoLock }

// Busy says whether a file was refused because somebody has it at this moment. Only Windows does that.
func Busy(error) bool { return false }

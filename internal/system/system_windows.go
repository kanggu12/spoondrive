package system

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// far is where in a file the lock is, in units of 4 GB. Windows lets nobody read what is locked, and what the file has
// to say is at its beginning.
const far = 1

func lock(f *os.File, how uint32) error {
	return windows.LockFileEx(windows.Handle(f.Fd()), how, 0, 1, 0, &windows.Overlapped{OffsetHigh: far})
}

// Lock waits for the lock on an open file. It goes with the file, however the process ends.
func Lock(f *os.File) error { return lock(f, windows.LOCKFILE_EXCLUSIVE_LOCK) }

// TryLock takes the lock on an open file, or returns ErrLocked. A shared one keeps out only those that are not.
func TryLock(f *os.File, shared bool) error {
	how := uint32(windows.LOCKFILE_FAIL_IMMEDIATELY)
	if !shared {
		how |= windows.LOCKFILE_EXCLUSIVE_LOCK
	}
	err := lock(f, how)
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) || errors.Is(err, windows.ERROR_IO_PENDING) {
		return ErrLocked
	}
	return err
}

// Replace puts a file in the place of another one, in one step. Windows refuses that while somebody reads the old one,
// and that never takes long.
func Replace(from, to string) error { return patient(func() error { return os.Rename(from, to) }) }

// Settle returns when a power cut does not take back any more that a file got its name. Windows writes that down together with
// what is in the file.
func Settle(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

// Unnamed returns a file that goes when nobody has it open any more.
func Unnamed() (*os.File, error) {
	at := filepath.Join(os.TempDir(), "spoondrive-"+strconv.Itoa(os.Getpid())+"-"+strconv.FormatInt(time.Now().UnixNano(), 36))
	name, err := windows.UTF16PtrFromString(at)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.CREATE_NEW, windows.FILE_ATTRIBUTE_TEMPORARY|windows.FILE_FLAG_DELETE_ON_CLOSE, 0)
	if err != nil {
		return nil, &os.PathError{Op: "create", Path: at, Err: err}
	}
	return os.NewFile(uintptr(h), at), nil
}

// Remove deletes a file, also one that somebody reads at this moment.
func Remove(path string) error { return patient(func() error { return os.Remove(path) }) }

// ReadFile reads a file that another program, or another part of this one, can be putting something new in the place of at this moment.
// Windows refuses it then, and that means nothing.
func ReadFile(path string) (data []byte, err error) {
	err = patient(func() (err error) { data, err = os.ReadFile(path); return err })
	return data, err
}

func patient(do func() error) error {
	for until := time.Now().Add(2 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		err := do()
		if !Busy(err) || time.Now().After(until) {
			return err
		}
	}
}

// Busy says whether a file was refused because another program, or another part of this one, has it at this moment.
func Busy(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_SHARING_VIOLATION)
}

// Locks says that this system can lock what is in a file, so that it is of no use on another computer or to another person.
const Locks = true

// Lockup locks data with a key that Windows keeps for the person who runs this, on this computer.
func Lockup(data []byte) ([]byte, error) {
	return cipher(data, func(in, out *windows.DataBlob) error {
		return windows.CryptProtectData(in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, out)
	})
}

// Unlock returns what Lockup was given. It fails for anybody else, on another computer, and after an administrator has given the
// person a new password.
func Unlock(data []byte) ([]byte, error) {
	return cipher(data, func(in, out *windows.DataBlob) error {
		return windows.CryptUnprotectData(in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, out)
	})
}

// cipher hands data to a function of Windows, and copies what comes out of it.
func cipher(data []byte, with func(in, out *windows.DataBlob) error) ([]byte, error) {
	if len(data) == 0 {
		return nil, errors.New("there is nothing in it")
	}
	in, out := windows.DataBlob{Size: uint32(len(data)), Data: &data[0]}, windows.DataBlob{}
	if err := with(&in, &out); err != nil {
		return nil, err
	}
	// Windows has made room for it, and wants that back.
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	return bytes.Clone(unsafe.Slice(out.Data, out.Size)), nil
}

// Stood says for how long the clock that programs measure time with has stood still. The one of Windows goes on while the computer sleeps.
func Stood() time.Duration { return 0 }

// Apart keeps the Ctrl-C of a terminal from a program that is about to start, and gives it no window of a terminal.
func Apart(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NO_WINDOW}
}

// Elevated says whether this runs with the rights of an administrator while the desktop of the same person does not. The
// two do not see the drives of each other.
func Elevated() bool {
	// TokenElevationTypeFull. Somebody who has those rights everywhere, or nowhere, has another type.
	const full = 2
	var kind, n uint32
	err := windows.GetTokenInformation(windows.GetCurrentProcessToken(), windows.TokenElevationType, (*byte)(unsafe.Pointer(&kind)), 4, &n)
	return err == nil && kind == full
}

// Outlive has a program that is about to start go on when the terminal is closed.
func Outlive(c *exec.Cmd) {
	Apart(c)
	// The folder that a program is in can be neither deleted nor renamed, and a stick with it not taken out.
	if dir, err := windows.GetSystemDirectory(); err == nil {
		c.Dir = dir
	}
	c.SysProcAttr.CreationFlags |= Free()
}

// Free is the flag that has a program go on when some terminals close, or 0. They, and the server for SSH, put all they
// start into a job, which ends as a whole.
func Free() uint32 {
	var job windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	err := windows.QueryInformationJobObject(0, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&job)), uint32(unsafe.Sizeof(job)), nil)
	if err == nil && job.BasicLimitInformation.LimitFlags&windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK != 0 {
		return windows.CREATE_BREAKAWAY_FROM_JOB
	}
	return 0
}

// Stop ends a program. Windows has no way to ask one without a window.
func Stop(p *os.Process) { _ = p.Kill() }

// Interrupt does nothing. A program that has to end in order sees the end of its input.
func Interrupt(*os.Process) {}

// Kill ends a process and waits until it is gone.
func Kill(pid int) error {
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, uint32(pid))
	if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
		// There is none of this number any more.
		return nil
	}
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	// One that is ending already refuses.
	if err := windows.TerminateProcess(h, 1); err != nil && !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return err
	}
	switch what, err := windows.WaitForSingleObject(h, 5000); {
	case err != nil:
		return err
	case what != windows.WAIT_OBJECT_0:
		return fmt.Errorf("the process %d does not end", pid)
	}
	return nil
}

// Runs says whether there is a process with this number, whoever it belongs to.
func Runs(pid int) bool {
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return !errors.Is(err, windows.ERROR_INVALID_PARAMETER)
	}
	defer windows.CloseHandle(h)
	what, err := windows.WaitForSingleObject(h, 0)
	return err != nil || what != windows.WAIT_OBJECT_0
}

// Began tells a process from all others that ever had its number, on this computer. It is "" when there is none, or when nobody may know.
func Began(pid int) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	// One that has ended is there as long as somebody has a handle of it.
	if what, err := windows.WaitForSingleObject(h, 0); err != nil || what == windows.WAIT_OBJECT_0 {
		return ""
	}
	var began, ended, kernel, user windows.Filetime
	if windows.GetProcessTimes(h, &began, &ended, &kernel, &user) != nil {
		return ""
	}
	return strconv.FormatInt(began.Nanoseconds(), 10)
}

// Ended waits until a process is gone, which need not be a child of this one, and says whether it is.
func Ended(p *os.Process, within time.Duration) bool {
	over := make(chan struct{})
	go func() {
		_, _ = p.Wait()
		close(over)
	}()
	select {
	case <-over:
		return true
	case <-time.After(within):
		return false
	}
}

// peerPID is SIO_AF_UNIX_GETPEERPID.
const peerPID = 0x58000100

// Peer returns the number of the process at the other end of a socket. The system knows it, also when that process
// does nothing any more.
func Peer(c *net.UnixConn) (int, error) {
	raw, err := c.SyscallConn()
	if err != nil {
		return 0, err
	}
	var pid, n uint32
	var asked error
	if err := raw.Control(func(fd uintptr) {
		asked = windows.WSAIoctl(windows.Handle(fd), peerPID, nil, 0, (*byte)(unsafe.Pointer(&pid)), 4, &n, nil, 0)
	}); err != nil {
		return 0, err
	}
	return int(pid), asked
}

// Nobody says whether an error of a connection means that nobody listens there. Without the folder of the socket, as before the
// first sign-in and after a reset, Windows speaks of a network that is down.
func Nobody(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, windows.WSAECONNREFUSED) || errors.Is(err, windows.WSAEINVAL) ||
		errors.Is(err, windows.WSAENETUNREACH) || errors.Is(err, windows.WSAENETDOWN)
}

// Left says whether an error of a connection means that the other end went away.
func Left(err error) bool {
	return errors.Is(err, windows.WSAECONNRESET) || errors.Is(err, windows.WSAECONNABORTED)
}

// Full says whether a file could not be written because there is no room.
func Full(err error) bool {
	return errors.Is(err, windows.ERROR_DISK_FULL) || errors.Is(err, windows.ERROR_HANDLE_DISK_FULL) || errors.Is(err, windows.ERROR_DISK_QUOTA_EXCEEDED)
}

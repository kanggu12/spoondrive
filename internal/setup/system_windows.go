package setup

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/kanggu12/spoondrive/internal/version"
)

// entry is where "Installed apps" looks for the programs of one person.
const entry = `Software\Microsoft\Windows\CurrentVersion\Uninstall\spoondrive`

// processor says what the computer is, and not what this file was built for: Windows on ARM runs both.
func processor() (string, error) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`, registry.QUERY_VALUE)
	if err != nil {
		return "", err
	}
	defer k.Close()
	name, _, err := k.GetStringValue("PROCESSOR_ARCHITECTURE")
	if err != nil {
		return "", err
	}
	kind := map[string]string{"AMD64": "x64", "ARM64": "arm64"}[strings.ToUpper(name)]
	if kind == "" {
		return "", fmt.Errorf("there is no release for a computer with %s", name)
	}
	return kind, nil
}

// asSystem says whether this runs as Windows itself, as with some tools that install programs. Nobody would find the program.
func asSystem() bool {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	return err == nil && u.User.Sid.IsWellKnown(windows.WinLocalSystemSid)
}

// first returns an error while another setup file installs something for this person. free lets the next one go on.
func first() (free func(), err error) {
	h, err := windows.CreateMutex(nil, false, text(`Local\spoondrive-setup`))
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		_ = windows.CloseHandle(h)
		return nil, errors.New("another window is installing spoondrive at this moment")
	}
	if err != nil {
		return nil, err
	}
	return func() { _ = windows.CloseHandle(h) }, nil
}

// installed returns the folder and the version of the program that this person has, or nothing.
func installed() (folder, version string) {
	k, err := registry.OpenKey(registry.CURRENT_USER, entry, registry.QUERY_VALUE)
	if err != nil {
		return "", ""
	}
	defer k.Close()
	folder, _, _ = k.GetStringValue("InstallLocation")
	version, _, _ = k.GetStringValue("DisplayVersion")
	if _, err := os.Stat(filepath.Join(folder, programs[0])); folder == "" || err != nil {
		return "", ""
	}
	return folder, version
}

// driven says whether WinFsp is there. One before 2.0 that another program has brought counts as none: the old ones let a file
// look deleted that is still there.
func driven(kind string) bool {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\WinFsp`, registry.QUERY_VALUE|registry.WOW64_32KEY)
	if err != nil {
		return false
	}
	defer k.Close()
	dir, _, err := k.GetStringValue("InstallDir")
	if err != nil {
		return false
	}
	return major(filepath.Join(dir, "bin", "winfsp-"+map[string]string{"x64": "x64", "arm64": "a64"}[kind]+".dll")) >= 2
}

// major is the first number of the version of a program, or 0.
func major(file string) uint32 {
	size, err := windows.GetFileVersionInfoSize(file, nil)
	if err != nil || size == 0 {
		return 0
	}
	block := make([]byte, size)
	if windows.GetFileVersionInfo(file, 0, size, unsafe.Pointer(&block[0])) != nil {
		return 0
	}
	var info *windows.VS_FIXEDFILEINFO
	var n uint32
	if windows.VerQueryValue(unsafe.Pointer(&block[0]), `\`, unsafe.Pointer(&info), &n) != nil || info == nil {
		return 0
	}
	return info.FileVersionMS >> 16
}

// hold opens a file so that nobody can write to it or put another one in its place, and looks that it is still what it was.
func hold(name string, data []byte) (*os.File, error) {
	at, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(at, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(h), name)
	if has, err := io.ReadAll(f); err != nil || !bytes.Equal(has, data) {
		f.Close()
		return nil, fmt.Errorf("another program changed %s", name)
	}
	return f, nil
}

var (
	shell32       = windows.NewLazySystemDLL("shell32.dll")
	shellExecute  = shell32.NewProc("ShellExecuteExW")
	ole32         = windows.NewLazySystemDLL("ole32.dll")
	createObject  = ole32.NewProc("CoCreateInstance")
	user32        = windows.NewLazySystemDLL("user32.dll")
	sendToWindows = user32.NewProc("SendMessageTimeoutW")
)

// shellExecuteInfo is SHELLEXECUTEINFOW.
type shellExecuteInfo struct {
	size, mask            uint32
	window                uintptr
	verb, file, args, dir *uint16
	show                  int32
	app, list             uintptr
	class                 *uint16
	key                   uintptr
	hotkey                uint32
	icon                  uintptr
	process               windows.Handle
}

// elevate runs a program of Windows as an administrator, for which Windows asks, and waits until it has ended.
func elevate(name, args string) error {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	const (
		keepProcess = 0x40  // SEE_MASK_NOCLOSEPROCESS
		here        = 0x100 // SEE_MASK_NOASYNC
	)
	info := shellExecuteInfo{mask: keepProcess | here, verb: text("runas"), file: text(filepath.Join(system, name)), args: text(args), dir: text(system)}
	info.size = uint32(unsafe.Sizeof(info))
	if ok, _, err := shellExecute.Call(uintptr(unsafe.Pointer(&info))); ok == 0 {
		if errors.Is(err, windows.ERROR_CANCELLED) {
			return errors.New("the installation of WinFsp was not allowed")
		}
		return fmt.Errorf("the installation of WinFsp does not start: %w", err)
	}
	defer windows.CloseHandle(info.process)
	if _, err := windows.WaitForSingleObject(info.process, windows.INFINITE); err != nil {
		return err
	}
	var code uint32
	if err := windows.GetExitCodeProcess(info.process, &code); err != nil {
		return err
	}
	switch err := windows.Errno(code); err {
	case 0, windows.ERROR_SUCCESS_REBOOT_REQUIRED:
		return nil
	case windows.ERROR_INSTALL_ALREADY_RUNNING:
		return errors.New("another installation is running at this moment")
	default:
		return fmt.Errorf("the installation of WinFsp failed with %d", code)
	}
}

// text is a string as Windows takes it. None of them has a zero in it.
func text(s string) *uint16 { p, _ := windows.UTF16PtrFromString(s); return p }

// register tells Windows about the program: the variable Path, "Installed apps" and the Start menu.
func register(folder string) error {
	if err := errors.Join(onPath(folder), list(folder)); err != nil {
		return err
	}
	// The drive works without, where the policy of a company is in the way.
	_ = shortcut(filepath.Join(folder, programs[0]))
	return nil
}

// onPath adds the folder to the variable Path of this person.
func onPath(folder string) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, "Environment", registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	// As it is written there: %USERPROFILE% and its like have to stay.
	was, _, err := k.GetStringValue("Path")
	if err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	now := joined(was, folder)
	if now == was {
		return nil
	}
	if err := k.SetExpandStringValue("Path", now); err != nil {
		return err
	}
	// Tell the programs that run. A new terminal gets the variable from one of them.
	const everybody, changed, unlessHung = 0xffff, 0x1a, 2
	_, _, _ = sendToWindows.Call(everybody, changed, 0, uintptr(unsafe.Pointer(text("Environment"))), unlessHung, 1000, 0)
	return nil
}

// list writes the entry in "Installed apps".
func list(folder string) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, entry, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	shell := filepath.Join(os.Getenv("windir"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	remove := strings.ReplaceAll(filepath.Join(folder, uninstaller), "'", "''")
	for _, e := range [][2]string{
		{"DisplayName", "spoondrive"}, {"DisplayVersion", version.Version}, {"DisplayIcon", filepath.Join(folder, programs[0])},
		{"Publisher", "J.-G. Kang"}, {"InstallLocation", folder}, {"URLInfoAbout", "https://github.com/kanggu12/spoondrive"},
		{"UninstallString", `"` + shell + `" -NoProfile -Command "Invoke-Expression (Get-Content -Raw -LiteralPath '` + remove + `')"`},
	} {
		if err := k.SetStringValue(e[0], e[1]); err != nil {
			return err
		}
	}
	size := int64(0)
	all, _ := os.ReadDir(folder)
	for _, f := range all {
		if st, err := f.Info(); err == nil && st.Mode().IsRegular() {
			size += st.Size()
		}
	}
	return errors.Join(k.SetDWordValue("NoModify", 1), k.SetDWordValue("NoRepair", 1), k.SetDWordValue("EstimatedSize", uint32((size+512)/1024)))
}

// The parts of Windows that write a shortcut. Each is a list of functions, and these are their places in it.
var (
	classShellLink = windows.GUID{Data1: 0x00021401, Data4: [8]byte{0xc0, 6: 0, 7: 0x46}}
	asShellLink    = windows.GUID{Data1: 0x000214f9, Data4: [8]byte{0xc0, 6: 0, 7: 0x46}}
	asPersistFile  = windows.GUID{Data1: 0x0000010b, Data4: [8]byte{0xc0, 6: 0, 7: 0x46}}
)

const (
	askFor         = 0 // IUnknown
	release        = 2
	saveTo         = 6 // IPersistFile
	setDescription = 7 // IShellLinkW
	setWorkingDir  = 9
	setPath        = 20
)

// object is one of them.
type object struct{ functions *[21]uintptr }

// What the arguments point to stays where it is until the function has returned.
//
//go:uintptrescapes
func (o *object) call(which int, args ...uintptr) error {
	result, _, _ := syscall.SyscallN(o.functions[which], append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)...)
	if int32(result) < 0 {
		return windows.Errno(result)
	}
	return nil
}

// shortcut puts the program into the Start menu.
func shortcut(exe string) error {
	// All of this belongs to one thread.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil && !errors.Is(err, windows.Errno(1)) {
		return err
	}
	defer windows.CoUninitialize()
	menu, err := windows.KnownFolderPath(windows.FOLDERID_Programs, 0)
	if err != nil {
		return err
	}
	var link, file *object
	const inThisProcess = 1
	if result, _, _ := createObject.Call(uintptr(unsafe.Pointer(&classShellLink)), 0, inThisProcess, uintptr(unsafe.Pointer(&asShellLink)), uintptr(unsafe.Pointer(&link))); int32(result) < 0 {
		return windows.Errno(result)
	}
	defer link.call(release)
	if err := errors.Join(
		link.call(setPath, uintptr(unsafe.Pointer(text(exe)))),
		link.call(setWorkingDir, uintptr(unsafe.Pointer(text(os.Getenv("USERPROFILE"))))),
		link.call(setDescription, uintptr(unsafe.Pointer(text("SharePoint as a drive")))),
		link.call(askFor, uintptr(unsafe.Pointer(&asPersistFile)), uintptr(unsafe.Pointer(&file)))); err != nil {
		return err
	}
	defer file.call(release)
	return file.call(saveTo, uintptr(unsafe.Pointer(text(filepath.Join(menu, "spoondrive.lnk")))), 1)
}

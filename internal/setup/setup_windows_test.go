package setup

import (
	"errors"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/kanggu12/spoondrive/internal/fakepoint"
)

var (
	kernel32      = windows.NewLazySystemDLL("kernel32.dll")
	attachConsole = kernel32.NewProc("AttachConsole")
	freeConsole   = kernel32.NewProc("FreeConsole")
	readScreen    = kernel32.NewProc("ReadConsoleOutputCharacterW")
	writeKeys     = kernel32.NewProc("WriteConsoleInputW")
	handleCtrlC   = kernel32.NewProc("SetConsoleCtrlHandler")
	transfers     = kernel32.NewProc("GetProcessIoCounters")
)

// window is the window of a program that somebody started with a double-click.
type window struct {
	t       *testing.T
	process windows.Handle
	screen  windows.Handle
	keys    windows.Handle
}

// open starts a program as Explorer does, and looks into the window that Windows makes for it.
func open(t *testing.T, file string) *window {
	t.Helper()
	// Whether Ctrl-C is ignored goes on to the programs that start from here. Explorer has it obeyed.
	_, _, _ = handleCtrlC.Call(0, 0)
	info := shellExecuteInfo{mask: 0x40 | 0x100, verb: text("open"), file: text(file), dir: text(filepath.Dir(file)), show: windows.SW_SHOWNORMAL}
	info.size = uint32(unsafe.Sizeof(info))
	if ok, _, err := shellExecute.Call(uintptr(unsafe.Pointer(&info))); ok == 0 {
		t.Fatal(err)
	}
	w := &window{t: t, process: info.process}
	pid, err := windows.GetProcessId(info.process)
	if err != nil {
		t.Fatal(err)
	}
	_, _, _ = freeConsole.Call()
	// The program begins with a look at who else is at its window, and after a double-click nobody is. Then it reads what it carries.
	var done struct{ reads, writes, others, read, written, more uint64 }
	for end := time.Now().Add(30 * time.Second); done.read == 0 && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		_, _, _ = transfers.Call(uintptr(info.process), uintptr(unsafe.Pointer(&done)))
	}
	for n := 0; ; n++ {
		ok, _, err := attachConsole.Call(uintptr(pid))
		if ok != 0 {
			break
		}
		if n > 100 {
			t.Fatal("there is no window: ", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	for name, to := range map[string]*windows.Handle{"CONOUT$": &w.screen, "CONIN$": &w.keys} {
		h, err := windows.CreateFile(text(name), windows.GENERIC_READ|windows.GENERIC_WRITE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		*to = h
	}
	return w
}

// text is what stands in the window.
func (w *window) text() string {
	var size windows.ConsoleScreenBufferInfo
	if err := windows.GetConsoleScreenBufferInfo(w.screen, &size); err != nil {
		return ""
	}
	var lines []string
	row := make([]uint16, size.Size.X)
	for y := range int(size.CursorPosition.Y) + 1 {
		var n uint32
		_, _, _ = readScreen.Call(uintptr(w.screen), uintptr(unsafe.Pointer(&row[0])), uintptr(len(row)), uintptr(y)<<16, uintptr(unsafe.Pointer(&n)))
		lines = append(lines, strings.TrimRight(string(utf16.Decode(row[:n])), " "))
	}
	return strings.Join(lines, "\n")
}

// until waits for words in the window, and returns all that stands there.
func (w *window) until(words string, within time.Duration) string {
	w.t.Helper()
	for end := time.Now().Add(within); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		if has := w.text(); strings.Contains(has, words) {
			return has
		}
	}
	w.t.Fatalf("%q does not come. The window has:\n%s", words, w.text())
	return ""
}

// enter presses the Enter key.
func (w *window) enter() {
	w.t.Helper()
	// INPUT_RECORD with a KEY_EVENT_RECORD in it: down, once, the key, its place, its letter, and what is held with it.
	type key struct {
		kind             uint16
		down             int32
		times, key, scan uint16
		letter           uint16
		held             uint32
	}
	records := []key{{1, 1, 1, windows.VK_RETURN, 28, '\r', 0}, {1, 0, 1, windows.VK_RETURN, 28, '\r', 0}}
	var n uint32
	if ok, _, err := writeKeys.Call(uintptr(w.keys), uintptr(unsafe.Pointer(&records[0])), uintptr(len(records)), uintptr(unsafe.Pointer(&n))); ok == 0 {
		w.t.Fatal(err)
	}
}

// stop presses Ctrl-C. It reaches everybody at the window, and this test sits there too.
func (w *window) stop() {
	w.t.Helper()
	_, _, _ = handleCtrlC.Call(0, 1)
	if err := windows.GenerateConsoleCtrlEvent(windows.CTRL_C_EVENT, 0); err != nil {
		w.t.Fatal(err)
	}
}

// gone waits until the program has ended, and with it the window. It returns what the program ended with.
func (w *window) gone() uint32 {
	w.t.Helper()
	was := w.text()
	_ = windows.CloseHandle(w.screen)
	_ = windows.CloseHandle(w.keys)
	_, _, _ = freeConsole.Call()
	defer windows.CloseHandle(w.process)
	if what, err := windows.WaitForSingleObject(w.process, 20_000); err != nil || what != windows.WAIT_OBJECT_0 {
		_ = windows.TerminateProcess(w.process, 1)
		w.t.Fatalf("the program does not end. The window has:\n%s", was)
	}
	var code uint32
	_ = windows.GetExitCodeProcess(w.process, &code)
	return code
}

func value(t *testing.T, name string) string {
	t.Helper()
	k, err := registry.OpenKey(registry.CURRENT_USER, entry, registry.QUERY_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	v, _, err := k.GetStringValue(name)
	if err != nil {
		t.Fatal(name, err)
	}
	return v
}

func setValue(t *testing.T, name, to string) {
	t.Helper()
	k, err := registry.OpenKey(registry.CURRENT_USER, entry, registry.SET_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	if err := k.SetStringValue(name, to); err != nil {
		t.Fatal(err)
	}
}

// TestDoubleClick goes the way of somebody who downloads the setup file and opens it: on a computer that has neither the program
// nor the driver, then again, with an older and with a newer version there, and with a file open in the drive.
func TestDoubleClick(t *testing.T) {
	file := os.Getenv("SPOONDRIVE_TEST_SETUP")
	if file == "" || os.Getenv("SPOONDRIVE_THROWAWAY") == "" {
		t.Skip("SPOONDRIVE_TEST_SETUP names no setup file, or this computer is not one that is thrown away")
	}
	kind, err := processor()
	if err != nil {
		t.Fatal(err)
	}
	if at, _ := installed(); at != "" || driven(kind) {
		t.Fatalf("this computer has the program in %q, or the driver: %v", at, driven(kind))
	}
	local, _ := os.UserCacheDir()
	folder := filepath.Join(local, "Programs", "spoondrive")
	exe := filepath.Join(folder, "spoondrive.exe")
	run := func(words ...string) string {
		t.Helper()
		out, err := ask(exe, words...)
		if err != nil {
			t.Fatalf("%v: %v\n%s", words, err, out)
		}
		return out
	}

	t.Log("the first time")
	w := open(t, file)
	has := w.until("to begin.", 3*time.Minute)
	t.Log(has)
	for _, words := range []string{"spoondrive setup", "Windows asks you whether it may be installed", "WinFsp is installed", "Installed in " + folder, "Sign in"} {
		if !strings.Contains(has, words) {
			t.Errorf("the window does not have %q", words)
		}
	}
	w.stop()
	w.gone()
	if !driven(kind) {
		t.Error("the driver is not there")
	}
	out := run("version")
	if !strings.Contains(out, "spoondrive "+value(t, "DisplayVersion")+" ") {
		t.Errorf("Windows has version %q, and the program says %s", value(t, "DisplayVersion"), out)
	}
	was, err := os.Stat(exe)
	if err != nil {
		t.Fatal(err)
	}

	t.Log("with a drive that is up")
	s := fakepoint.New().Sample()
	server := httptest.NewServer(s)
	defer server.Close()
	login := exec.Command(exe, "login", server.URL, "--stdin")
	login.Stdin = strings.NewReader("Cookie: FedAuth=" + s.SignIn() + "\n")
	if out, err := login.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	run("on", "finance/doc")
	letter := regexp.MustCompile(`"folder":\s*"([A-Z]:)`).FindStringSubmatch(run("status", "--json"))
	if letter == nil {
		t.Fatal("the drive has no letter: ", run("status", "--json"))
	}
	notes := letter[1] + `\Finance\Documents\Notes.txt`
	reads := func() bool { b, err := os.ReadFile(notes); return err == nil && strings.Contains(string(b), "Friday") }
	if !reads() {
		t.Fatal("the drive cannot be read: ", run("log"))
	}

	t.Log("the same version again")
	w = open(t, file)
	has = w.until("Press Enter to close this window.", time.Minute)
	t.Log(has)
	if !strings.Contains(has, "is installed already") || !strings.Contains(has, "Finance/Documents") {
		t.Error("the window does not say that all is there")
	}
	w.enter()
	if code := w.gone(); code != 0 {
		t.Errorf("it ended with %d", code)
	}
	if now, err := os.Stat(exe); err != nil || !now.ModTime().Equal(was.ModTime()) || !reads() {
		t.Error("the program was written again, or the drive is not up")
	}

	t.Log("an older version, while a file is open")
	version := value(t, "DisplayVersion")
	age := func() {
		t.Helper()
		setValue(t, "DisplayVersion", "0.1.0")
		f, err := os.OpenFile(filepath.Join(folder, "spoondrivew.exe"), os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, err = f.WriteString("old")
		if err := errors.Join(err, f.Close()); err != nil {
			t.Fatal(err)
		}
	}
	age()
	used, err := os.Open(notes)
	if err != nil {
		t.Fatal(err)
	}
	w = open(t, file)
	has = w.until("press Enter to go on.", time.Minute)
	t.Log(has)
	if self := strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe"); !strings.Contains(has, self) {
		t.Errorf("the window does not name the program that has the file open, %s", self)
	}
	// It asks again as long as the file is open.
	w.enter()
	for end := time.Now().Add(30 * time.Second); strings.Count(w.text(), "press Enter to go on.") < 2; time.Sleep(100 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("it does not ask again:\n%s", w.text())
		}
	}
	used.Close()
	w.enter()
	has = w.until("Press Enter to close this window.", time.Minute)
	t.Log(has)
	if !strings.Contains(has, "Updated from 0.1.0 to "+version+", and the drive is back") || !reads() {
		t.Error("it was not updated, or the drive is not back")
	}
	w.enter()
	w.gone()
	if value(t, "DisplayVersion") != version {
		t.Errorf("Windows has version %s", value(t, "DisplayVersion"))
	}

	t.Log("a newer version")
	setValue(t, "DisplayVersion", "99.0.0")
	w = open(t, file)
	w.until("Go back to "+version, time.Minute)
	w.enter()
	has = w.until("Press Enter to close this window.", time.Minute)
	t.Log(has)
	w.enter()
	w.gone()
	if value(t, "DisplayVersion") != "99.0.0" || !reads() {
		t.Error("it did not leave the newer one alone")
	}

	t.Log("an update after the sign-in has ended")
	age()
	run("renew", "off")
	s.SignOut()
	_, _ = os.ReadFile(letter[1] + `\Finance\Documents\2026 budget.xlsx`)
	if out, err := ask(exe, "up"); err == nil {
		t.Errorf("nobody is signed out: %s", out)
	}
	if out, err := exec.Command(file, "--quiet").CombinedOutput(); err != nil || !strings.Contains(string(out), "and the drive is back") || value(t, "DisplayVersion") != version {
		t.Errorf("%v: %s", err, out)
	}

	t.Log("what it refuses")
	free, err := first()
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(file, "--quiet").CombinedOutput(); err == nil || !strings.Contains(string(out), "another window is installing") {
		t.Errorf("two at the same time: %v, %s", err, out)
	}
	free()
	if out, err := exec.Command(file, "--quiet", "--folder", "").CombinedOutput(); err == nil || !strings.Contains(string(out), "needs a folder after it") {
		t.Errorf("no folder: %v, %s", err, out)
	}

	t.Log("a download that ended early")
	whole, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	half := filepath.Join(t.TempDir(), "half.exe")
	if err := os.WriteFile(half, whole[:len(whole)-1_000_000], 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(half, "--quiet").CombinedOutput(); err == nil || !strings.Contains(string(out), "Download it again") {
		t.Errorf("%v: %s", err, out)
	}
	w = open(t, half)
	t.Log(w.until("Press Enter to close this window.", time.Minute))
	w.enter()
	if code := w.gone(); code != 1 {
		t.Errorf("it ended with %d", code)
	}

	// What it leaves is what it found, but for the driver and the program.
	run("reset", "--yes")
}

// TestHold looks that nobody can change a file that an administrator is about to run.
func TestHold(t *testing.T) {
	name := filepath.Join(t.TempDir(), "a.msi")
	if err := os.WriteFile(name, []byte("driver"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := hold(name, []byte("another")); err == nil {
		t.Error("it took a file with something else in it")
	}
	f, err := hold(name, []byte("driver"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte("bad"), 0o600); err == nil {
		t.Error("somebody could write to it")
	}
	if err := os.Rename(name, name+"2"); err == nil {
		t.Error("somebody could put another one in its place")
	}
	f.Close()
}

// TestSwap looks that the old programs stay when a new one cannot be written.
func TestSwap(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "with [1] 'odd' name")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range programs {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Nobody can rename a file that is open like this.
	f, err := hold(filepath.Join(dir, programs[1]), []byte("old"))
	if err != nil {
		t.Fatal(err)
	}
	put := func() error {
		ready, err := lay(dir, map[string][]byte{programs[0]: []byte("new"), programs[1]: []byte("new")})
		if err != nil {
			t.Fatal(err)
		}
		return swap(dir, ready)
	}
	if err := put(); err == nil {
		t.Error("it replaced a file that is held")
	}
	f.Close()
	for _, name := range programs {
		if b, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(b) != "old" {
			t.Errorf("%s has %q, %v", name, b, err)
		}
	}
	if err := put(); err != nil {
		t.Fatal(err)
	}
	// The folder can be one with files of others in it.
	other := filepath.Join(dir, "spoondrive-notes.old")
	if err := os.WriteFile(other, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	sweep(dir)
	if all, _ := os.ReadDir(dir); len(all) != len(programs)+1 {
		t.Errorf("%d files are there", len(all))
	}
	for _, name := range programs {
		if b, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(b) != "new" {
			t.Errorf("%s has %q, %v", name, b, err)
		}
	}
}

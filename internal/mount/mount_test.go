//go:build !windows

package mount

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	iofs "io/fs"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/hanwen/go-fuse/v2/fuse"

	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/fakepoint"
	"github.com/kanggu12/spoondrive/internal/sharepoint"
)

const docs = "/sites/finance/Shared Documents"

// TestMain is also the service that dies in TestAfterACrash, the program that writes through its memory, the herald, and a window that shows
// a folder.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == "herald" {
		if err := Herald(os.Stdin, os.Stdout); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	if folder := os.Getenv("SPOONDRIVE_TEST_LISTEN"); folder != "" {
		if err := listen(folder); err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	if file := os.Getenv("SPOONDRIVE_TEST_MAP"); file != "" {
		if err := throughMemory(file); err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	if folder := os.Getenv("SPOONDRIVE_TEST_HOLD"); folder != "" {
		m, err := New(folder, Who{}, func(string, string, error) {})
		if err != nil {
			panic(err)
		}
		if os.Getenv("SPOONDRIVE_TEST_TELLS") != "" {
			holdAndTell(m)
		}
		os.Stdout.WriteString("on\n")
		select {}
	}
	// The drive and the programs that use it are one process here, which they never are otherwise. A collection of garbage stops all
	// that goes on in it. It waits for a thread that starts a program or touches a page of a file, that one waits for the drive, and
	// the drive has been stopped: nothing goes on any more. So there is one only before each test.
	debug.SetGCPercent(-1)
	// For all tests at once: a read ahead of one test can still go on when the next begins.
	sharepoint.Patience = 0
	os.Exit(m.Run())
}

// quiet counts the drives that are up. Some tests have a few at the same time.
var quiet struct {
	sync.Mutex
	up int
}

// setup puts a drive with the libraries of a fake server on the system.
func setup(t *testing.T) (string, *Mount, *fakepoint.Server, []Library) {
	t.Helper()
	if os.Getenv("SPOONDRIVE_THROWAWAY") == "" {
		t.Skip("mounts a folder: scripts/throwaway.sh runs it")
	}
	quiet.Lock()
	if quiet.up == 0 {
		// Here nothing waits for a drive. With one that is up, a test beside this one can wait for it at this moment.
		runtime.GC()
	}
	quiet.up++
	quiet.Unlock()
	// The first of those that clean up is the last to run, when the drive is down.
	t.Cleanup(func() {
		quiet.Lock()
		defer quiet.Unlock()
		quiet.up--
	})
	fake := fakepoint.New().Sample().Abroad()
	web := httptest.NewServer(fake)
	t.Cleanup(web.Close)
	s := &sharepoint.Sessions{}
	if err := s.Save(web.URL, "FedAuth="+fake.SignIn()); err != nil {
		t.Fatal(err)
	}
	server := sharepoint.NewServer(web.URL, s, "test")
	folder := filepath.Join(t.TempDir(), "Share Point")
	m, err := New(folder, Who{}, func(l, f string, err error) { t.Logf("trouble with %s in %s: %v", f, l, err) })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if On(folder) != "" {
			if err := m.Close(true); err != nil {
				t.Error(err)
			}
		}
	})
	var all []Library
	for name, at := range map[string][2]string{
		"Finance/Documents": {docs, "/sites/finance"},
		"Finance/Reports":   {"/sites/finance/Reports", "/sites/finance"},
		"서울 사무소/문서":         {"/sites/seoul/Shared Documents", "/sites/seoul"},
	} {
		d := drive.New(server.Files(at[0], at[1]), drive.NewMemory(8<<20), nil, at[0])
		d.Browses, d.Vague, d.Went = Browses, Vague, func(from, to string) { m.Went(d, from, to) }
		d.Stands = func(p string) []string { return m.Stands(d, p) }
		all = append(all, Library{Name: name, Drive: d})
	}
	m.Set(all)
	return folder, m, fake, all
}

func names(t *testing.T, folder string) (all []string) {
	t.Helper()
	entries, err := os.ReadDir(folder)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		all = append(all, e.Name())
	}
	return all
}

func TestWhatPeopleSee(t *testing.T) {
	folder, _, fake, _ := setup(t)
	if got := names(t, folder); !slices.Equal(got, []string{"Finance", "서울 사무소"}) {
		t.Errorf("sites: %q", got)
	}
	if got := names(t, folder+"/Finance/Documents/Quarter 3"); !slices.Equal(got, []string{"[draft] plan #2 100%.docx", "보고서 최종.pdf"}) {
		t.Errorf("odd names: %q", got)
	}
	n := 0
	err := filepath.WalkDir(folder, func(p string, e iofs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		// The server says no date of its folders.
		if i, err := e.Info(); err != nil || i.ModTime().Year() < 2000 {
			t.Errorf("%s is of %v, %v", p, i.ModTime(), err)
		}
		if e.IsDir() {
			return nil
		}
		n++
		got, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rest, inDocs := strings.CutPrefix(p, folder+"/Finance/Documents/")
		if inDocs && !bytes.Equal(got, fake.Bytes(docs+"/"+rest, 0, int64(len(got)+1))) {
			t.Errorf("%s has other bytes", rest)
		}
		return nil
	})
	if err != nil || n != 7 {
		t.Errorf("%d files, %v", n, err)
	}
	// The tools that people have see the same.
	out, err := exec.Command("sh", "-c", `cd "$1/Finance/Documents" && ls -la "Quarter 3" && stat -c %A:%s:%U Notes.txt && find . -type f | wc -l && df . && du -sb .`, "sh", folder).CombinedOutput()
	if err != nil {
		t.Errorf("%v", err)
	}
	t.Logf("%s", out)
}

// TestNothingCanBeChanged is about a folder that nobody opened for changes, also beside one that is open.
func TestNothingCanBeChanged(t *testing.T) {
	folder, _, fake, all := setup(t)
	const want = syscall.EACCES
	for _, l := range all {
		if l.Name == "Finance/Documents" {
			if err := l.Drive.Allow([]string{"Quarter 3"}, t.TempDir(), teller(t)); err != nil {
				t.Fatal(err)
			}
		}
	}
	at := folder + "/Finance/Documents/"
	open := func(how int) error {
		f, err := os.OpenFile(at+"Notes.txt", how, 0)
		if err == nil {
			f.Close()
		}
		return err
	}
	for what, err := range map[string]error{
		"both":     open(os.O_RDWR),
		"append":   open(os.O_WRONLY | os.O_APPEND),
		"cut":      open(os.O_RDONLY | os.O_TRUNC),
		"ask":      syscall.Access(at+"Notes.txt", 2),
		"ask here": syscall.Access(folder, 2),
		"link":     os.Link(at+"Notes.txt", at+"b.txt"),
		"symlink":  os.Symlink("Notes.txt", at+"b.txt"),
		"pipe":     syscall.Mkfifo(at+"p", 0o600),
		"rmdir":    syscall.Rmdir(at + "Quarter 3"),
		"length":   os.Truncate(at+"Notes.txt", 1),
		"off":      os.Remove(folder + "/Finance"),
		"swap":     os.Rename(folder+"/Finance", folder+"/b"),
		"write":    os.WriteFile(at+"Notes.txt", []byte("x"), 0o600),
		"create":   os.WriteFile(at+"new.txt", []byte("x"), 0o600),
		"delete":   os.Remove(at + "Notes.txt"),
		"rename":   os.Rename(at+"Notes.txt", at+"b.txt"),
		"mkdir":    os.Mkdir(at+"d", 0o700),
		"touch":    os.Chtimes(at+"Notes.txt", time.Now(), time.Now()),
		"mode":     os.Chmod(at+"Notes.txt", 0o600),
		"site":     os.Mkdir(folder+"/new", 0o700),
		"open one": os.Rename(at+"Quarter 3", at+"b"),
		"above it": os.Chmod(at, 0o700),
		"into it":  os.Rename(at+"Notes.txt", at+"Quarter 3/b.txt"),
		"beside":   os.WriteFile(at+"Quarter 3b", nil, 0o600),
		"other":    os.WriteFile(folder+"/Finance/Reports/b.txt", nil, 0o600),
	} {
		if !errors.Is(err, want) {
			t.Errorf("%s: %v", what, err)
		}
	}
	// Reading goes on as before, and no file here is a program.
	if err := errors.Join(open(os.O_RDONLY), syscall.Access(at+"Notes.txt", 4), syscall.Access(at, 5)); err != nil {
		t.Error(err)
	}
	// Copies of whole folders bring a mode and a time for the one that is open too. Nobody has a use for them, and nothing goes out.
	if err := errors.Join(os.Chmod(at+"Quarter 3", 0o700), os.Chtimes(at+"Quarter 3", time.Now(), time.Now())); err != nil {
		t.Error(err)
	}
	if err := syscall.Access(at+"Notes.txt", 1); !errors.Is(err, syscall.EACCES) {
		t.Errorf("a program: %v", err)
	}
	for _, l := range all {
		if n := l.Drive.Settle(t.Context()); n != 0 {
			t.Errorf("%d changes wait for %s", n, l.Name)
		}
	}
	if n := fake.Counts()["write"]; n != 0 {
		t.Errorf("%d requests that change something", n)
	}
}

func TestOneRequestForAFolder(t *testing.T) {
	folder, _, fake, _ := setup(t)
	fake.Counts()
	for range 3 {
		if out, err := exec.Command("ls", "-la", folder+"/Finance/Documents").CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	if c := fake.Counts(); c["list"] != 1 || c["read"] != 0 {
		t.Errorf("%v", c)
	}
}

func TestOpenFileKeepsItsVersion(t *testing.T) {
	folder, _, fake, _ := setup(t)
	const name = "Quarter 3/보고서 최종.pdf"
	p := folder + "/Finance/Documents/" + name
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.Read(make([]byte, 100)); err != nil {
		t.Fatal(err)
	}
	was, _ := f.Stat()
	// Somebody saves a shorter version meanwhile. The rest of the old one is not to be had, and
	// an early end would look like the whole file.
	fake.Put(docs+"/"+name, fakepoint.File{Size: 1 << 20, Modified: time.Now()})
	_, err = io.ReadAll(f)
	// Linux 6.19 and later tell a program EIO, whatever was wrong.
	if !errors.Is(err, syscall.ESTALE) && !errors.Is(err, syscall.EIO) {
		t.Errorf("reading on: %v", err)
	}
	if now, _ := f.Stat(); now.Size() != was.Size() {
		t.Errorf("the open file shrank to %d", now.Size())
	}
	// A failure told the drive that its listing is old, and so the next one opens what is there now.
	time.Sleep(known + 100*time.Millisecond)
	got, err := os.ReadFile(p)
	if err != nil || !bytes.Equal(got, fake.Bytes(docs+"/"+name, 0, 1<<20)) {
		t.Errorf("the new version: %d bytes, %v", len(got), err)
	}
}

func TestTwoVersionsNeverMix(t *testing.T) {
	folder, _, fake, _ := setup(t)
	const name = "2026 budget.xlsx"
	p := folder + "/Finance/Documents/" + name
	first := make([]byte, 1<<20)
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(f, first); err != nil {
		t.Fatal(err)
	}
	f.Close()
	// Somebody saves another version of the same size. The kernel still has the start of the old
	// one, and gives it to the next program without a question.
	fake.Put(docs+"/"+name, fakepoint.File{Size: 88 << 20, Modified: time.Now()})
	old, now := bytes.Clone(first), fake.Bytes(docs+"/"+name, 0, 88<<20)
	if bytes.Equal(old, now[:len(old)]) {
		t.Fatal("the versions do not differ, so this shows nothing")
	}
	got, err := os.ReadFile(p)
	if err == nil && !bytes.Equal(got, now) {
		t.Errorf("a mix of two versions, and no error. The start is the old one: %v", bytes.Equal(got[:len(old)], old))
	}
	t.Logf("%d bytes, %v", len(got), err)
}

func TestManyReadersOfALargeFile(t *testing.T) {
	folder, _, fake, _ := setup(t)
	const name = "2026 budget.xlsx"
	var wait sync.WaitGroup
	for i := range 8 {
		wait.Go(func() {
			f, err := os.Open(folder + "/Finance/Documents/" + name)
			if err != nil {
				t.Error(err)
				return
			}
			defer f.Close()
			buf := make([]byte, 3<<20)
			for j := range 4 {
				off := int64((i*7+j*13)%85)<<20 + int64(i*1001)
				if _, err := f.ReadAt(buf, off); err != nil {
					t.Error(err)
				} else if !bytes.Equal(buf, fake.Bytes(docs+"/"+name, off, int64(len(buf)))) {
					t.Errorf("other bytes at %d", off)
				}
			}
		})
	}
	wait.Wait()
}

func TestLibrariesComeAndGo(t *testing.T) {
	folder, m, _, all := setup(t)
	f, err := os.Open(folder + "/Finance/Reports/2025.pdf")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	m.Set(slices.DeleteFunc(slices.Clone(all), func(l Library) bool { return l.Name == "Finance/Reports" }))
	time.Sleep(known + 100*time.Millisecond)
	if got := names(t, folder+"/Finance"); !slices.Equal(got, []string{"Documents"}) {
		t.Errorf("after taking it out: %q", got)
	}
	if _, err := os.Stat(folder + "/Finance/Reports"); !errors.Is(err, iofs.ErrNotExist) {
		t.Errorf("the folder: %v", err)
	}
	// What is open can be read to its end.
	if got, err := io.ReadAll(f); err != nil || len(got) != 1<<20 {
		t.Errorf("the open file: %d %v", len(got), err)
	}
	m.Set(nil)
	time.Sleep(known + 100*time.Millisecond)
	if got := names(t, folder); len(got) != 0 {
		t.Errorf("with nothing on: %q", got)
	}
}

func TestCloseWaitsForPrograms(t *testing.T) {
	folder, m, _, _ := setup(t)
	// It goes into the folder by itself. With Dir the start would wait for the folder, and this process is the one
	// that answers for the folder: when the garbage collector wants to stop it at that moment, both wait for ever.
	c := exec.Command("sh", "-c", `cd "$1" && exec sleep 60`, "sh", folder+"/Finance")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { c.Process.Kill(); c.Wait() }()
	proc := fmt.Sprintf("/proc/%d/", c.Process.Pid)
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		at, _ := os.Readlink(proc + "cwd")
		name, _ := os.ReadFile(proc + "comm")
		if at == folder+"/Finance" && string(name) == "sleep\n" {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("%q is in %q", name, at)
		}
	}
	if err := m.Close(false); !errors.Is(err, ErrBusy) {
		t.Errorf("under a program: %v", err)
	}
	if got := Users(folder); len(got) != 1 || !strings.HasPrefix(got[0], "sleep (") {
		t.Errorf("the programs: %q", got)
	}
	if err := m.Close(true); err != nil || On(folder) != "" {
		t.Errorf("at once: %v, still %q", err, On(folder))
	}
}

// TestAnotherViewKeepsTheFolder has a program with its own view of the system, as each container and many services are. It got a copy
// of the folder when it started, and the kernel does not end the drive for as long as it runs.
func TestAnotherViewKeepsTheFolder(t *testing.T) {
	for _, one := range []struct {
		name string
		off  func(m *Mount) error
	}{
		{"closed here", func(m *Mount) error { return m.Close(false) }},
		{"taken off with another tool", func(m *Mount) error {
			if os.Geteuid() == 0 {
				return syscall.Unmount(m.folder, 0)
			}
			return exec.Command("fusermount3", "-u", m.folder).Run()
		}},
	} {
		t.Run(one.name, func(t *testing.T) {
			folder, m, _, _ := setup(t)
			c := exec.Command("sleep", "60")
			c.SysProcAttr = &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWNS}
			if os.Geteuid() != 0 {
				// Only this lets other people have a view of their own.
				c.SysProcAttr.Cloneflags |= syscall.CLONE_NEWUSER
			}
			if err := c.Start(); errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) {
				t.Skipf("no program here can have its own view of the system: %v", err)
			} else if err != nil {
				t.Fatal(err)
			}
			defer func() { c.Process.Kill(); c.Wait() }()
			has := func() bool {
				data, _ := os.ReadFile(fmt.Sprintf("/proc/%d/mountinfo", c.Process.Pid))
				_, device, _ := strings.Cut(m.entry, " ")
				return device != "" && strings.Contains(string(data), " "+device+" ")
			}
			if !has() {
				t.Fatal("the other program has no copy of the folder")
			}
			gone := make(chan struct{})
			go func() { m.Wait(); close(gone) }()
			// The drive looks every two seconds, and must not take one that is up for one that is gone.
			select {
			case <-gone:
				t.Fatal("it is over while the folder is on the system")
			case <-time.After(5 * time.Second):
			}
			ended := make(chan error, 1)
			go func() { ended <- one.off(m) }()
			select {
			case err := <-ended:
				if err != nil || On(folder) != "" {
					t.Errorf("%v, and still %q", err, On(folder))
				}
			case <-time.After(10 * time.Second):
				t.Error("it waits for the other program")
			}
			select {
			case <-gone:
			case <-time.After(10 * time.Second):
				t.Error("nobody hears that the folder is gone")
			}
			if !has() {
				t.Error("the other program lost its copy, and this test shows nothing")
			}
		})
	}
}

// TestABoundCopyKeepsTheFolder has the folder in a second place of the same system.
func TestABoundCopyKeepsTheFolder(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("only root can put a folder in a second place")
	}
	folder, m, _, _ := setup(t)
	second := t.TempDir()
	if err := syscall.Mount(folder, second, "", syscall.MS_BIND, ""); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = syscall.Unmount(second, syscall.MNT_DETACH) }()
	ended := make(chan error, 1)
	go func() { ended <- m.Close(false) }()
	select {
	case err := <-ended:
		if err != nil || On(folder) != "" {
			t.Errorf("%v, and still %q", err, On(folder))
		}
	case <-time.After(10 * time.Second):
		t.Error("it waits for the second place")
	}
}

// TestTheSystemKeepsTheFolder has a fusermount3 that may not take the folder off. That is not the fault of
// a program that uses it, and nobody is sent to look for one.
func TestTheSystemKeepsTheFolder(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root does not need fusermount3")
	}
	_, m, _, _ := setup(t)
	bin := t.TempDir()
	const says = "fusermount3: failed to unmount /home/minji/SharePoint: Permission denied"
	if err := os.WriteFile(bin+"/fusermount3", []byte("#!/bin/sh\necho '"+says+"' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	was := os.Getenv("PATH")
	t.Setenv("PATH", bin+":"+was)
	for _, now := range []bool{false, true} {
		if err := m.Close(now); err == nil || err.Error() != says {
			t.Errorf("now %t: %v", now, err)
		}
	}
	t.Setenv("PATH", was)
	if err := m.Close(false); err != nil {
		t.Errorf("when it may again: %v", err)
	}
}

func TestAfterACrash(t *testing.T) {
	folder, m, _, _ := setup(t)
	if err := m.Close(false); err != nil {
		t.Fatal(err)
	}
	c := exec.Command(os.Args[0])
	c.Env = append(os.Environ(), "SPOONDRIVE_TEST_HOLD="+folder)
	out, _ := c.StdoutPipe()
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	bufio.NewReader(out).ReadString('\n')
	c.Process.Kill()
	c.Wait()
	if _, err := os.ReadDir(folder); err == nil {
		t.Fatal("the crash left nothing behind, so this shows nothing")
	}
	again, err := New(folder, Who{}, func(string, string, error) {})
	if err != nil {
		t.Fatalf("after a crash: %v", err)
	}
	if err := again.Close(false); err != nil {
		t.Error(err)
	}
}

func TestFolderWithFilesIsLeftAlone(t *testing.T) {
	folder := t.TempDir()
	if err := os.WriteFile(folder+"/mine.txt", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Prepare(folder); err == nil || !strings.Contains(err.Error(), "has files in it") {
		t.Errorf("got %v", err)
	}
	if err := detach(folder); err == nil {
		t.Error("a folder that is no drive of ours was taken off")
	}
}

func TestInterruptedReadEnds(t *testing.T) {
	folder, _, fake, _ := setup(t)
	names(t, folder+"/Finance/Documents")
	fake.Break(fakepoint.Faults{Slow: 4 * time.Second})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	begin := time.Now()
	_ = exec.CommandContext(ctx, "cat", folder+"/Finance/Documents/Notes.txt").Run()
	if d := time.Since(begin); d > 3*time.Second {
		t.Errorf("cat hung for %s", d)
	}
	fake.Break(fakepoint.Faults{})
}

// TestSignalsThatEndNothing stops find for a moment and lets it go on, as Ctrl-Z and fg do.
func TestSignalsThatEndNothing(t *testing.T) {
	folder, _, fake, _ := setup(t)
	fake.Break(fakepoint.Faults{Slow: 250 * time.Millisecond})
	var out bytes.Buffer
	c := exec.Command("find", folder+"/Finance")
	c.Stdout, c.Stderr = &out, &out
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- c.Wait() }()
	for {
		select {
		case err := <-ended:
			if err != nil || strings.Contains(out.String(), "Interrupted") || strings.Count(out.String(), "\n") != 11 {
				t.Errorf("%v\n%s", err, &out)
			}
			return
		case <-time.After(100 * time.Millisecond):
			_ = c.Process.Signal(syscall.SIGSTOP)
			time.Sleep(20 * time.Millisecond)
			_ = c.Process.Signal(syscall.SIGCONT)
		}
	}
}

func TestCopiesBelongToTheirOwner(t *testing.T) {
	folder, _, _, _ := setup(t)
	to := t.TempDir() + "/copy"
	if out, err := exec.Command("cp", "-r", folder+"/Finance/Documents/Quarter 3", to).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	files, err := os.ReadDir(to)
	if err != nil || len(files) != 2 {
		t.Fatalf("%v %v", files, err)
	}
	for _, f := range files {
		if i, err := f.Info(); err != nil || i.Mode().Perm()&0o600 != 0o600 {
			t.Errorf("%s cannot be changed: %v %v", f.Name(), i.Mode(), err)
		}
	}
	if i, err := os.Stat(to); err != nil || i.Mode().Perm()&0o700 != 0o700 {
		t.Errorf("the folder cannot be deleted: %v %v", i.Mode(), err)
	}
	if err := os.WriteFile(folder+"/Finance/Documents/new.txt", nil, 0o600); err == nil {
		t.Errorf("writing here: %v", err)
	}
}

// TestAWaitDoesNotKeepTheFolder has a read under way that its program left, as after Ctrl-C.
func TestAWaitDoesNotKeepTheFolder(t *testing.T) {
	folder, m, fake, _ := setup(t)
	names(t, folder+"/Finance/Documents")
	fake.Break(fakepoint.Faults{Slow: 5 * time.Second})
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	_ = exec.CommandContext(ctx, "cat", folder+"/Finance/Documents/2026 budget.xlsx").Run()
	began := time.Now()
	if err := m.Close(false); err != nil || time.Since(began) > 3*time.Second {
		t.Errorf("%v after %s", err, time.Since(began))
	}
	fake.Break(fakepoint.Faults{})
}

func TestASiteWhileItsLibraryGoes(t *testing.T) {
	folder, m, _, all := setup(t)
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			select {
			case <-stop:
				return
			default:
				m.Set(nil)
				m.Set(all)
				// Nothing of what this leaves behind is collected here, and that would be gigabytes.
				time.Sleep(100 * time.Microsecond)
			}
		}
	}()
	for end := time.Now().Add(4 * time.Second); time.Now().Before(end); {
		// It may be gone for a moment, and nothing else may come out of it.
		if _, err := os.ReadDir(folder + "/Finance"); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
	}
	close(stop)
	<-stopped
}

func TestTheDriveOfSomebodyElseStays(t *testing.T) {
	folder, _, _, _ := setup(t)
	if _, err := New(folder, Who{}, nil); !errors.Is(err, ErrTaken) {
		t.Errorf("a second drive on the folder: %v", err)
	}
	if _, err := os.ReadDir(folder + "/Finance"); err != nil {
		t.Errorf("the first one: %v", err)
	}
}

// TestErrorsForWindows gives programs of Windows only errors that it has words for.
func TestErrorsForWindows(t *testing.T) {
	for number, want := range map[syscall.Errno]syscall.Errno{
		syscall.EKEYEXPIRED: syscall.EAGAIN, syscall.ETIMEDOUT: syscall.EAGAIN, syscall.ESTALE: syscall.EAGAIN, syscall.EIO: syscall.EAGAIN,
		syscall.EACCES: syscall.EACCES, syscall.ENOENT: syscall.ENOENT, 0: 0,
	} {
		if got := forWindows(number); got != want {
			t.Errorf("%v becomes %v, want %v", number, got, want)
		}
	}
	// A program of Linux, and one that nobody knows.
	if ofExplorer(t.Context()) || ofExplorer(fuse.NewContext(t.Context(), &fuse.Caller{Pid: uint32(os.Getpid())})) {
		t.Error("this program is taken for Windows")
	}
}

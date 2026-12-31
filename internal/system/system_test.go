package system

import (
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func open(t *testing.T, path string) *os.File {
	t.Helper()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

// TestLocks has two want the same lock.
func TestLocks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lock")
	one, two := open(t, path), open(t, path)
	if err := TryLock(one, false); err != nil {
		t.Fatal(err)
	}
	for _, shared := range []bool{true, false} {
		if err := TryLock(two, shared); !errors.Is(err, ErrLocked) {
			t.Errorf("shared %v: %v", shared, err)
		}
	}
	// What stands in the file can be read all the same.
	if _, err := one.WriteString("socket"); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "socket" {
		t.Errorf("%q %v", data, err)
	}
	began := time.Now()
	time.AfterFunc(300*time.Millisecond, func() { one.Close() })
	if err := Lock(two); err != nil || time.Since(began) < 250*time.Millisecond {
		t.Errorf("%v after %s", err, time.Since(began))
	}
}

// TestReplace replaces a file while somebody reads it.
func TestReplace(t *testing.T) {
	dir := t.TempDir()
	from, to := filepath.Join(dir, "new"), filepath.Join(dir, "file")
	if err := errors.Join(os.WriteFile(from, []byte("new"), 0o600), os.WriteFile(to, []byte("old"), 0o600)); err != nil {
		t.Fatal(err)
	}
	f := open(t, to)
	time.AfterFunc(300*time.Millisecond, func() { f.Close() })
	if err := Replace(from, to); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(to); err != nil || string(data) != "new" {
		t.Errorf("%q %v", data, err)
	}
}

// TestProcesses finds a process by its socket, and ends another one.
func TestProcesses(t *testing.T) {
	if os.Getenv("SPOONDRIVE_WAIT") != "" {
		time.Sleep(time.Minute)
	}
	// A path of a socket may have about a hundred letters.
	dir, err := os.MkdirTemp("", "s")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	at := filepath.Join(dir, "socket")
	for _, path := range []string{at, filepath.Join(dir, "no folder", "socket")} {
		if _, err := net.Dial("unix", path); !Nobody(err) {
			t.Errorf("without a socket at %s: %v", path, err)
		}
	}
	l, err := net.Listen("unix", at)
	if err != nil {
		t.Fatal(err)
	}
	c, err := net.Dial("unix", at)
	if err != nil {
		t.Fatal(err)
	}
	if pid, err := Peer(c.(*net.UnixConn)); err != nil || pid != os.Getpid() {
		t.Errorf("%d %v, and this is %d", pid, err, os.Getpid())
	}
	c.Close()
	l.Close()

	p := exec.Command(os.Args[0], "-test.run=^TestProcesses$")
	p.Env = append(os.Environ(), "SPOONDRIVE_WAIT=1")
	Apart(p)
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- p.Wait() }()
	if err := Kill(p.Process.Pid); err != nil {
		t.Error(err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Error("it still runs")
	}
	if err := Kill(p.Process.Pid); err != nil {
		t.Errorf("one that is gone: %v", err)
	}
}

// TestRemove deletes a file that somebody still reads.
// TestEnded waits for processes that are not its own to collect. One that nobody collects is over all the same.
func TestEnded(t *testing.T) {
	c := exec.Command(os.Args[0], "-test.run", "^TestProcesses$")
	c.Env = append(os.Environ(), "SPOONDRIVE_WAIT=1")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	p, err := os.FindProcess(c.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	if Ended(p, 200*time.Millisecond) {
		t.Error("it runs, and counts as ended")
	}
	began := time.Now()
	if err := c.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if !Ended(p, 10*time.Second) || time.Since(began) > 5*time.Second {
		t.Errorf("not seen after %s", time.Since(began))
	}
	_ = c.Wait()
}

// TestBegan tells processes apart, and has nothing to say about one that has ended, also while its parent has not asked how.
func TestBegan(t *testing.T) {
	me := Began(os.Getpid())
	if me == "" || Began(os.Getpid()) != me {
		t.Fatalf("this one began at %q, and then at %q", me, Began(os.Getpid()))
	}
	// Linux counts that in hundredths of a second.
	time.Sleep(20 * time.Millisecond)
	c := exec.Command(os.Args[0], "-test.run", "^TestProcesses$")
	c.Env = append(os.Environ(), "SPOONDRIVE_WAIT=1")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	pid := c.Process.Pid
	if other := Began(pid); other == "" || other == me {
		t.Errorf("another one began at %q, and this one at %q", other, me)
	}
	if err := c.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(5 * time.Second); Began(pid) != "" && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
	}
	if after := Began(pid); after != "" {
		t.Errorf("it has ended, and began at %q", after)
	}
	_ = c.Wait()
	if after := Began(pid); after != "" {
		t.Errorf("it is gone, and began at %q", after)
	}
}

func TestRemove(t *testing.T) {
	if os.Getenv("SPOONDRIVE_THROWAWAY") == "" {
		t.Skip("deletes files: scripts/throwaway.sh runs it")
	}
	at := filepath.Join(t.TempDir(), "copy")
	if err := os.WriteFile(at, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(at)
	if err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(200*time.Millisecond, func() { f.Close() })
	if err := Remove(at); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(at); !os.IsNotExist(err) {
		t.Errorf("it is still there: %v", err)
	}
	if err := Remove(at); !os.IsNotExist(err) {
		t.Errorf("one that is not there: %v", err)
	}
}

// TestUnnamed writes into a file that another program has too, and looks for what is left of it.
func TestUnnamed(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv("TEMP", os.Getenv("TMPDIR"))
	t.Setenv("TMP", os.Getenv("TMPDIR"))
	f, err := Unnamed()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("why"); err != nil {
		t.Error(err)
	}
	said := make([]byte, 10)
	if n, _ := f.ReadAt(said, 0); string(said[:n]) != "why" {
		t.Errorf("%q", said[:n])
	}
	f.Close()
	if left, err := os.ReadDir(os.TempDir()); err != nil || len(left) != 0 {
		t.Errorf("%v %v", left, err)
	}
}

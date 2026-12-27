package place

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestPrivate writes a file where the sign-ins are, and asks Windows who may read it.
func TestPrivate(t *testing.T) {
	p, err := Find()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(p.State, os.Getenv("LOCALAPPDATA")) {
		t.Fatalf("the sign-ins are in %s", p.State)
	}
	file := filepath.Join(filepath.Dir(p.State), "spoondrive test", "sessions.json")
	t.Cleanup(func() { os.RemoveAll(filepath.Dir(file)) })
	if err := Write(file, []byte("{}")); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("icacls", file).CombinedOutput()
	if err != nil {
		t.Fatalf("%v %s", err, out)
	}
	for _, others := range []string{"Everyone", `BUILTIN\Users`, "Authenticated Users"} {
		if strings.Contains(string(out), others) {
			t.Errorf("%s can read it: %s", others, out)
		}
	}
}

// TestInUse replaces a file while another program reads it, and has two wait for one lock.
func TestInUse(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := Write(file, []byte("old")); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	go func() { time.Sleep(300 * time.Millisecond); f.Close() }()
	if err := Write(file, []byte("new")); err != nil {
		t.Errorf("while somebody reads it: %v", err)
	}
	if data, _ := os.ReadFile(file); string(data) != "new" {
		t.Errorf("%q", data)
	}
	lock, held := file+".lock", make(chan struct{})
	began := time.Now()
	go Locked(lock, func() error { close(held); time.Sleep(300 * time.Millisecond); return nil })
	<-held
	if err := Locked(lock, func() error { return nil }); err != nil || time.Since(began) < 300*time.Millisecond {
		t.Errorf("%v after %s", err, time.Since(began))
	}
}

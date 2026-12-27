package service

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestLog(t *testing.T) {
	if os.Getenv("SPOONDRIVE_THROWAWAY") == "" {
		t.Skip("replaces files: scripts/throwaway.sh runs it")
	}
	p := filepath.Join(t.TempDir(), "state", "log")
	l := OpenLog(p)
	for range 5 {
		l.Again("%s: %v", "a\x1b[2J\nb", "failed")
	}
	l.Say("up")
	l.Say("up")
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(data); strings.Count(got, "\n") != 3 || strings.Contains(got, "\x1b") || strings.Count(got, "failed") != 1 {
		t.Errorf("%q", got)
	}
	if i, _ := os.Stat(p); i.Mode().Perm() != 0o600 && runtime.GOOS != "windows" {
		t.Errorf("others can read it: %o", i.Mode().Perm())
	}
	// It never grows past two files of its size.
	long := strings.Repeat("x", 1<<16)
	for i := range 60 {
		l.Say("%d %s", i, long)
	}
	files, _ := filepath.Glob(p + "*")
	total := int64(0)
	for _, f := range files {
		i, _ := os.Stat(f)
		total += i.Size()
	}
	if len(files) != 2 || total > 2*logSize+1<<18 {
		t.Errorf("%d files with %d bytes", len(files), total)
	}
}

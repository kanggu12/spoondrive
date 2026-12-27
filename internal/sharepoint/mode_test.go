package sharepoint

import (
	"io/fs"
	"os"
	"runtime"
	"testing"
)

// assertMode checks who can read a file.
func assertMode(t *testing.T, path string, want fs.FileMode) {
	t.Helper()
	i, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		// It has no such modes. TestPrivate of the package place looks at what it has.
		return
	}
	if got := i.Mode().Perm(); got != want {
		t.Errorf("%s has mode %o, want %o", path, got, want)
	}
}

package sharepoint

import (
	"io/fs"
	"os"
	"testing"
)

// assertMode checks who can read a file.
func assertMode(t *testing.T, path string, want fs.FileMode) {
	t.Helper()
	i, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := i.Mode().Perm(); got != want {
		t.Errorf("%s has mode %o, want %o", path, got, want)
	}
}

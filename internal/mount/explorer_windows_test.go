package mount

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kanggu12/spoondrive/internal/fakepoint"
)

// TestExplorer has a real window of Explorer open while somebody else changes the folder on the server. Nobody touches the window.
func TestExplorer(t *testing.T) {
	if os.Getenv("SPOONDRIVE_TEST_EXPLORER") == "" {
		t.Skip("this opens a window")
	}
	// The first one shows what Windows does by itself.
	var usual *habits
	t.Run("on the disk", func(t *testing.T) {
		at := filepath.Join(t.TempDir(), "Plans")
		if err := os.Mkdir(at, 0o700); err != nil {
			t.Fatal(err)
		}
		put := func(name, data string) {
			to := filepath.Join(at, filepath.FromSlash(name))
			if err := errors.Join(os.MkdirAll(filepath.Dir(to), 0o700), os.WriteFile(to, []byte(data), 0o600)); err != nil {
				t.Error(err)
			}
		}
		usual = inExplorer(t, at, nil, put, func(name string) { _ = os.Remove(filepath.Join(at, name)) })
	})
	t.Run("on the drive", func(t *testing.T) {
		d, _ := newCleaner(t)
		d.fake.Remove(docs + "/Plans/Old.txt")
		put := func(name, data string) {
			d.fake.Put(docs+"/Plans/"+name, fakepoint.File{Data: []byte(data), Modified: time.Now()})
		}
		inExplorer(t, d.folder, usual, put, func(name string) { d.fake.Remove(docs + "/Plans/" + name) })
	})
}

// TestExplorerGoesAlong has somebody else move the folder that a window shows.
func TestExplorerGoesAlong(t *testing.T) {
	if os.Getenv("SPOONDRIVE_TEST_EXPLORER") == "" {
		t.Skip("this opens a window")
	}
	m, fake := lettered(t)
	windowGoesAlong(t, fake, filepath.Join(m.Folder(), "Finance", "Documents"))
}

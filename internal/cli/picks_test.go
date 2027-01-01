package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kanggu12/spoondrive/internal/signin"
)

// TestExplorerPicks opens windows of Explorer with a file picked in each, and asks Explorer which one that is.
func TestExplorerPicks(t *testing.T) {
	if os.Getenv("SPOONDRIVE_TEST_EXPLORER") == "" {
		t.Skip("this opens a window")
	}
	a := &app{ctx: t.Context()}
	// Explorer forgets what to pick the first time that it shows a folder, so each has one of its own. The last one is there a second time.
	names := []string{"Plan.txt", "Plan 2026.txt", "Plan, 100% done, v2.txt", "Bob's ‘new’ plan & $(x) `y`;z.txt", "계획 표.txt"}
	dirs := make([]string, len(names))
	for i := range dirs {
		dirs[i] = t.TempDir()
	}
	names, dirs = append(names, names[len(names)-1]), append(dirs, dirs[len(dirs)-1])
	for i, name := range names {
		file := filepath.Join(dirs[i], name)
		// A file that comes first in the folder would be picked by chance.
		for _, f := range []string{filepath.Join(dirs[i], "0 first.txt"), file} {
			if err := os.WriteFile(f, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := a.pick(file); err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		// The window comes a while after the program has ended, and is closed before the next one.
		said := ""
		for began := time.Now(); time.Since(began) < 40*time.Second && said != name; time.Sleep(time.Second) {
			out, err := signin.PowerShell(`[Console]::OutputEncoding = [Text.Encoding]::UTF8
foreach ($w in @((New-Object -ComObject Shell.Application).Windows())) { "at " + $w.LocationURL; foreach ($i in @($w.Document.SelectedItems())) { "picked " + [IO.Path]::GetFileName($i.Path) } }`).Output()
			if err != nil {
				t.Log(err)
			}
			said = ""
			for line := range strings.Lines(string(out)) {
				if one, is := strings.CutPrefix(strings.TrimSpace(line), "picked "); is {
					said += one
				}
			}
			if said != name {
				t.Logf("%s after %.0f s: %q", name, time.Since(began).Seconds(), out)
			}
		}
		if said != name {
			t.Errorf("%q is picked and not %q", said, name)
		}
		if err := signin.PowerShell(`foreach ($w in @((New-Object -ComObject Shell.Application).Windows())) { $w.Quit() }`).Run(); err != nil {
			t.Log(err)
		}
	}
}

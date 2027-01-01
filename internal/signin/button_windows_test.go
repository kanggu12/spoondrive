package signin

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// apart gives the browser of a test a profile of its own: signing out deletes the other one, and closes its browser.
func apart(t *testing.T, profiles string) {
	was := where
	where = func() (string, error) { return profiles, nil }
	t.Cleanup(func() { where = was })
}

// fileManager closes the windows of Explorer, and returns what says whether one shows a folder.
func fileManager(t *testing.T) func(folder string) bool {
	ask := func(what string) string {
		said, err := exec.Command("powershell.exe", "-NoProfile", "-Command", "foreach ($w in @((New-Object -ComObject Shell.Application).Windows())) { if ($w) { "+what+" } }").CombinedOutput()
		if err != nil {
			t.Logf("Explorer: %v %s", err, said)
		}
		return string(said)
	}
	ask("$w.Quit()")
	return func(folder string) bool {
		return slices.ContainsFunc(strings.Fields(strings.ReplaceAll(strings.ReplaceAll(ask("$w.Document.Folder.Self.Path"), " ", "?"), `\`, "/")), func(at string) bool {
			return strings.HasSuffix(at, "/"+strings.ReplaceAll(folder, " ", "?"))
		})
	}
}

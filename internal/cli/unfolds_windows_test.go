package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestACommaInAFolder has Explorer get a folder with a comma in quotes. Without them it goes somewhere else.
func TestACommaInAFolder(t *testing.T) {
	for at, want := range map[string]string{`S:\Finance\2026,Q1`: `explorer.exe "S:\Finance\2026,Q1"`, `S:\Finance\Plan, 2026`: `explorer.exe "S:\Finance\Plan, 2026"`} {
		if c := unfolds(at); c.SysProcAttr == nil || c.SysProcAttr.CmdLine != want {
			t.Errorf("%s: %+v %q", at, c.SysProcAttr, c.Args)
		}
	}
	if c := unfolds(`S:\`); c.SysProcAttr != nil || len(c.Args) != 2 {
		t.Errorf("%+v %q", c.SysProcAttr, c.Args)
	}
}

// TestExplorerOpensAFolderWithAComma looks at the window that comes. It is for a computer that is thrown away: it closes all windows of Explorer.
func TestExplorerOpensAFolderWithAComma(t *testing.T) {
	if os.Getenv("SPOONDRIVE_THROWAWAY") == "" {
		t.Skip("this opens windows")
	}
	ask := func(what string) string {
		out, err := exec.Command("powershell.exe", "-NoProfile", "-Command", "foreach ($w in @((New-Object -ComObject Shell.Application).Windows())) { if ($w) { "+what+" } }").CombinedOutput()
		if err != nil {
			t.Logf("%v %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	// A path without a space, which is the one that gets no quotes by itself.
	dir, err := os.MkdirTemp(`C:\Users\Public`, "comma")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	defer ask("$w.Quit()")
	for _, name := range []string{"2026,Q1", "Plan, 2026", "plain"} {
		at := filepath.Join(dir, name)
		if err := os.Mkdir(at, 0o700); err != nil {
			t.Fatal(err)
		}
		shows := func(c *exec.Cmd) string {
			ask("$w.Quit()")
			if err := c.Run(); err != nil && c.ProcessState == nil {
				t.Fatal(err)
			}
			is := ""
			for end := time.Now().Add(15 * time.Second); is == "" && time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
				is = ask("$w.Document.Folder.Self.Path")
			}
			return is
		}
		if is := shows(unfolds(at)); !strings.EqualFold(is, at) {
			t.Errorf("for %s it shows %q", at, is)
		}
		// This is why.
		t.Logf("for %s without quotes of ours it shows %q", at, shows(exec.Command(`C:\Windows\explorer.exe`, at)))
	}
}

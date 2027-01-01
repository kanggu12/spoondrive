//go:build !windows

package extension

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// TestIntroduce has one of the browsers in use, and looks that only that one hears of the program.
func TestIntroduce(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", home)
	if err := Introduce("", "/usr/bin/spoondrive"); !errors.Is(err, ErrNoBrowser) || Introduced("") {
		t.Fatalf("without a browser: %v", err)
	}
	if err := os.Mkdir(filepath.Join(home, "microsoft-edge"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := Introduce("", "/usr/bin/spoondrive"); err != nil || !Introduced("") {
		t.Fatal(err)
	}
	var is struct {
		Name, Path, Type string
		Allowed          []string `json:"allowed_origins"`
	}
	data, err := os.ReadFile(filepath.Join(home, "microsoft-edge/NativeMessagingHosts", name+".json"))
	if err := errors.Join(err, json.Unmarshal(data, &is)); err != nil {
		t.Fatal(err)
	}
	if is.Name != name || is.Path != "/usr/bin/spoondrive" || is.Type != "stdio" || len(is.Allowed) != 1 || is.Allowed[0] != Origin {
		t.Errorf("%+v", is)
	}
	if _, err := os.Stat(filepath.Join(home, "chromium")); !os.IsNotExist(err) {
		t.Errorf("there is a folder for a browser that nobody has: %v", err)
	}
	if err := Forget(""); err != nil || Introduced("") {
		t.Error(err)
	}
	if left, err := os.ReadDir(filepath.Join(home, "microsoft-edge")); err != nil || len(left) > 0 {
		t.Errorf("%v is left: %v", left, err)
	}
}

// TestForgetLeavesLinks has the folder of one browser lead to that of another one, in which there is a program of somebody else.
func TestForgetLeavesLinks(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", home)
	theirs, link := filepath.Join(home, "google-chrome", hosts, "org.keepassxc.keepassxc_browser.json"), filepath.Join(home, "chromium", hosts)
	if err := errors.Join(os.MkdirAll(filepath.Dir(theirs), 0o700), os.WriteFile(theirs, []byte("{}"), 0o600), os.Mkdir(filepath.Dir(link), 0o700), os.Symlink(filepath.Dir(theirs), link)); err != nil {
		t.Fatal(err)
	}
	// Without the button, as reset does it, and with it.
	for range 2 {
		if err := Forget(""); err != nil || Introduced("") {
			t.Error(err)
		}
		if _, err := os.ReadFile(filepath.Join(link, filepath.Base(theirs))); err != nil {
			t.Fatalf("Chromium does not find the other program any more: %v", err)
		}
		if err := Introduce("", "/usr/bin/spoondrive"); err != nil {
			t.Fatal(err)
		}
	}
}

// TestPackaged has nothing but the Chromium of Ubuntu.
func TestPackaged(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	if err := os.MkdirAll(filepath.Join(home, "snap/chromium/common"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := Introduce("", "/usr/bin/spoondrive"); !errors.Is(err, ErrPackaged) {
		t.Errorf("%v", err)
	}
}

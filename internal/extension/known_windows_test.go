package extension

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows/registry"
)

// TestIntroduce writes to a place in the registry where no browser looks.
func TestIntroduce(t *testing.T) {
	was := browsers
	defer func() { browsers = was }()
	const ours = `Software\spoondrive test extension`
	browsers = []string{ours + `\Chrome\NativeMessagingHosts`, ours + `\Edge\NativeMessagingHosts`}
	at := filepath.Join(t.TempDir(), "extension.json")
	if Introduced(at) {
		t.Fatal("somebody knows it before")
	}
	if err := Introduce(at, `C:\Programs\spoondrive.exe`); err != nil || !Introduced(at) {
		t.Fatal(err)
	}
	for _, b := range browsers {
		k, err := registry.OpenKey(registry.CURRENT_USER, b+`\`+name, registry.QUERY_VALUE)
		if err != nil {
			t.Fatal(err)
		}
		if got, _, err := k.GetStringValue(""); got != at || err != nil {
			t.Errorf("%s: %q %v", b, got, err)
		}
		k.Close()
	}
	if err := Forget(at); err != nil || Introduced(at) {
		t.Error(err)
	}
	if _, err := os.Stat(at); !os.IsNotExist(err) {
		t.Errorf("the file is still there: %v", err)
	}
	if k, err := registry.OpenKey(registry.CURRENT_USER, ours, registry.QUERY_VALUE); err == nil {
		k.Close()
		t.Error("keys are left")
	}

	// What a browser has there itself stays, with all that is above it.
	k, _, err := registry.CreateKey(registry.CURRENT_USER, ours+`\Edge\Settings`, registry.SET_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	k.Close()
	if err := errors.Join(Introduce(at, `C:\Programs\spoondrive.exe`), Forget(at)); err != nil {
		t.Error(err)
	}
	for path, stays := range map[string]bool{`\Edge\Settings`: true, `\Edge\NativeMessagingHosts`: false, `\Chrome`: false} {
		k, err := registry.OpenKey(registry.CURRENT_USER, ours+path, registry.QUERY_VALUE)
		if err == nil {
			k.Close()
		}
		if (err == nil) != stays {
			t.Errorf("%s: %v", path, err)
		}
	}
	for _, path := range []string{`\Edge\Settings`, `\Edge`, ""} {
		if err := registry.DeleteKey(registry.CURRENT_USER, ours+path); err != nil {
			t.Error(err)
		}
	}
}

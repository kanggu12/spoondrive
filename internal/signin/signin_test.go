package signin

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kanggu12/spoondrive/internal/fakepoint"
	"github.com/kanggu12/spoondrive/internal/sharepoint"
)

func TestSessionsAreThoseOfTheWantedServer(t *testing.T) {
	all := []Cookie{
		{"FedAuth", "one", "contoso.sharepoint.com"},
		{"FedAuth", "drive", "contoso-my.sharepoint.com"},
		{"FedAuth", "admin", "contoso-admin.sharepoint.com"},
		{"rtFa", "root", ".sharepoint.com"},
		{"FedAuth", "bait", "sharepoint.com.example.org"},
		{"other", "x", "contoso.sharepoint.com"},
	}
	got := sessions(all, "")
	if len(got) != 1 || got["https://contoso.sharepoint.com"] != "FedAuth=one; rtFa=root" {
		t.Errorf("without a name: %v", got)
	}
	got = sessions(all, "https://contoso-my.sharepoint.com")
	if len(got) != 1 || got["https://contoso-my.sharepoint.com"] != "FedAuth=drive; rtFa=root" {
		t.Errorf("by name: %v", got)
	}
	if got := sessions(all, "https://fabrikam.sharepoint.com"); len(got) != 0 {
		t.Errorf("another company: %v", got)
	}
}

func TestWhatWindowsSaysAboutItsBrowser(t *testing.T) {
	// As reg.exe writes it.
	kind := "\r\nHKEY_CURRENT_USER\\Software\\Microsoft\\Windows\\Shell\\Associations\\UrlAssociations\\https\\UserChoice\r\n    ProgId    REG_SZ    ChromeHTML\r\n\r\n"
	if got := value(kind); got != "ChromeHTML" {
		t.Errorf("%q", got)
	}
	command := "\r\nHKEY_CLASSES_ROOT\\ChromeHTML\\shell\\open\\command\r\n    (Default)    REG_SZ    \"C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe\" --single-argument %1\r\n\r\n"
	if got := program(value(command)); got != `C:\Program Files\Google\Chrome\Application\chrome.exe` {
		t.Errorf("%q", got)
	}
	if got := program(`C:\b\brave.exe --single-argument %1`); got != `C:\b\brave.exe` {
		t.Errorf("%q", got)
	}
	if got := program(value("ERROR: The system was unable to find the specified registry key or value.\r\n")); got != "" {
		t.Errorf("%q", got)
	}
}

func TestWhatACompanyTurnedOff(t *testing.T) {
	const said = "\r\nHKEY_LOCAL_MACHINE\\SOFTWARE\\Policies\\Microsoft\\Edge\r\n    RemoteDebuggingAllowed    REG_DWORD    "
	for text, want := range map[string]bool{
		said + "0x0\r\n\r\n": true,
		said + "0x1\r\n\r\n": false,
		"ERROR: The system was unable to find the specified registry key or value.\r\n": false,
		"": false,
	} {
		if got := off(text); got != want {
			t.Errorf("%q: %v", text, got)
		}
	}
}

func TestTheBrowserBehindAnEntry(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"microsoft-edge-stable", "brave-browser-stable", "chromium", "firefox", "flatpak"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// The lines are those of the packages.
	for i, one := range []struct{ run, want string }{
		{dir + "/microsoft-edge-stable %U", "Microsoft Edge"},
		{dir + "/brave-browser-stable %U", "Brave"},
		{"env BAMF_DESKTOP_FILE_HINT=/var/lib/snapd/desktop/applications/chromium_chromium.desktop " + dir + "/chromium %U", "Chromium"},
		{dir + "/firefox %u", ""},
		{dir + "/flatpak run --branch=stable com.google.Chrome @@u %U @@", ""},
		{dir + "/vivaldi-stable %U", ""},
	} {
		entry := fmt.Sprintf("com.example.Browser%d.desktop", i)
		if err := os.WriteFile(filepath.Join(dir, entry), []byte("[Desktop Entry]\nName=Browser\nExec="+one.run+"\n\n[Desktop Action new]\nExec=other\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if b, ok := behind(entry, []string{dir + "/none", dir}); b.Name != one.want || ok != (one.want != "") {
			t.Errorf("%s: %+v %v", one.run, b, ok)
		}
	}
}

func TestForgetDeletesOnlyItsOwn(t *testing.T) {
	if os.Getenv("SPOONDRIVE_THROWAWAY") == "" {
		t.Skip("deletes folders: scripts/throwaway.sh runs it")
	}
	dir := filepath.Join(t.TempDir(), "documents")
	letter := filepath.Join(dir, "letter")
	if err := errors.Join(os.MkdirAll(dir, 0o700), Forget(dir), os.WriteFile(letter, nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	if err := Forget(dir); err == nil {
		t.Error("a folder of somebody else was deleted")
	}
	if _, err := os.Stat(letter); err != nil {
		t.Fatal(err)
	}
	if err := mark(dir); err != nil {
		t.Fatal(err)
	}
	if err := Forget(dir); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(dir); err == nil {
		t.Error("the profile is still there")
	}
	if err := Forget(dir); err != nil {
		t.Errorf("nothing to delete: %v", err)
	}
}

// TestWindow signs in with a real browser. SPOONDRIVE_TEST_BROWSER is its path.
func TestWindow(t *testing.T) {
	path := os.Getenv("SPOONDRIVE_TEST_BROWSER")
	if path == "" {
		t.Skip("needs a browser")
	}
	b, err := Find(path)
	if err != nil {
		t.Fatal(err)
	}
	fake := fakepoint.New().Sample()
	web := httptest.NewServer(fake)
	defer web.Close()
	profile := filepath.Join(t.TempDir(), "browser")
	works := func(host, cookie string) (bool, error) {
		_, err := sharepoint.Try(context.Background(), host, cookie, "test")
		return err == nil, nil
	}
	in := func() time.Duration {
		t.Helper()
		begin := time.Now()
		w, err := Open(context.Background(), b, profile, Start(web.URL, fakepoint.Email), false)
		if err != nil {
			t.Fatal(err)
		}
		defer w.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		host, cookie, err := w.SignIn(ctx, web.URL, works)
		if good, _ := works(host, cookie); err != nil || host != web.URL || !good {
			t.Fatalf("%q %v", host, err)
		}
		return time.Since(begin)
	}
	t.Logf("signed in after %s", in())
	// The cookie that the window still has is over, and it must not be taken for the new one.
	fake.SignOut()
	t.Logf("signed in again after %s", in())

	// A person closes the window.
	w, err := Open(context.Background(), b, profile, Start(web.URL, fakepoint.Email), false)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	go func() {
		time.Sleep(time.Second)
		var all struct {
			TargetInfos []struct{ TargetID, Type string }
		}
		_ = w.ask(context.Background(), "Target.getTargets", nil, &all)
		for _, x := range all.TargetInfos {
			if x.Type == "page" {
				_ = w.ask(context.Background(), "Target.closeTarget", map[string]any{"targetId": x.TargetID}, nil)
			}
		}
	}()
	if _, _, err := w.SignIn(context.Background(), web.URL, func(string, string) (bool, error) { return false, nil }); !errors.Is(err, ErrClosed) {
		t.Errorf("a closed window: %v", err)
	}
}

func TestBrowserThatDoesNotStart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "broken")
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho 'no library libfoo' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := Open(context.Background(), Browser{Name: "broken", Path: path}, filepath.Join(t.TempDir(), "p"), "https://contoso.sharepoint.com", false)
	if !errors.Is(err, ErrNoStart) {
		t.Errorf("got %v", err)
	}
}

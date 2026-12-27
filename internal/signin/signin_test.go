package signin

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/kanggu12/spoondrive/internal/fakepoint"
	"github.com/kanggu12/spoondrive/internal/sharepoint"
)

// TestMain is also the process that keeps a window: that one is started from the program that runs.
func TestMain(m *testing.M) {
	if len(os.Args) == 4 && os.Args[1] == Holding {
		if Hold(context.Background(), os.Args[2:], os.Stdin, os.Stdout) != nil {
			os.Exit(1)
		}
		return
	}
	os.Exit(m.Run())
}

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

// TestTheTitle has PowerShell look for the title that the page has.
func TestTheTitle(t *testing.T) {
	const title = "You are signed in"
	if !strings.Contains(goodbyePage, "<title>"+title+"</title>") || !strings.Contains(carrier, "-notlike '"+title+"*'") {
		t.Error("the page and the script name different ones")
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

	// It stays after the sign-in, without the process that opened it, until its profile is wanted.
	w, err := Open(context.Background(), b, profile, Start(web.URL, fakepoint.Email), false)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.SignIn(context.Background(), web.URL, works); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(t.TempDir(), "s")
	begin := time.Now()
	w.Leave(socket, Done{Name: "Minji Kim"})
	t.Logf("left after %s", time.Since(begin))
	w.Close()
	select {
	case <-w.gone:
		t.Fatal("the window went")
	case <-time.After(time.Second):
	}
	begin = time.Now()
	Dismiss(socket)
	select {
	case <-w.gone:
		t.Logf("gone after %s", time.Since(begin))
	case <-time.After(5 * time.Second):
		t.Error("the window is still there")
	}
	t.Logf("signed in once more after %s", in())

	// A person closes the window.
	w, err = Open(context.Background(), b, profile, Start(web.URL, fakepoint.Email), false)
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
	broken := Browser{Name: "broken", Path: path}
	if runtime.GOOS == "windows" {
		// A program that ends at once, as it finds nothing to do.
		broken = Browser{Name: "broken", Path: `C:\Windows\System32\where.exe`, Windows: true}
	}
	_, err := Open(context.Background(), broken, filepath.Join(t.TempDir(), "p"), "https://contoso.sharepoint.com", false)
	if !errors.Is(err, ErrNoStart) {
		t.Errorf("got %v", err)
	}
}

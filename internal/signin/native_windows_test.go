package signin

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

// TestWindowForLinux opens windows the way a Linux on this Windows does. Several of them share one profile.
func TestWindowForLinux(t *testing.T) {
	path := os.Getenv("SPOONDRIVE_TEST_BROWSER")
	if path == "" {
		t.Skip("needs a browser")
	}
	t.Setenv("LOCALAPPDATA", t.TempDir())
	ctx := context.Background()
	began := time.Now()
	one, err := carry(ctx, path, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("the first one after %s", time.Since(began))
	defer one.Close()
	// The first one signs in at this moment, and nobody takes the window away.
	if err := one.visit(ctx, "data:text/html,<title>Sign in to your account</title>"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Second)
	began = time.Now()
	two, err := carry(ctx, path, false)
	t.Logf("refused after %s", time.Since(began))
	if none := (*NotStarted)(nil); !errors.As(err, &none) {
		t.Errorf("beside a sign-in: %v %v", two, err)
	} else if !strings.HasPrefix(none.Said, "another Linux system") || !strings.Contains(none.Said, "signs in at this moment") {
		t.Errorf("beside a sign-in it says %q", none.Said)
	}
	if _, err := one.page(ctx); err != nil {
		t.Errorf("the sign-in: %v", err)
	}
	// Then it is done, and the window was left open.
	if err := one.visit(ctx, "data:text/html,<title>You are signed in</title>"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Second)
	began = time.Now()
	two, err = carry(ctx, path, false)
	if err != nil {
		if none := (*NotStarted)(nil); errors.As(err, &none) {
			t.Log(none.Said)
		}
		t.Fatal(err)
	}
	defer two.Close()
	t.Logf("the next one after %s", time.Since(began))
	select {
	case <-one.gone:
	case <-time.After(5 * time.Second):
		t.Error("the first one is still there")
	}
	if _, err := two.Cookies(ctx); err != nil {
		t.Errorf("the next one: %v", err)
	}
}

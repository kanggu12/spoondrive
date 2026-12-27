package cli

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kanggu12/spoondrive/internal/mcp"
	"github.com/kanggu12/spoondrive/internal/place"
	"github.com/kanggu12/spoondrive/internal/service"
	"github.com/kanggu12/spoondrive/internal/version"
)

// TestTheWindowOfASignIn has a person who takes longer than the client waits.
func TestTheWindowOfASignIn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var mu sync.Mutex
		opened, takes, ends := 0, 90*time.Second, error(nil)
		next := func(how time.Duration, end error) { mu.Lock(); takes, ends = how, end; mu.Unlock() }
		ctx, cancel := context.WithCancel(t.Context())
		w := &window{ctx: ctx, login: func(ctx context.Context, words []string) (any, []string, error) {
			mu.Lock()
			opened++
			which, takes, ends := opened, takes, ends
			mu.Unlock()
			select {
			case <-time.After(takes):
				return which, nil, ends
			case <-ctx.Done():
				return nil, nil, ctx.Err()
			}
		}}
		ask := func(want any, words ...string) {
			t.Helper()
			got, _, err := w.signIn(t.Context(), words, 50*time.Second)
			if _, is := got.(waiting); is {
				got = "waiting"
			}
			if err != nil {
				got = err.Error()
			}
			if got != want {
				t.Errorf("%v, want %v", got, want)
			}
		}
		// The second call waits for the same window, also when it does not say the address again.
		ask("waiting", "--", "contoso")
		ask("a window for another sign-in is open, and the person has to sign in there or close it first", "--", "fabrikam")
		ask(1)
		// The next one opens another, and waits for what is news.
		ask("waiting")
		time.Sleep(time.Minute)
		// It ended meanwhile, which is news still.
		ask(2)
		// Nobody asked about this one, and by now somebody else may be signed out again.
		ask("waiting")
		time.Sleep(time.Hour)
		ask("waiting", "--", "fabrikam")
		// It ends, and a window for another server is not in the way of anything.
		time.Sleep(time.Minute)
		ask("waiting", "--", "contoso")
		time.Sleep(time.Minute)
		// A sign-out in between makes the end of it old at once.
		w.forget()
		ask("waiting", "--", "contoso")
		// One that is open stays.
		w.forget()
		ask(6, "--", "contoso")
		// The person closes the window, and the next call opens one again.
		next(time.Second, errors.New("closed"))
		ask("closed")
		next(time.Second, nil)
		ask(8)
		// The client goes while one is open.
		next(time.Hour, nil)
		ask("waiting")
		cancel()
		begin := time.Now()
		w.close()
		if time.Since(begin) > time.Second {
			t.Errorf("it took %v", time.Since(begin))
		}
	})
}

// TestAResetForgetsTheWindow asks for a sign-in after one that nobody asked about any more.
func TestAResetForgetsTheWindow(t *testing.T) {
	if os.Getenv("SPOONDRIVE_THROWAWAY") == "" {
		t.Skip("this signs out for real: scripts/throwaway.sh")
	}
	for _, command := range []string{"sign_out", "reset"} {
		t.Setenv("HOME", t.TempDir())
		t.Setenv("XDG_RUNTIME_DIR", "")
		p, err := place.Find()
		if err != nil {
			t.Fatal(err)
		}
		a := &app{ui: &ui{out: io.Discard, err: io.Discard, now: time.Now}, ctx: t.Context(), places: p, client: service.Dial(p), flags: map[string]string{}}
		var opened atomic.Int32
		w := &window{ctx: t.Context(), login: func(context.Context, []string) (any, []string, error) {
			opened.Add(1)
			time.Sleep(1200 * time.Millisecond)
			return "signed in", nil, nil
		}}
		do := func(name string, g mcp.Given) {
			at := slices.IndexFunc(a.tools(w, false), func(one mcp.Tool) bool { return one.Name == name })
			_, _, _ = a.tools(w, false)[at].Do(t.Context(), g)
		}
		do("sign_in", mcp.Given{"wait_seconds": 1})
		time.Sleep(500 * time.Millisecond)
		do(command, mcp.Given{})
		do("sign_in", mcp.Given{"wait_seconds": 1})
		if n := opened.Load(); n != 2 {
			t.Errorf("after %s: %d windows, want 2", command, n)
		}
	}
}

// TestAnOlderDriveRuns asks for files right after an update, when what runs has never heard of that.
func TestAnOlderDriveRuns(t *testing.T) {
	dir, err := os.MkdirTemp("", "older")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	p := place.Places{State: dir, Home: dir, Config: filepath.Join(dir, "config.json"), Socket: filepath.Join(dir, "socket")}
	l, err := net.Listen("unix", p.Socket)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		_ = http.Serve(l, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/status" {
				service.Send(w, http.StatusOK, service.Status{Version: "0.5.2", Running: true})
				return
			}
			service.Send(w, http.StatusNotFound, service.Refusal{Text: "there is no " + r.Method + " " + r.URL.Path, Kind: "usage", Try: "GET /api"})
		}))
	}()
	for _, ask := range []func(*app) error{func(a *app) error { return a.find([]string{"budget"}) }, func(a *app) error { return a.contents([]string{"budget"}) }, func(a *app) error { return a.read([]string{"Plan.docx"}) }} {
		a := &app{ui: &ui{out: io.Discard, err: io.Discard, now: time.Now}, ctx: t.Context(), places: p, client: service.Dial(p), flags: map[string]string{}}
		if why := explain(ask(a)); why.text != "version 0.5.2 of the drive still runs, and "+version.Version+" is installed" || why.try != "spoondrive up" {
			t.Errorf("%+v", why)
		}
	}
}

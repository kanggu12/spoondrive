package cli

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"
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

package mount

import (
	"sync"
	"testing"
)

// teller writes into the log of a test as long as that goes on. Something can still be on its way when one ends, and nobody may write
// into the log of a test that is over.
func teller(t *testing.T) func(format string, args ...any) {
	var mu sync.Mutex
	over := false
	t.Cleanup(func() {
		mu.Lock()
		defer mu.Unlock()
		over = true
	})
	return func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		if !over {
			t.Logf(format, args...)
		}
	}
}

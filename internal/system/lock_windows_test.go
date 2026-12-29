package system

import (
	"bytes"
	"testing"
)

// TestLockup locks a text with the key of the person, and unlocks it.
func TestLockup(t *testing.T) {
	text := []byte("FedAuth=secret")
	inside, err := Lockup(text)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(inside, []byte("secret")) {
		t.Errorf("it is still there to read: %q", inside)
	}
	if got, err := Unlock(inside); err != nil || !bytes.Equal(got, text) {
		t.Errorf("%q %v", got, err)
	}
	// One sign of it is another one, and nothing comes out.
	inside[len(inside)/2] ^= 1
	if got, err := Unlock(inside); err == nil {
		t.Errorf("%q came out of what somebody has changed", got)
	}
	for _, empty := range []func([]byte) ([]byte, error){Lockup, Unlock} {
		if _, err := empty(nil); err == nil {
			t.Error("nothing is no text")
		}
	}
}

//go:build !windows

package signin

import (
	"os"
	"strings"
	"testing"
)

// apart is for Windows. Here the browser takes the folder that it is given.
func apart(*testing.T, string) {}

// fileManager returns what says whether the file manager shows a folder that it did not show until now. In this test a script stands for it, and
// writes down what it is to show.
func fileManager(t *testing.T) func(folder string) bool {
	all := func() string {
		said, err := os.ReadFile(os.Getenv("SPOONDRIVE_TEST_SHOWN"))
		if err != nil && !os.IsNotExist(err) {
			t.Error(err)
		}
		return string(said)
	}
	before := len(all())
	return func(folder string) bool { return strings.Contains(all()[before:], folder) }
}

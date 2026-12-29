package system

import (
	"strings"
	"testing"
)

func breaks(numbers []int) int { return numbers[3] }

// TestCaught has a function fail as a slip in the code would, and looks for its name and place in what the log gets.
func TestCaught(t *testing.T) {
	var said string
	func() {
		defer func() { said = Caught(recover()).Error() }()
		breaks(nil)
	}()
	if !strings.HasPrefix(said, "an error in spoondrive itself: runtime error: index out of range") || !strings.Contains(said, ", at system.breaks fault_test.go:8, ") {
		t.Error(said)
	}
}

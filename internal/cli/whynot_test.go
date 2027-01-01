package cli

import (
	"os/exec"
	"testing"
)

// TestWhyNot has commands fail as those behind the buttons of the icon do.
func TestWhyNot(t *testing.T) {
	for line, want := range map[string]string{
		`echo '{"error": "programs still use the folder", "kind": "running", "more": ["less (4711)", "code (12)"]}' >&2; exit 1`:                     "programs still use the folder: less (4711), code (12)",
		`echo '{"error": "nobody signed in for 10 minutes", "kind": "sign-in", "more": ["Without a window: spoondrive login --stdin"]}' >&2; exit 3`: "nobody signed in for 10 minutes",
		`echo '{"error": "the sign-in took too long"}' >&2; exit 3`:                                                                                  "the sign-in took too long",
		// A part of it was done, and the status says what is missing.
		`echo '{"unsent": [{"path": "a.txt"}]}'; exit 1`: "",
		// Nothing of it came to an answer.
		`exit 7`: "exit status 7",
	} {
		c := exec.Command("sh", "-c", line)
		out, err := c.Output()
		got := ""
		if err = whyNot(out, err); err != nil {
			got = err.Error()
		}
		if got != want {
			t.Errorf("%s: %q", line, got)
		}
	}
}

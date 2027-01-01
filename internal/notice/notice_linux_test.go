package notice

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestANameWithADash has a title that begins with the name of a file, and that one with a dash. notify-send would take it for an option, and show nothing.
func TestANameWithADash(t *testing.T) {
	bin := t.TempDir()
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("DISPLAY", ":9")
	// It reads its words the way the real one does: what begins with a dash is an option until "--".
	const program = `#!/bin/sh
while [ $# -gt 0 ]; do case "$1" in --) shift; break;; --app-name=*|--icon=*|--action=*|--wait|--expire-time=*) shift;; -*) echo "Unknown option $1" >&2; exit 1;; *) break;; esac; done
[ "$1" = "-draft.docx is not on SharePoint" ] && echo yes
`
	if err := os.WriteFile(filepath.Join(bin, "notify-send"), []byte(program), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	if pressed, err := Show(ctx, Notice{Title: "-draft.docx is not on SharePoint", Text: "It is tried again.", Button: "Open folder"}); !pressed || err != nil {
		t.Errorf("%v %v", pressed, err)
	}
}

package explorer

import (
	"errors"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// speaks has the helper be a script of a shell.
func speaks(t *testing.T, script string) {
	was, most := is, answering
	is, answering = func() *exec.Cmd { return exec.Command("sh", "-c", script) }, 300*time.Millisecond
	t.Cleanup(func() { is, answering = was, most })
}

// TestLateAnswer has Windows take too long for one answer. What comes after that belongs to no question.
func TestLateAnswer(t *testing.T) {
	speaks(t, `echo ready; while read -r l; do case "$l" in windows) echo '["x"]';; *) sleep 1; echo told;; esac; done`)
	e, err := Start()
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if all, err := e.Windows(); err != nil || len(all) != 1 {
		t.Errorf("%q %v", all, err)
	}
	if err := e.Again(`\\wsl.localhost\Ubuntu\x`); !errors.Is(err, errSilent) {
		t.Errorf("a late one: %v", err)
	}
	time.Sleep(time.Second)
	if all, err := e.Windows(); !errors.Is(err, errSilent) {
		t.Errorf("after that: %q %v", all, err)
	}
}

// TestWhyItDoesNotStart has the helper end with some words, or with those of PowerShell itself.
func TestWhyItDoesNotStart(t *testing.T) {
	for script, want := range map[string]string{
		`echo "이 컴퓨터에서는 안 됩니다" >&2; echo more >&2; exit 1`: "the helper on Windows has ended: 이 컴퓨터에서는 안 됩니다",
		`echo "#< CLIXML" >&2; exit 1`:                     "the helper on Windows has ended: PowerShell does not run the helper",
		`exit 1`:                                           "the helper on Windows has ended",
		`yes x | head -c 1000000 >&2; exit 1`:              "the helper on Windows has ended: x",
		`echo hello`:                                       `it said "hello"`,
	} {
		speaks(t, script)
		if _, err := Start(); err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("%s: %v", script, err)
		}
	}
}

func TestInside(t *testing.T) {
	const root = `\\wsl.localhost\Ubuntu\home\minji\SharePoint`
	for _, one := range []struct {
		window, rest string
		is           bool
	}{
		{root, "", true},
		{root + `\Finance\Documents\3분기 보고`, "Finance/Documents/3분기 보고", true},
		{`\\wsl$\ubuntu\home\minji\SharePoint\Finance`, "Finance", true},
		{`\\WSL.LOCALHOST\Ubuntu\home\minji\SharePoint\`, "", true},
		{`\\wsl.localhost\Ubuntu\home\minji`, "", false},
		{`\\wsl.localhost\Ubuntu\home\minji\SharePoint 2`, "", false},
		{`\\wsl.localhost\Ubuntu\home\minji\sharepoint\Finance`, "", false},
		{`\\wsl.localhost\Debian\home\minji\SharePoint`, "", false},
		{`\\server\Ubuntu\home\minji\SharePoint`, "", false},
		{`C:\Users`, "", false}, {`\\`, "", false}, {"", "", false},
	} {
		if rest, is := Inside(root, one.window); rest != one.rest || is != one.is {
			t.Errorf("%s: %q %v", one.window, rest, is)
		}
	}
}

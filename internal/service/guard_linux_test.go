package service

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// TestGiveWhileTheDiskHangs ends a service that hangs because its disk does. The log is on that disk too. A pipe that nobody reads stands for
// it: whoever opens that to write waits, as for a share whose server is away.
func TestGiveWhileTheDiskHangs(t *testing.T) {
	if at := os.Getenv("SPOONDRIVE_TEST_GIVE"); at != "" {
		os.Stdout.WriteString("gives up\n")
		(&service{log: OpenLog(at)}).give()
		return
	}
	t.Parallel()
	at := filepath.Join(t.TempDir(), "log")
	if err := syscall.Mkfifo(at, 0o600); err != nil {
		t.Fatal(err)
	}
	c := exec.Command(os.Args[0], "-test.run=^TestGiveWhileTheDiskHangs$")
	c.Env = append(os.Environ(), "SPOONDRIVE_TEST_GIVE="+at)
	out, err := c.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	if line, _ := bufio.NewReader(out).ReadString('\n'); line != "gives up\n" {
		t.Fatalf("it said %q", line)
	}
	over := make(chan error, 1)
	go func() { over <- c.Wait() }()
	select {
	case <-over:
		if code := c.ProcessState.ExitCode(); code != 1 {
			t.Errorf("it ended with %d", code)
		}
	case <-time.After(30 * time.Second):
		_ = c.Process.Kill()
		t.Error("it is still there")
	}
}

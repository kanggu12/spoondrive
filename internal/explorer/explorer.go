// Package explorer talks to the Explorer of Windows about folders that Windows itself hears nothing of: those of a Linux on it, WSL.
package explorer

import (
	"bufio"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/kanggu12/spoondrive/internal/signin"
	"github.com/kanggu12/spoondrive/internal/system"
)

// starting is how long a busy Windows may take to start the helper, and answering how long that one may take for an answer.
const starting, answering = 40 * time.Second, 10 * time.Second

//go:embed explorer.ps1
var script string

// Explorer is the helper on Windows while it runs. It has no window, and ends with this program.
type Explorer struct {
	c     *exec.Cmd
	in    io.WriteCloser
	lines chan string
	// mu is held from a question to its answer.
	mu sync.Mutex
}

// is starts the helper. Tests have another one.
var is = func() *exec.Cmd { return signin.PowerShell(script) }

// Start starts the helper.
func Start() (*Explorer, error) {
	c := is()
	system.Apart(c)
	in, err := c.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := c.StdoutPipe()
	if err != nil {
		return nil, err
	}
	var said strings.Builder
	c.Stderr = &said
	c.WaitDelay = 2 * time.Second
	if err := c.Start(); err != nil {
		return nil, err
	}
	e := &Explorer{c: c, in: in, lines: make(chan string, 1)}
	go func() {
		defer close(e.lines)
		all := bufio.NewScanner(out)
		// Many windows can have long paths.
		all.Buffer(nil, 1<<20)
		for all.Scan() {
			e.lines <- strings.TrimSpace(all.Text())
		}
	}()
	line, err := e.next(starting)
	if err == nil && line != "ready" {
		err = fmt.Errorf("it said %q", line)
	}
	if err != nil {
		e.Close()
		return nil, err
	}
	return e, nil
}

// next returns the next line that it writes.
func (e *Explorer) next(most time.Duration) (string, error) {
	late := time.NewTimer(most)
	defer late.Stop()
	select {
	case line, more := <-e.lines:
		if !more {
			return "", io.ErrUnexpectedEOF
		}
		return line, nil
	case <-late.C:
		return "", errors.New("Windows does not answer")
	}
}

// ask says one line and returns the answer.
func (e *Explorer) ask(line string) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, err := io.WriteString(e.in, line+"\n"); err != nil {
		return "", err
	}
	return e.next(answering)
}

// Windows returns the folders that Explorer shows and that have no letter, as it writes them.
func (e *Explorer) Windows() (all []string, err error) {
	line, err := e.ask("windows")
	if err != nil {
		return nil, err
	}
	return all, json.Unmarshal([]byte(line), &all)
}

// Again has the windows that show a folder read it once more. at is what Windows said for it. They keep what is selected and where one was.
func (e *Explorer) Again(at string) error {
	if strings.ContainsAny(at, "\r\n") {
		// No name has that, and the helper would read a second line.
		return errors.New("a path of Windows is one line")
	}
	line, err := e.ask("again " + at)
	if err == nil && line != "told" {
		err = fmt.Errorf("it said %q", line)
	}
	return err
}

// Close ends the helper. It is not to be used after that.
func (e *Explorer) Close() {
	// It reads until the end of its input. A signal would reach only what stands for it on this side.
	e.in.Close()
	go func() {
		for range e.lines {
		}
		_ = e.c.Wait()
	}()
}

// Inside says where a folder of a window is in a folder of this Linux. root is what Windows calls that one.
func Inside(root, window string) (rest string, is bool) {
	names := func(p string) []string { return strings.Split(strings.Trim(p, `\`), `\`) }
	have, want := names(window), names(root)
	// WSL has two names for itself on Windows.
	if len(have) < len(want) || !strings.HasPrefix(window, `\\`) || !ofWSL(have[0]) || !ofWSL(want[0]) || !strings.EqualFold(have[1], want[1]) {
		return "", false
	}
	for i := 2; i < len(want); i++ {
		// Linux tells names apart that have other capitals.
		if have[i] != want[i] {
			return "", false
		}
	}
	return strings.Join(have[len(want):], "/"), true
}

func ofWSL(server string) bool {
	return strings.EqualFold(server, "wsl.localhost") || strings.EqualFold(server, "wsl$")
}

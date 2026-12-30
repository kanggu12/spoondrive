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
const starting = 40 * time.Second

var answering = 10 * time.Second

// moment is how long the last words of a helper may take that has ended.
const moment = 200 * time.Millisecond

var (
	errSilent = errors.New("Windows does not answer")
	errEnded  = errors.New("the helper on Windows has ended")
)

//go:embed explorer.ps1
var script string

// Explorer is the helper on Windows while it runs. It has no window, and ends with this program.
type Explorer struct {
	c     *exec.Cmd
	in    io.WriteCloser
	lines chan string
	// mu is held from a question to its answer.
	mu sync.Mutex
	// lost is why it is of no use any more. An answer that comes too late would be taken for the one to the next question.
	lost error
}

// complaint is what the helper writes when it fails. It can write for as long as it runs, and only the start of that is kept.
type complaint struct {
	mu  sync.Mutex
	all []byte
}

func (c *complaint) Write(b []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.all = append(c.all, b[:min(len(b), 4096-len(c.all))]...)
	return len(b), nil
}

// with adds the first line of it to an error.
func (c *complaint) with(err error) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	line, _, _ := strings.Cut(strings.TrimSpace(strings.ToValidUTF8(string(c.all), "?")), "\n")
	switch {
	case line == "":
		return err
	case strings.HasPrefix(line, "#<"):
		// PowerShell itself did not get far enough for words of ours.
		return fmt.Errorf("%w: PowerShell does not run the helper", err)
	}
	return fmt.Errorf("%w: %s", err, strings.TrimSpace(line))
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
	said := new(complaint)
	c.Stderr = said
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
		// What it says on its way out can come a moment after its end.
		time.Sleep(moment)
		e.Close()
		return nil, said.with(err)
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
			return "", errEnded
		}
		return line, nil
	case <-late.C:
		return "", errSilent
	}
}

// ask says one line and returns the answer.
func (e *Explorer) ask(line string) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.lost == nil {
		_, e.lost = io.WriteString(e.in, line+"\n")
	}
	if e.lost != nil {
		return "", e.lost
	}
	answer, err := e.next(answering)
	e.lost = err
	return answer, err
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

// Goes takes the windows that show a folder to another one. at is what Windows said for it.
func (e *Explorer) Goes(at, to string) error {
	if strings.ContainsAny(at+to, "\r\n\t") {
		return errors.New("a path of Windows is one line")
	}
	line, err := e.ask("goes " + at + "\t" + to)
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

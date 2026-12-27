package cli

import (
	"context"
	"fmt"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

// keyboard reads the terminal, a piece at a time and only when somebody waits for one. Another
// program that this one starts, such as sudo, can read it in between.
type keyboard struct {
	want chan struct{}
	got  chan string
	// waiting is whether a piece was asked for and has not come.
	waiting bool
}

// hear asks for the next piece, and returns where it comes. It is closed when there is no more.
func (a *app) hear() <-chan string {
	if a.keys == nil {
		// One for all: a second reader would take from the first.
		k := &keyboard{want: make(chan struct{}, 1), got: make(chan string)}
		a.keys = k
		go func(from *os.File) {
			defer close(k.got)
			buf := make([]byte, 4096)
			for range k.want {
				n, err := from.Read(buf)
				if err != nil {
					return
				}
				k.got <- string(buf[:n])
			}
		}(a.stdin)
	}
	if !a.keys.waiting {
		a.keys.waiting = true
		a.keys.want <- struct{}{}
	}
	return a.keys.got
}

// asks says whether somebody is there who can answer a question.
func (a *app) asks() bool {
	return a.live && !a.alone && !a.has("json") && a.stdin != nil && isTerminal(a.stdin)
}

// ask writes a question and returns the line that somebody types. There is none after Ctrl-D and
// after Ctrl-C.
func (a *app) ask(question string) (line string, ok bool) {
	a.finish()
	// What was typed before the question is no answer to it: one Enter too many, or the end of what was
	// pasted.
	_ = unix.IoctlSetInt(int(a.stdin.Fd()), unix.TCFLSH, unix.TCIFLUSH)
	for stale := true; stale; {
		select {
		case _, stale = <-a.hear():
			a.keys.waiting = false
		default:
			stale = false
		}
	}
	fmt.Fprint(a.out, question+" ")
	for !strings.Contains(line, "\n") {
		select {
		case piece, more := <-a.hear():
			a.keys.waiting = false
			if line += piece; !more {
				a.say("")
				return "", false
			}
		case <-a.ctx.Done():
			a.say("")
			return "", false
		}
	}
	line, _, _ = strings.Cut(line, "\n")
	return strings.TrimSpace(clean(line)), true
}

// agree asks a question that Enter answers with yes, or with no.
func (a *app) agree(question string, enter bool) bool {
	hint := " [y/N]"
	if enter {
		hint = " [Y/n]"
	}
	for {
		line, ok := a.ask(question + a.paint(dim, hint))
		switch strings.ToLower(line) {
		case "":
			return ok && enter
		case "y", "yes":
			return true
		case "n", "no":
			return false
		}
	}
}

// stopped says whether somebody pressed Ctrl-C.
func (a *app) stopped() bool { return a.ctx.Err() == context.Canceled }

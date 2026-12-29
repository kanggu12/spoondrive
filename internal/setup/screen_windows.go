package setup

import (
	"fmt"
	"os"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/kanggu12/spoondrive/internal/system"
)

// The colours of the program, which goes on in the same window.
const (
	bold  = "1"
	dim   = "2"
	red   = "31"
	green = "32"
)

// screen writes to a window, or plainly to a file or another program.
type screen struct {
	live, colour bool
	// old is whether this is a console whose font has few signs.
	old bool
	// open is whether a line stands there that goes away.
	open bool
}

func newScreen(out *os.File) *screen {
	_, live := system.Columns(out)
	return &screen{live: live, colour: live && os.Getenv("NO_COLOR") == "", old: os.Getenv("WT_SESSION") == ""}
}

func (s *screen) paint(colour, text string) string {
	if !s.colour {
		return text
	}
	return "\x1b[" + colour + "m" + text + "\x1b[0m"
}

func (s *screen) say(format string, args ...any) {
	s.erase()
	fmt.Printf(format+"\n", args...)
}

// in moves a line to where those of the program stand.
func (s *screen) in(text string) string {
	if s.live {
		return "  " + text
	}
	return text
}

// wait says what goes on. The next line takes its place.
func (s *screen) wait(text string) {
	if s.live {
		fmt.Print("  " + s.paint(dim, text+" ..."))
		s.open = true
	}
}

func (s *screen) erase() {
	if s.open {
		fmt.Print("\r\x1b[K")
		s.open = false
	}
}

// did says that something is done.
func (s *screen) did(text string) {
	if !s.live {
		s.say("%s", text)
		return
	}
	tick := "✓"
	if s.old {
		tick = "√"
	}
	s.say("  %s %s", s.paint(green, tick), text)
}

// not says why something cannot be.
func (s *screen) not(text string) {
	s.erase()
	if !s.live {
		fmt.Fprintln(os.Stderr, "spoondrive setup:", text)
		return
	}
	// Windows says some of them in the language of the person.
	first, size := utf8.DecodeRuneInString(text)
	s.say("\n  %s %s", s.paint(red, "×"), string(unicode.ToUpper(first))+text[size:])
}

// ask returns the line that somebody types. There is none after Ctrl-C.
func (s *setup) ask(question string) (line string, ok bool) {
	s.erase()
	if s.ctx.Err() != nil {
		return "", false
	}
	// What was typed before the question is no answer to it.
	system.Forget(os.Stdin)
	fmt.Print(question + " ")
	got := make(chan string, 1)
	go func() {
		defer close(got)
		buf, text := make([]byte, 1024), ""
		for !strings.Contains(text, "\n") {
			n, err := os.Stdin.Read(buf)
			if err != nil {
				return
			}
			text += string(buf[:n])
		}
		got <- text
	}()
	select {
	case line, ok = <-got:
	case <-s.ctx.Done():
	}
	if !ok {
		fmt.Println()
	}
	return strings.TrimSpace(line), ok
}

// enter waits for the Enter key.
func (s *setup) enter(question string) bool { _, ok := s.ask(question); return ok }

// agree asks a question that Enter answers with no.
func (s *setup) agree(question string) bool {
	line, _ := s.ask(question + s.paint(dim, " [y/N]"))
	return strings.EqualFold(line, "y") || strings.EqualFold(line, "yes")
}

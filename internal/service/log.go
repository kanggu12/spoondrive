package service

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"
)

// logSize is how large the log gets before it starts anew. The one before it is kept, so that the
// two together never take more than twice this.
const logSize = 1 << 20

// LogTime is how a line of the log begins. Two spaces and the text follow.
const LogTime = "2006-01-02 15:04:05"

// Log is the file that says what happened, one line for each thing.
type Log struct {
	path string
	// Out gets every line too. It is for a service that somebody watches.
	Out io.Writer

	mu sync.Mutex
	// said remembers when a line was written last, because a program that fails tries again and again.
	said map[string]time.Time
	// over is whether the service has ended.
	over bool
}

// end lets nothing more be written. Reads can still fail while the service ends, and a line about them would
// bring back a file that somebody deletes next.
func (l *Log) end() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.over = true
}

// OpenLog makes the way to a log.
func OpenLog(path string) *Log { return &Log{path: path, said: map[string]time.Time{}} }

// Say writes a line. A log that cannot be written stops nothing.
func (l *Log) Say(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.write(time.Now(), fmt.Sprintf(format, args...))
}

// Again writes a line that may come many times over, and leaves it out when it was there in the
// last minute.
func (l *Log) Again(format string, args ...any) {
	text := fmt.Sprintf(format, args...)
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if now.Sub(l.said[text]) < time.Minute {
		return
	}
	// What was said long ago is forgotten, so that this does not grow with every file name.
	for t, at := range l.said {
		if now.Sub(at) >= time.Minute {
			delete(l.said, t)
		}
	}
	l.said[text] = now
	l.write(now, text)
}

// write adds a line to the file. mu is held.
func (l *Log) write(now time.Time, text string) {
	if l.over {
		return
	}
	// One line stays one line, and a file name with orders for a terminal in it gives none.
	text = now.Format(LogTime) + "  " + strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, text) + "\n"
	if l.Out != nil {
		_, _ = io.WriteString(l.Out, text)
	}
	if err := os.MkdirAll(filepath.Dir(l.path), 0o700); err != nil {
		return
	}
	if i, err := os.Stat(l.path); err == nil && i.Size() > logSize {
		_ = os.Rename(l.path, l.path+".1")
	}
	// The names of files are nobody else's business.
	f, err := os.OpenFile(l.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.WriteString(text)
}

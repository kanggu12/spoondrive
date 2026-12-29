package system

import (
	"fmt"
	"path"
	"runtime"
	"strings"
)

// Fault is an error of spoondrive itself, a panic, with the places in its code that led there. A line of the log is all that anybody has
// of it later.
type Fault struct {
	why any
	at  []string
}

// Caught makes one of what recover returned. It has to be called while the function that has recovered still runs, since the places
// are gone after that.
func Caught(why any) *Fault {
	f := &Fault{why: why}
	callers := make([]uintptr, 64)
	frames := runtime.CallersFrames(callers[:runtime.Callers(2, callers)])
	for more := true; more && len(f.at) < 6; {
		var one runtime.Frame
		one, more = frames.Next()
		if one.Function == "runtime.gopanic" {
			// Everything up to here is only about catching it.
			f.at = nil
			continue
		}
		if _, name, ours := strings.Cut(one.Function, "kanggu12/spoondrive/"); ours {
			f.at = append(f.at, fmt.Sprintf("%s %s:%d", path.Base(name), path.Base(one.File), one.Line))
		}
	}
	return f
}

func (f *Fault) Error() string {
	return fmt.Sprintf("an error in spoondrive itself: %v, at %s", f.why, strings.Join(f.at, ", "))
}

package service

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/notice"
)

// waiting is a drive in which these files are not on SharePoint yet.
type waiting []drive.Change

func (w waiting) Changes() []drive.Change { return w }

// TestTroubleThatIsOver hears of files that SharePoint has by the time when somebody can be told.
func TestTroubleThatIsOver(t *testing.T) {
	in := waiting{{Path: "a.txt", Why: "no room"}, {Path: "again.txt"}}
	is := func(p, kept string) trouble {
		return trouble{drive.Trouble{Path: p, Kept: kept, Why: "no room"}, in, "Finance/Documents"}
	}
	var got []string
	for _, one := range new(service).still([]trouble{is("a.txt", ""), is("sent.txt", ""), is("again.txt", ""), is("Plan.txt", "Plan (conflict).txt")}) {
		got = append(got, one.Path)
	}
	if want := "Finance/Documents/a.txt Finance/Documents/Plan.txt"; strings.Join(got, " ") != want {
		t.Errorf("%q, want %q", got, want)
	}
}

// TestOneNotificationForMuchTrouble copies a folder into a site without room, and another one a little later.
func TestOneNotificationForMuchTrouble(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		out := &strings.Builder{}
		s := &service{log: &Log{Out: out}, troubles: &troubles{wake: make(chan struct{}, 1)}}
		var shown []string
		began := time.Now()
		var answer atomic.Pointer[string]
		show := func(ctx context.Context, all []drive.Trouble) error {
			names := time.Since(began).String()
			for _, one := range all {
				names += " " + one.Path
			}
			shown = append(shown, names)
			if len(shown) == 2 {
				// This one stays until its time is over.
				<-ctx.Done()
				return ctx.Err()
			}
			switch why := answer.Load(); {
			case why == nil:
				return nil
			case *why == "":
				return notice.ErrNowhere
			default:
				return errors.New(*why)
			}
		}
		ctx, stop := context.WithCancel(t.Context())
		ended := make(chan struct{})
		go func() { defer close(ended); s.warn(ctx, show) }()
		add := func(names ...string) {
			for _, name := range names {
				s.troubles.add(nil, "Finance/Documents", drive.Trouble{Path: name, Kept: name + " (2)"})
			}
		}
		add("a", "b")
		time.Sleep(time.Second)
		add("c")
		time.Sleep(time.Minute)
		add("d")
		time.Sleep(time.Minute)
		add("e", "f")
		time.Sleep(time.Hour)
		answer.Store(new(""))
		add("g")
		time.Sleep(time.Hour)
		answer.Store(new("notify-send is not installed"))
		add("h")
		time.Sleep(time.Hour)
		add("i")
		time.Sleep(time.Hour)
		stop()
		<-ended
		want := []string{"3s Finance/Documents/a Finance/Documents/b Finance/Documents/c", "10m6s Finance/Documents/d Finance/Documents/e Finance/Documents/f",
			"1h2m4s Finance/Documents/g", "2h2m4s Finance/Documents/h", "3h2m4s Finance/Documents/i"}
		if got := strings.Join(shown, "\n"); got != strings.Join(want, "\n") {
			t.Errorf("%s\nwant\n%s", got, strings.Join(want, "\n"))
		}
		// Why nobody was told is in the log once, and a computer without a desktop is no reason to say anything.
		if n := strings.Count(out.String(), "\n"); n != 1 || !strings.Contains(out.String(), "notify-send is not installed") {
			t.Errorf("%s", out)
		}
	})
}

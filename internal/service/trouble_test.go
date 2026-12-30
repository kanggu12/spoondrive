package service

import (
	"context"
	"errors"
	"path"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kanggu12/spoondrive/internal/config"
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
	for _, one := range new(service).still(t.Context(), []trouble{is("a.txt", ""), is("sent.txt", ""), is("again.txt", ""), is("Plan.txt", "Plan (conflict).txt")}) {
		got = append(got, one.Path)
	}
	if want := "Finance/Documents/a.txt Finance/Documents/Plan.txt"; strings.Join(got, " ") != want {
		t.Errorf("%q, want %q", got, want)
	}
}

// opened is a drive in which a person has opened one folder.
type opened struct {
	waiting
	folder string
}

func (o opened) Holds(p string) bool { return p == o.folder }

// TestTypedAlready has a person open a folder with its new name right before they would hear that they can do that.
func TestTypedAlready(t *testing.T) {
	news := drive.Trouble{Path: "Work", To: "Work 2027", Closed: true, Stuck: true}
	for folder, want := range map[string]int{"Work": 1, "Work 2027": 0} {
		if got := new(service).still(t.Context(), []trouble{{news, opened{folder: folder}, "Finance/Documents"}}); len(got) != want {
			t.Errorf("with %s open: %+v", folder, got)
		}
	}
}

// TestEachNotificationSaysOneThing has several kinds of trouble at once.
func TestEachNotificationSaysOneThing(t *testing.T) {
	s := new(service)
	off, braked := trouble{drive.Trouble{Path: "Plans", Off: true}, waiting{}, "Finance/Documents"}, trouble{drive.Trouble{Path: "Finance/Documents/Plans", Braked: true}, nil, ""}
	all := []trouble{off, {drive.Trouble{Path: "a.txt", Stays: "in use"}, waiting{}, "Finance/Documents"}, braked,
		{drive.Trouble{Path: "b.txt", Stays: "it is there already", Move: true}, waiting{}, "Finance/Documents"}, {drive.Trouble{Path: "c.txt", Kept: "c (conflict).txt"}, waiting{}, "Finance/Documents"}}
	said := func() (got []string) {
		some := [kinds]string{}
		for _, one := range s.still(t.Context(), all) {
			some[kind(one)] += one.Path
		}
		return slices.DeleteFunc(some[:], func(one string) bool { return one == "" })
	}
	if got, want := strings.Join(said(), " "), "Finance/Documents/Plans Finance/Documents/Plans Finance/Documents/b.txt Finance/Documents/a.txt Finance/Documents/c.txt"; got != want {
		t.Errorf("%s\nwant %s", got, want)
	}
	// Once the brake has stopped all of it, that is what to hear, and not each folder in which it is off now.
	s.config.Braked = time.Now()
	if got := said(); len(got) != 4 {
		t.Errorf("with the brake on: %q", got)
	}
}

// TestPlacesThatShowUpTwice has a library on, and a folder of it as another one.
func TestPlacesThatShowUpTwice(t *testing.T) {
	s := new(service)
	whole := config.Library{Name: "Finance/Documents", Host: "contoso.sharepoint.com", Root: "/sites/finance/Shared Documents"}
	part := config.Library{Name: "Plans/Documents", Host: "contoso.sharepoint.com", Root: "/sites/finance/Shared Documents/Plans/2027"}
	other := config.Library{Name: "Design/Documents", Host: "contoso.sharepoint.com", Root: "/sites/design/Shared Documents"}
	if at := s.elsewhere(whole, "Plans"); at != "" {
		t.Errorf("before anything is on: %q", at)
	}
	s.shelves.Store(&[]shelf{{whole, nil}, {part, nil}, {other, nil}})
	for _, one := range []struct {
		in       config.Library
		p, where string
	}{
		{whole, "Plans", "Plans/Documents"}, {whole, "plans/2027", "Plans/Documents"}, {whole, "Plans/2027/May.docx", "Plans/Documents/may.docx"}, {whole, "Plans/2028", ""},
		{whole, "Plan", ""}, {part, "May.docx", "Finance/Documents/plans/2027/may.docx"}, {other, "Plans", ""},
	} {
		if at := s.elsewhere(one.in, one.p); at != one.where {
			t.Errorf("%s in %s: %q, want %q", one.p, one.in.Name, at, one.where)
		}
	}
}

// TestOneNotificationForMuchTrouble copies a folder into a site without room, and another one a little later.
func TestOneNotificationForMuchTrouble(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		out := &strings.Builder{}
		s := &service{log: &Log{Out: out}, troubles: newTroubles()}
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
				s.troubles.add(new(drive.Drive), "Finance/Documents", drive.Trouble{Path: name, Kept: name + " (2)"})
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

// TestNeitherWaitsForTheOther has somebody open a document that is open elsewhere, and something go wrong right before or after that.
func TestNeitherWaitsForTheOther(t *testing.T) {
	open, wrong := drive.Trouble{Path: "Report.docx", By: "Sora Lee"}, drive.Trouble{Path: "Plan.docx", Kept: "Plan (2).docx"}
	for _, both := range [][]drive.Trouble{{open, wrong}, {wrong, open}} {
		synctest.Test(t, func(t *testing.T) {
			s := &service{log: &Log{Out: &strings.Builder{}}, troubles: newTroubles()}
			var mu sync.Mutex
			var shown []string
			began := time.Now()
			show := func(ctx context.Context, all []drive.Trouble) error {
				mu.Lock()
				for _, one := range all {
					shown = append(shown, time.Since(began).String()+" "+path.Base(one.Path))
				}
				mu.Unlock()
				// Nobody touches it.
				<-ctx.Done()
				return ctx.Err()
			}
			ctx, stop := context.WithCancel(t.Context())
			ended := make(chan struct{})
			go func() { defer close(ended); s.warn(ctx, show) }()
			s.troubles.add(new(drive.Drive), "Finance/Documents", both[0])
			time.Sleep(10 * time.Second)
			s.troubles.add(new(drive.Drive), "Finance/Documents", both[1])
			time.Sleep(time.Minute)
			another := open
			another.Path = "Numbers.xlsx"
			s.troubles.add(new(drive.Drive), "Finance/Documents", another)
			time.Sleep(time.Hour)
			stop()
			<-ended
			want := []string{"3s " + both[0].Path, "13s " + both[1].Path, "1m13s Numbers.xlsx"}
			if !slices.Equal(shown, want) {
				t.Errorf("%q, want %q", shown, want)
			}
		})
	}
}

// TestALittleTroubleDoesNotHideMore has a program delete where that is not on, which is no harm, and somebody else change a file after it.
func TestALittleTroubleDoesNotHideMore(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &service{log: &Log{Out: &strings.Builder{}}, troubles: newTroubles()}
		var mu sync.Mutex
		var shown []string
		began := time.Now()
		show := func(_ context.Context, all []drive.Trouble) error {
			mu.Lock()
			defer mu.Unlock()
			for _, one := range all {
				shown = append(shown, time.Since(began).String()+" "+path.Base(one.Path))
			}
			return nil
		}
		ctx, stop := context.WithCancel(t.Context())
		ended := make(chan struct{})
		go func() { defer close(ended); s.warn(ctx, show) }()
		for i, one := range []drive.Trouble{{Path: "Plans", Off: true}, {Path: "Plan.docx", Kept: "Plan (2).docx"}, {Path: "May.docx", Stays: "in use"}, {Path: "June.docx", Stays: "in use"}} {
			time.Sleep(time.Duration(i) * time.Minute)
			s.troubles.add(new(drive.Drive), "Finance/Documents", one)
		}
		time.Sleep(time.Hour)
		stop()
		<-ended
		// Only the last one is of a kind that somebody has heard of a moment ago.
		if want := []string{"3s Plans", "1m3s Plan.docx", "3m3s May.docx", "13m6s June.docx"}; !slices.Equal(shown, want) {
			t.Errorf("%q, want %q", shown, want)
		}
	})
}

// TestWithin has several libraries put something on the disk at the end, and the disk of one hangs.
func TestWithin(t *testing.T) {
	for _, hangs := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			var done atomic.Int32
			stuck := make(chan struct{})
			slow := func() { time.Sleep(time.Second); done.Add(1) }
			all := []func(){slow, slow, slow}
			want := time.Second
			if hangs {
				all, want = append(all, func() { <-stuck }), mostKeeping
			}
			began := time.Now()
			within(mostKeeping, all)
			if took := time.Since(began); took != want || done.Load() != 3 {
				t.Errorf("it took %s and not %s, and %d of 3 are done", took, want, done.Load())
			}
			close(stuck)
		})
	}
}

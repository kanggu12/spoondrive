package drive

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// office is a cabinet that says who has a file open.
type office struct {
	*cabinet
	mu sync.Mutex
	// by are those who have one open, and asked is how often somebody wanted to know.
	by    map[string]Holder
	asked int
	fails error
}

func (o *office) Holder(_ context.Context, p string) (Holder, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.asked++
	return o.by[p], o.fails
}

func (o *office) set(change func()) { o.mu.Lock(); defer o.mu.Unlock(); change() }

// inOffice has a drive with such a cabinet. heard returns what a person was told since the last time.
func inOffice(t *testing.T) (c *office, d *Drive, heard func() []Trouble) {
	t.Helper()
	c = &office{cabinet: newCabinet(), by: map[string]Holder{}}
	d = New(c, NewMemory(1<<20), nil, "x")
	var mu sync.Mutex
	var all []Trouble
	d.Trouble = func(one Trouble) { mu.Lock(); all = append(all, one); mu.Unlock() }
	if err := d.Allow([]string{"open"}, t.TempDir(), t.Logf); err != nil {
		t.Fatal(err)
	}
	return c, d, func() []Trouble { mu.Lock(); defer mu.Unlock(); was := all; all = nil; return was }
}

func TestDocumentOf(t *testing.T) {
	for _, c := range []struct {
		beside, document string
		is               bool
	}{
		{"~$Plan.xlsx", "Plan.xlsx", true}, {"~$plan.XLSX", "Plan.xlsx", true}, {"~$Plan.docx", "Plan.docx", true},
		{"~$port 2027.docx", "Report 2027.docx", true}, {"~$eports.docx", "Reports.docx", true}, {"~$최종.docx", "보고최종.docx", true},
		{".~lock.Plan.ods#", "Plan.ods", true}, {".~lock.보고서.odt#", "보고서.odt", true},
		// Only Word leaves letters out.
		{"~$port 2027.xlsx", "Report 2027.xlsx", false}, {"~$ort 2027.docx", "Report 2027.docx", false},
		{"~$Plan.docx", "Plan.xlsx", false}, {"~$Plan.docx", "Plan 2.docx", false}, {".~lock.Plan.ods#", "An.ods", false}, {"~$", "a", false}, {"~$x", "", false},
	} {
		if is := documentOf(c.beside, c.document); is != c.is {
			t.Errorf("%s and %s: %v", c.beside, c.document, is)
		}
	}
}

// TestSomebodyElseIsInTheDocument opens documents as Office does, while others have them open already.
func TestSomebodyElseIsInTheDocument(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, d, heard := inOffice(t)
		defer finish(t, d)
		for _, name := range []string{"Report 2027.docx", "Numbers.xlsx", "ab same.docx", "cd same.docx", "Mine.pptx", "Free.docx"} {
			c.save("open/"+name, "one")
		}
		c.set(func() {
			for _, name := range []string{"Report 2027.docx", "Numbers.xlsx", "ab same.docx"} {
				c.by["open/"+name] = Holder{Name: "Sora Lee"}
			}
			c.by["open/Mine.pptx"] = Holder{Name: "Minji Kim", Me: true}
		})
		opens := func(name string) []Trouble {
			t.Helper()
			f := create(t, d, "open/"+name, "x")
			synctest.Wait()
			shut(t, f)
			return heard()
		}
		if got := opens("~$port 2027.docx"); !slices.Equal(got, []Trouble{{Path: "open/Report 2027.docx", By: "Sora Lee"}}) {
			t.Errorf("Word: %+v", got)
		}
		if got := opens(".~lock.Numbers.xlsx#"); !slices.Equal(got, []Trouble{{Path: "open/Numbers.xlsx", By: "Sora Lee"}}) {
			t.Errorf("LibreOffice: %+v", got)
		}
		// Once is enough, also when another program opens it.
		asked := c.asked
		if got := opens("~$Numbers.xlsx"); len(got) != 0 || c.asked != asked {
			t.Errorf("Excel, a moment later: %+v, and %d questions", got, c.asked-asked)
		}
		for what, name := range map[string]string{"two could be meant": "~$ same.docx", "it is the same person": "~$Mine.pptx", "nobody has it": "~$Free.docx", "there is none": "~$None.docx", "it is no such name": "Report.docx"} {
			if got := opens(name); len(got) != 0 {
				t.Errorf("%s: %+v", what, got)
			}
		}
		c.set(func() { c.fails = ErrOffline; c.by["open/Free.docx"] = Holder{Name: "Sora Lee"} })
		if got := opens(".~lock.Free.docx#"); len(got) != 0 {
			t.Errorf("the server does not answer: %+v", got)
		}
		time.Sleep(saidFor + time.Minute)
		c.set(func() { c.fails = nil })
		if got := opens(".~lock.Report 2027.docx#"); len(got) != 1 {
			t.Errorf("a long time later: %+v", got)
		}
	})
}

// TestItWaitsForSomebodyWithAName saves files that others have open.
func TestItWaitsForSomebodyWithAName(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, d, heard := inOffice(t)
		defer finish(t, d)
		c.with(func() {
			c.fail = func(what, _ string) error {
				if what == "put" {
					return ErrLocked
				}
				return nil
			}
		})
		c.set(func() {
			c.by["open/hers.txt"] = Holder{Name: "Sora Lee"}
			c.by["open/mine.txt"] = Holder{Name: "Minji Kim", Me: true}
		})
		for _, name := range []string{"hers", "mine", "whose"} {
			shut(t, create(t, d, "open/"+name+".txt", "x"))
		}
		time.Sleep(time.Minute)
		why := func(p string) string {
			for _, one := range d.Changes() {
				if one.Path == p {
					return one.Why
				}
			}
			return "it does not wait"
		}
		for p, want := range map[string]string{"open/hers.txt": "Sora Lee has it open", "open/mine.txt": "you have it open somewhere else", "open/whose.txt": "somebody else has it open"} {
			if got := why(p); got != want {
				t.Errorf("%s: %s", p, got)
			}
		}
		if got := heard(); len(got) != 0 {
			t.Errorf("after a minute: %+v", got)
		}
		time.Sleep(2 * time.Minute)
		if got := heard(); !slices.Equal(got, []Trouble{{Path: "open/hers.txt", Why: "Sora Lee has it open"}}) {
			t.Errorf("after three minutes: %+v", got)
		}
		// Another person has it now, and nobody asks each time.
		c.set(func() { c.by["open/hers.txt"] = Holder{Name: "이소라"}; c.asked = 0 })
		time.Sleep(9 * time.Minute)
		if got := why("open/hers.txt"); got != "이소라 has it open" {
			t.Errorf("later: %s", got)
		}
		// One without a name is asked for each time.
		if c.asked > 25 {
			t.Errorf("there were %d questions in nine minutes", c.asked)
		}
		if got := heard(); len(got) != 2 {
			t.Errorf("after twelve minutes: %+v", got)
		}
		c.with(func() { c.fail = nil })
		time.Sleep(time.Minute)
		if left := d.Changes(); len(left) != 0 {
			t.Errorf("all have closed them, and %+v waits", left)
		}
	})
}

// TestWhoKeepsItFromGoing deletes and moves files that are open elsewhere. Whoever has them can be the same person, in another window.
func TestWhoKeepsItFromGoing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, d, heard := inOffice(t)
		defer finish(t, d)
		d.Brake = &counter{}
		d.AllowDeleting([]string{"open"})
		for _, name := range []string{"hers", "mine", "whose"} {
			c.save("open/"+name+".txt", "one")
		}
		c.with(func() {
			c.folders["open/in"] = true
			c.fail = func(what, _ string) error {
				if strings.HasPrefix(what, "recycle") || strings.HasPrefix(what, "move") {
					return ErrLocked
				}
				return nil
			}
		})
		c.set(func() {
			c.by["open/hers.txt"] = Holder{Name: "Sora Lee"}
			c.by["open/mine.txt"] = Holder{Name: "Minji Kim", Me: true}
		})
		for name, want := range map[string]string{"hers": "Sora Lee has it open", "mine": "you have it open somewhere else", "whose": "somebody else has it open"} {
			p := "open/" + name + ".txt"
			for what, err := range map[string]error{"delete": d.Remove(t.Context(), p, nil), "move": d.Rename(t.Context(), p, "open/in/"+name+".txt", false)} {
				if !errors.Is(err, ErrLocked) || err.Error() != want {
					t.Errorf("%s %s: %v, want %s", what, p, err, want)
				}
			}
			if _, err := d.Lookup(t.Context(), p); err != nil {
				t.Errorf("%s: %v", p, err)
			}
		}
		// A file that has the name of a backup only here has its own on the server, and one that an editor deletes goes after the new one.
		by := By(t.Context(), 7)
		if err := d.Rename(by, "open/mine.txt", "open/mine.bak", false); err != nil {
			t.Fatal(err)
		}
		if err := d.Remove(by, "open/mine.bak", nil); !errors.Is(err, ErrLocked) || err.Error() != "you have it open somewhere else" {
			t.Errorf("a backup: %v", err)
		}
		heard()
		f, err := d.Create(by, "open/new.tmp", true)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteAt(by, []byte("two"), 0); err != nil {
			t.Fatal(err)
		}
		shut(t, f)
		if err := errors.Join(d.Remove(by, "open/hers.txt", nil), d.Rename(by, "open/new.tmp", "open/Other.txt", false)); err != nil {
			t.Fatal(err)
		}
		time.Sleep(3 * time.Minute)
		why := map[string]string{}
		for _, one := range heard() {
			why[one.Path] = one.Stays
		}
		if want := map[string]string{"open/hers.txt": "Sora Lee has it open", "open/mine.txt": "you have it open somewhere else"}; !maps.Equal(why, want) {
			t.Errorf("an editor and a backup: %v", why)
		}
		// Nobody has a folder open, and so nobody is asked.
		c.set(func() { c.asked = 0 })
		if err := d.Rename(t.Context(), "open/in", "open/out", false); !errors.Is(err, ErrLocked) {
			t.Errorf("a folder: %v", err)
		}
		if err := d.Remove(t.Context(), "open/in", nil); !errors.Is(err, ErrLocked) {
			t.Errorf("a folder: %v", err)
		}
		if c.asked != 0 {
			t.Errorf("%d questions about a folder", c.asked)
		}
	})
}

// TestItWaitsAgain has a file go out, and the next version of it wait for hours. Somebody hears of that one too, and not too soon.
func TestItWaitsAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const p = "open/Numbers.xlsx"
		c, d, heard := inOffice(t)
		defer finish(t, d)
		c.set(func() { c.by[p] = Holder{Name: "Sora Lee"} })
		locks := func(is bool) {
			c.with(func() {
				c.fail = func(what, _ string) error {
					if is && what == "put" {
						return ErrLocked
					}
					return nil
				}
			})
		}
		waits := func(text string, most time.Duration, want int) {
			t.Helper()
			if err := saves(t, d, p, text, 0, saver); err != nil {
				t.Fatal(err)
			}
			time.Sleep(most)
			if got := heard(); len(got) != want {
				t.Errorf("%s: after %s they heard %+v", text, most, got)
			}
		}
		locks(true)
		waits("one", 5*time.Minute, 1)
		locks(false)
		time.Sleep(time.Minute)
		if c.has(p) != "one" {
			t.Fatal("it did not go out")
		}
		if got := heard(); !slices.Equal(got, []Trouble{{Path: p, Sent: true}}) {
			t.Errorf("it went out, and they heard %+v", got)
		}
		locks(true)
		waits("two", 15*time.Minute, 0)
		time.Sleep(3 * time.Hour)
		if got := heard(); len(got) != 1 {
			t.Errorf("after three hours more they heard %+v", got)
		}
		locks(false)
		time.Sleep(time.Minute)
	})
}

func TestOpenByIsLocked(t *testing.T) {
	if err := error(openBy{Holder{Name: "Sora Lee"}}); !errors.Is(err, ErrLocked) || refused(err) {
		t.Error("it is not tried again")
	}
}

// TestALockFileShowsNothing has somebody else save a file that nobody here looks at, while a document beside it is opened here. A program
// that has not read the new version still does not write over it or delete it.
func TestALockFileShowsNothing(t *testing.T) {
	for _, lock := range []string{"open/~$Other.docx", "open/.~lock.Other.docx#"} {
		for _, deletes := range []bool{false, true} {
			synctest.Test(t, func(t *testing.T) {
				const p = "open/Plan.txt"
				c, d, _ := inOffice(t)
				defer finish(t, d)
				d.Brake = &counter{}
				d.AllowDeleting([]string{"open"})
				c.save(p, "first")
				c.save("open/Other.docx", "a document")
				d.names(t, "open")
				time.Sleep(time.Minute)
				c.save(p, "theirs")
				time.Sleep(time.Minute)
				shut(t, create(t, d, lock, "x"))
				time.Sleep(justNow + time.Second)
				if deletes {
					_ = d.Remove(t.Context(), p, nil)
				} else if err := saves(t, d, p, "mine", 0, saver); err != nil {
					t.Error(err)
				}
				time.Sleep(time.Minute)
				if got := c.has(p); got != "theirs" {
					t.Errorf("%s, deletes %v: there is %q now, and in the bin %q", lock, deletes, got, c.thrown())
				}
			})
		}
	}
}

// TestJustSavedAndOpenedAgain opens a document that went out from here a moment ago, which others can have opened since.
func TestJustSavedAndOpenedAgain(t *testing.T) {
	for _, theirs := range []string{"open/Plan.docx", "open/2 Plan.docx"} {
		synctest.Test(t, func(t *testing.T) {
			c, d, heard := inOffice(t)
			defer finish(t, d)
			c.save("open/Plan.docx", "one")
			c.save("open/2 Plan.docx", "two")
			d.names(t, "open")
			if err := saves(t, d, "open/Plan.docx", "mine", 0, saver); err != nil {
				t.Fatal(err)
			}
			time.Sleep(time.Minute)
			c.set(func() { c.by[theirs] = Holder{Name: "Sora Lee"} })
			shut(t, create(t, d, "open/~$Plan.docx", "x"))
			synctest.Wait()
			var want []Trouble
			if theirs == "open/Plan.docx" {
				want = []Trouble{{Path: theirs, By: "Sora Lee"}}
			}
			if got := heard(); !slices.Equal(got, want) {
				t.Errorf("she has %s open, and somebody here Plan.docx: %+v", theirs, got)
			}
		})
	}
}

// TestHeardOnce has a file wait for hours. Somebody hears of it, whatever they heard before and whenever the name is known, and only once.
func TestHeardOnce(t *testing.T) {
	const p = "open/Numbers.xlsx"
	sora := Holder{Name: "Sora Lee"}
	for what, one := range map[string]struct {
		// before happens before it is saved, and later some minutes after that. Then each lets some minutes go by, for hours.
		before, later func(c *office, d *Drive)
		each          func(d *Drive)
	}{
		"they heard it when they opened it": {before: func(c *office, d *Drive) {
			c.set(func() { c.by[p] = sora })
			shut(t, create(t, d, "open/~$Numbers.xlsx", "x"))
			time.Sleep(24 * time.Minute)
		}},
		"it was they themselves first": {before: func(c *office, _ *Drive) { c.set(func() { c.by[p] = Holder{Name: "Minji Kim", Me: true} }) },
			later: func(c *office, _ *Drive) { c.set(func() { c.by[p] = sora }) }},
		"the question failed first": {before: func(c *office, _ *Drive) { c.set(func() { c.fails = ErrOffline }) },
			later: func(c *office, _ *Drive) { c.set(func() { c.fails = nil; c.by[p] = sora }) }},
		"nobody ever has a name":                      {},
		"nobody has a name, and they go on saving it": {each: func(d *Drive) { _ = saves(t, d, p, time.Now().String(), 0, saver) }},
		"the computer sleeps now and then": {before: func(c *office, _ *Drive) { c.set(func() { c.by[p] = sora }) },
			each: func(d *Drive) { d.Awake() }},
		"they go on saving it": {before: func(c *office, _ *Drive) { c.set(func() { c.by[p] = sora }) },
			each: func(d *Drive) { _ = saves(t, d, p, time.Now().String(), 0, saver) }},
	} {
		synctest.Test(t, func(t *testing.T) {
			c, d, heard := inOffice(t)
			defer finish(t, d)
			c.save(p, "one")
			d.names(t, "open")
			d.has(t, p)
			if one.before != nil {
				one.before(c, d)
			}
			heard()
			c.with(func() {
				c.fail = func(what, _ string) error {
					if what == "put" {
						return ErrLocked
					}
					return nil
				}
			})
			if err := saves(t, d, p, "mine", 0, saver); err != nil {
				t.Fatal(err)
			}
			time.Sleep(3 * time.Minute)
			if one.later != nil {
				one.later(c, d)
			}
			for range 60 {
				time.Sleep(5 * time.Minute)
				if one.each != nil {
					one.each(d)
				}
			}
			if got := heard(); len(got) != 1 || got[0].Path != p || got[0].Why == "" {
				t.Errorf("%s: in five hours they heard %+v", what, got)
			}
			c.with(func() { c.fail = nil })
			time.Sleep(2 * time.Minute)
			if left := d.Changes(); len(left) != 0 {
				t.Errorf("%s: it is closed, and %+v waits", what, left)
			}
		})
	}
}

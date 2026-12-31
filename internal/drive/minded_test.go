package drive

import (
	"context"
	"path"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// bureau is an office that also says who has saved a file last.
type bureau struct {
	*office
	savers map[string]Holder
}

func (k *bureau) Saver(_ context.Context, p string) (Holder, error) {
	k.set(func() { k.asked++ })
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.savers[p], k.fails
}

// saves is what somebody else does.
func (k *bureau) saves(by, p, data string) {
	k.set(func() { k.savers[p] = Holder{Name: by, Me: by == "Minji Kim"} })
	k.save(p, data)
}

// atBureau has a document open in Word, in a folder with another one.
func atBureau(t *testing.T) (k *bureau, d *Drive, heard func() []Trouble, closes func() error) {
	t.Helper()
	c, _, _ := inOffice(t)
	k = &bureau{office: c, savers: map[string]Holder{}}
	for _, name := range []string{"team/may/Plan of May.docx", "team/may/Other.docx", "team/x.txt"} {
		k.saves("Minji Kim", "open/"+name, wordy("one"))
	}
	c.with(func() {
		c.folders["open/team"], c.folders["open/team/may"], c.folders["open/old"] = true, true, true
		c.folders["closed"] = true
	})
	d = New(k, NewMemory(1<<20), nil, "x")
	d.Brake = &counter{}
	all := make(chan Trouble, 100)
	d.Trouble = func(one Trouble) { all <- one }
	if err := d.Allow([]string{"open"}, t.TempDir(), t.Logf); err != nil {
		t.Fatal(err)
	}
	d.AllowDeleting([]string{"open"})
	runsHere(d, func(int) bool { return true })
	// A program gets to it through all folders above.
	for _, p := range []string{"", "open", "open/team", "open/team/may"} {
		d.names(t, p)
	}
	closes = opensInWord(t, d, "open/team/may/Plan of May.docx", 7)
	return k, d, func() (some []Trouble) {
		for len(all) > 0 {
			some = append(some, <-all)
		}
		return some
	}, closes
}

// TestSomebodySavesTheDocument has others save a document while it is open here.
func TestSomebodySavesTheDocument(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		k, d, heard, closes := atBureau(t)
		const plan = "open/team/may/Plan of May.docx"
		time.Sleep(time.Minute)
		if got := heard(); len(got) != 0 {
			t.Fatalf("nobody did anything: %+v", got)
		}
		k.saves("Sora Lee", "open/team/may/Other.docx", wordy("two"))
		k.saves("Minji Kim", plan, wordy("from the browser"))
		time.Sleep(2 * time.Minute)
		if got := heard(); len(got) != 0 {
			t.Errorf("another file, and the same person: %+v", got)
		}
		k.saves("Sora Lee", plan, wordy("hers"))
		time.Sleep(3 * time.Minute)
		if got := heard(); !slices.Equal(got, []Trouble{{Path: plan, By: "Sora Lee", Saved: true}}) {
			t.Errorf("somebody saved it: %+v", got)
		}
		for i := range 10 {
			k.saves("Sora Lee", plan, wordy(strings.Repeat("more ", i+1)))
			time.Sleep(time.Minute)
		}
		if got := heard(); len(got) != 0 {
			t.Errorf("she goes on: %+v", got)
		}
		time.Sleep(saidFor)
		k.saves("Sora Lee", plan, wordy("much later"))
		time.Sleep(5 * time.Minute)
		if got := heard(); len(got) != 1 {
			t.Errorf("a long time later: %+v", got)
		}
		if err := closes(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		k.set(func() { k.asked = 0 })
		k.saves("Sora Lee", plan, wordy("nobody has it open"))
		time.Sleep(time.Hour)
		if got := heard(); len(got) != 0 || k.asked != 0 {
			t.Errorf("it is closed: %+v, and %d questions", got, k.asked)
		}
		d.Close()
		finish(t, d)
	})
}

// TestOwnSavesAreNoNews saves a document here time and again while it is open.
func TestOwnSavesAreNoNews(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		k, d, heard, closes := atBureau(t)
		const plan = "open/team/may/Plan of May.docx"
		for _, text := range []string{"two", "three", "four"} {
			if err := savesInWord(t, d, plan, text, 7); err != nil {
				t.Fatal(err)
			}
			time.Sleep(3 * time.Minute)
			if got := part(k.has(plan), "word/document.xml"); got != text {
				t.Errorf("the server has %q and not %q", got, text)
			}
		}
		if got := heard(); len(got) != 0 {
			t.Errorf("only this person: %+v", got)
		}
		if err := closes(); err != nil {
			t.Fatal(err)
		}
		d.Close()
		finish(t, d)
	})
}

// TestTheOpenDocumentGoes has somebody else move or delete what is open here.
func TestTheOpenDocumentGoes(t *testing.T) {
	const plan = "open/team/may/Plan of May.docx"
	for _, c := range []struct {
		name string
		does func(k *bureau)
		want Trouble
	}{
		{"the file is deleted", func(k *bureau) { k.discard(plan) }, Trouble{Path: plan, Gone: true}},
		{"its folder is deleted", func(k *bureau) { k.discard("open/team/may") }, Trouble{Path: "open/team/may", Gone: true}},
		{"the file is moved", func(k *bureau) { k.carry(plan, "open/old/Plan.docx") }, Trouble{Path: plan, To: "open/old/Plan.docx"}},
		{"its folder is moved", func(k *bureau) { k.carry("open/team/may", "open/old/may") }, Trouble{Path: "open/team/may", To: "open/old/may"}},
		{"the one above has another name", func(k *bureau) { k.carry("open/team", "open/crew") }, Trouble{Path: "open/team", To: "open/crew"}},
		{"the file is moved to where nothing can be saved", func(k *bureau) { k.carry(plan, "closed/Plan.docx") }, Trouble{Path: plan, To: "closed/Plan.docx", Closed: true}},
		{"its folder is moved there", func(k *bureau) { k.carry("open/team/may", "closed/may") }, Trouble{Path: "open/team/may", To: "closed/may", Closed: true}},
		{"the open folder has another name", func(k *bureau) { k.carry("open", "opened") }, Trouble{Path: "open", To: "opened", Opened: "opened", Closed: true, Stuck: true}},
		{"the open folder is deleted", func(k *bureau) { k.discard("open") }, Trouble{Path: "open", Gone: true, Stuck: true}},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				k, d, heard, _ := atBureau(t)
				time.Sleep(time.Minute)
				c.does(k)
				time.Sleep(3 * time.Minute)
				if got := heard(); !slices.Equal(got, []Trouble{c.want}) {
					t.Errorf("somebody heard %+v", got)
				}
				// It is minded where it is now.
				if to := c.want.To; to != "" && !c.want.Closed {
					at := to
					if path.Ext(to) == "" {
						at = to + plan[len(c.want.Path):]
					}
					k.saves("Sora Lee", at, wordy("hers"))
					time.Sleep(3 * time.Minute)
					if got := heard(); !slices.Equal(got, []Trouble{{Path: at, By: "Sora Lee", Saved: true}}) {
						t.Errorf("saved in its new place: %+v", got)
					}
				}
				d.Close()
				stops(t, d)
			})
		})
	}
}

// TestItIsOutNow has a person hear that a file waits, and then that it does not any more.
func TestItIsOutNow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, d, heard := inOffice(t)
		defer finish(t, d)
		closed := false
		c.with(func() {
			c.fail = func(what, _ string) error {
				if what == "put" && !closed {
					return ErrLocked
				}
				return nil
			}
		})
		c.set(func() { c.by["open/hers.txt"] = Holder{Name: "Sora Lee"} })
		shut(t, create(t, d, "open/hers.txt", "x"))
		time.Sleep(5 * time.Minute)
		if got := heard(); len(got) != 1 || got[0].Why == "" {
			t.Fatalf("it waits: %+v", got)
		}
		c.with(func() { closed = true })
		time.Sleep(5 * time.Minute)
		if got := heard(); !slices.Equal(got, []Trouble{{Path: "open/hers.txt", Sent: true}}) {
			t.Errorf("it is out: %+v", got)
		}
		// One that went out at once is no news.
		shut(t, create(t, d, "open/other.txt", "x"))
		time.Sleep(5 * time.Minute)
		if got := heard(); len(got) != 0 {
			t.Errorf("another one: %+v", got)
		}
	})
}

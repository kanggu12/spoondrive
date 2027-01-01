package cli

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/service"
)

// waits is what the status has of files that wait: each is a name and a reason, or no reason.
func waits(all ...[2]string) (st service.Status) {
	l := service.Library{Name: "Finance/Documents"}
	for _, one := range all {
		c := drive.Change{Path: "Plans/" + one[0], Size: 4, Why: one[1]}
		if one[1] != "" {
			c.State = drive.Refused
		}
		l.Changes = append(l.Changes, c)
	}
	st.Libraries = []service.Library{l}
	return st
}

// TestAReasonIsThereOnce shows files that wait in a window of the usual width. A long reason has a line of its own, below all files that it is about.
func TestAReasonIsThereOnce(t *testing.T) {
	const moved = "the folder is Finance/Documents/Archive/Plans now, and saving is not on there"
	const large = "SharePoint takes no file that is as large as this one, whatever the settings of the library say"
	var out strings.Builder
	a := &app{ui: &ui{out: &out, width: 80}}
	a.showChanges(waits([2]string{"a.txt", moved}, [2]string{"b.txt", ""}, [2]string{"c.iso", large}, [2]string{"d.txt", moved}, [2]string{"e.iso", large}, [2]string{"f.txt", moved}))
	var got []string
	for line := range strings.Lines(out.String()) {
		if width(strings.TrimSuffix(line, "\n")) > 80 {
			t.Errorf("a wide line: %q", line)
		}
		switch line = strings.TrimSpace(line); {
		case strings.HasPrefix(line, "Finance/"):
			got = append(got, strings.TrimPrefix(strings.Fields(line)[0], "Finance/Documents/Plans/"))
		case strings.HasPrefix(line, "the folder is"), strings.HasPrefix(line, "SharePoint takes"):
			got = append(got, strings.Fields(line)[0])
		}
	}
	if want := []string{"a.txt", "d.txt", "f.txt", "the", "b.txt", "c.iso", "e.iso", "SharePoint"}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q:\n%s", got, want, out.String())
	}
}

// TestTheSameReasonForAll is the error of a command that could not send some files.
func TestTheSameReasonForAll(t *testing.T) {
	a := &app{ui: &ui{}}
	for _, one := range []struct {
		all  []drive.Change
		text string
		more []string
	}{
		{[]drive.Change{{Path: "a", Why: "no room"}}, "1 file is not on SharePoint yet", []string{"a: no room"}},
		{[]drive.Change{{Path: "a", Why: "no room"}, {Path: "b", Why: "no room"}}, "2 files are not on SharePoint yet: no room", []string{"a", "b"}},
		{[]drive.Change{{Path: "a", Why: "no room"}, {Path: "b", Why: "too large"}}, "2 files are not on SharePoint yet", []string{"a: no room", "b: too large"}},
		{[]drive.Change{{Path: "a", Why: "no room"}, {Path: "b", Open: true}}, "2 files are not on SharePoint yet", []string{"a: no room", "b: a program still has it open"}},
		{[]drive.Change{{Path: "a"}, {Path: "b"}}, "2 files are not on SharePoint yet", []string{"a", "b"}},
		{[]drive.Change{{Path: "a", Why: "no room"}, {Path: "b", Why: "too large"}, {Path: "c", Open: true}, {Path: "d", Why: "no room"}}, "4 files are not on SharePoint yet",
			[]string{"no room:", "  a", "  d", "b: too large", "c: a program still has it open"}},
		{append(slices.Repeat([]drive.Change{{Path: "a", Why: "no room"}}, 9), drive.Change{Path: "b", Why: "too large"}), "10 files are not on SharePoint yet",
			[]string{"no room:", "  a", "  a", "  a", "  a", "  a", "  a", "  a", "b: too large", "and 2 more"}},
		{slices.Repeat([]drive.Change{{Path: "a", Why: "no room"}}, 9), "9 files are not on SharePoint yet: no room", []string{"a", "a", "a", "a", "a", "a", "a", "a", "and 1 more"}},
	} {
		if p := a.notSent(one.all); p.text != one.text || !slices.Equal(p.more, one.more) {
			t.Errorf("%s: %s %q", fmt.Sprint(one.all), p.text, p.more)
		}
	}
}

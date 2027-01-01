package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/kanggu12/spoondrive/internal/config"
	"github.com/kanggu12/spoondrive/internal/place"
	"github.com/kanggu12/spoondrive/internal/service"
)

func TestWidth(t *testing.T) {
	for s, want := range map[string]int{"abc": 3, "문서": 4, "é": 1, "e\u0301": 1, "가": 2, "\u1100\u1161": 2, "🙂": 2} {
		if got := width(s); got != want {
			t.Errorf("%q is %d wide, want %d", s, got, want)
		}
	}
}

func TestShorten(t *testing.T) {
	for _, s := range []string{"Finance/2026 budget.xlsx", "서울 사무소/회의록 최종.docx", "a", ""} {
		for room := range 30 {
			got := (&ui{blocks: true}).shorten(s, room)
			if width(got) > room || width(s) <= room && got != s {
				t.Errorf("%q in %d: %q", s, room, got)
			}
		}
	}
}

func TestSizes(t *testing.T) {
	for n, want := range map[int64]string{0: "0 B", 1023: "1023 B", 300 << 10: "300 KB", 5 << 30: "5 GB", 118 << 20: "118 MB", 1<<30 + 1<<29: "1.5 GB", 1<<20 - 1: "1024 KB"} {
		if got := bytes(n); got != want {
			t.Errorf("%d: %q, want %q", n, got, want)
		}
	}
	for _, c := range []struct {
		part, whole int64
		want        string
	}{{41 << 20, 88 << 20, "41 of 88 MB"}, {0, 5 << 30, "0 of 5 GB"}, {118 << 20, 5 << 30, "118 MB of 5 GB"}, {28, 28, "28 of 28 B"}} {
		if got := of(c.part, c.whole); got != c.want {
			t.Errorf("got %q, want %q", got, c.want)
		}
	}
	for text, want := range map[string]int64{"10G": 10 << 30, "500m": 500 << 20, "1.5 GB": 3 << 29, "2TiB": 2 << 40, "10": 0, "": 0, "-1G": 0, "0G": 0, "x": 0, "NaN": 0, "NaNG": 0, "InfG": 0, "1e300G": 0} {
		if got, err := service.Size(text); got != want || (err == nil) != (want > 0) {
			t.Errorf("%q: %d %v", text, got, err)
		}
	}
}

func TestDay(t *testing.T) {
	now := time.Date(2026, 1, 2, 9, 0, 0, 0, time.Local)
	u := &ui{now: func() time.Time { return now }}
	for at, want := range map[time.Time]string{
		now.Add(-time.Hour):      "today 08:00",
		now.Add(-10 * time.Hour): "yesterday",
		now.Add(-30 * time.Hour): "yesterday",
		now.Add(-40 * time.Hour): "2025-12-31",
		now.AddDate(0, 0, 3):     "Jan 5",
		{}:                       "",
	} {
		if got := u.day(at); got != want {
			t.Errorf("%s: %q, want %q", at, got, want)
		}
	}
}

func TestBand(t *testing.T) {
	u := &ui{}
	coloured := &ui{colour: true, blocks: true}
	if got := coloured.paint(bar, "██▒░░░█"); got != "██▒\x1b[2m░░░\x1b[0m█" {
		t.Errorf("the band in colours: %q", got)
	}
	parts := make([]bool, 44)
	for i := 10; i < 25; i++ {
		parts[i] = true
	}
	if got := u.band(parts, 16); got != "...+#####+......" {
		t.Errorf("a part in the middle: %q", got)
	}
	// One read part of many still shows.
	parts = make([]bool, 1000)
	parts[999] = true
	if got := u.band(parts, 16); got != "...............+" {
		t.Errorf("the last part: %q", got)
	}
	for n := range 60 {
		all := make([]bool, n+1)
		if got := u.band(all, 16); got != strings.Repeat(".", 16) {
			t.Errorf("%d parts: %q", n+1, got)
		}
		for i := range all {
			all[i] = true
		}
		if got := u.band(all, 16); got != strings.Repeat("#", 16) {
			t.Errorf("%d parts: %q", n+1, got)
		}
	}
}

func TestTableFits(t *testing.T) {
	rows := [][]cell{
		{{"Documents/2026/a very long name of a file that nobody can read.xlsx", ""}, {"0123456789abcdef", ""}, {"41 of 88 MB", ""}, {"soffice.bin", ""}},
		{{"문서/서울 사무소 2026년 4분기 회의록 최종 수정본.docx", ""}, {"0123456789abcdef", ""}, {"5 of 5 MB", ""}, {"", ""}},
	}
	columns := []column{{title: "FILE", shrink: true}, {title: "PARTS", drop: 1}, {title: "READ", right: true, drop: 2}, {title: "BY", drop: 3}}
	for w := 24; w < 140; w++ {
		var out strings.Builder
		u := &ui{out: &out, width: w}
		u.table(columns, rows)
		for line := range strings.Lines(out.String()) {
			if n := width(strings.TrimRight(line, "\n")); n > w {
				t.Fatalf("%d columns in a terminal of %d: %q", n, w, line)
			}
		}
		if !strings.Contains(out.String(), "FILE") {
			t.Errorf("%d: the names are gone", w)
		}
	}
}

func TestNamesGiveNoOrders(t *testing.T) {
	var out strings.Builder
	u := &ui{out: &out}
	// The last one turns the letters after it around, and shows "exe.doc" for a name that ends in "cod.exe".
	u.table([]column{{title: "FILE"}}, [][]cell{{{"a\x1b[2Jb\r\n\u009b31mc\u202ecod.exe", ""}}})
	if got := out.String(); strings.ContainsAny(got, "\x1b\r\u009b\u202e") || strings.Count(got, "\n") != 2 {
		t.Errorf("%q", got)
	}
}

func TestTheWordsOfASearchStandOut(t *testing.T) {
	a := &app{ui: &ui{out: &strings.Builder{}, colour: true}}
	words := []string{"travel", "OR", `"summer party"`}
	got := a.marked("Travel costs for the summer party", words)
	if want := a.paint(copper, "Travel") + " costs for the " + a.paint(copper, "summer") + " " + a.paint(copper, "party"); got != want {
		t.Errorf("%q", got)
	}
	if a.colour = false; a.marked("Travel", words) != "Travel" {
		t.Error("a colour where none is wanted")
	}
}

func TestWhatFollowsAnOption(t *testing.T) {
	a := &app{ui: &ui{out: &strings.Builder{}}}
	for _, c := range []struct{ command, option, typed, want string }{
		{"find", "--sort", "l", "largest"},
		{"find", "--count-by", "", "type folder month year"},
		{"find", "--type", "docx,p", "docx,pptx docx,pdf"},
		{"find", "--type", "fo", "folder"},
		{"search", "--type", "fo", ""},
		{"find", "-n", "", ""},
		{"find", "--newer", "", ""},
		{"find", "", "--la", "--larger"},
	} {
		before := []string{"budget"}
		if c.option != "" {
			before = append(before, c.option)
		}
		if got := strings.Join(a.candidates(named(c.command), before, c.typed), " "); got != c.want {
			t.Errorf("%s %s %s: %q", c.command, c.option, c.typed, got)
		}
	}
}

func TestQuoted(t *testing.T) {
	all := map[string]string{"Finance/Documents": "Finance/Documents", "서울/문서": "서울/문서", "People & Culture/x": `"People & Culture/x"`, "a$b `c`": "\"a\\$b \\`c\\`\"", "": `""`,
		// The same address, without a sign that a shell takes for its own.
		"https://contoso.sharepoint.com/sites/x?a=$&calc.exe&`b`\"’": `"https://contoso.sharepoint.com/sites/x?a=%24&calc.exe&%60b%60%22%E2%80%99"`}
	if runtime.GOOS == "windows" {
		all["a$b `c`"] = "'a$b `c`'"
		all["$5, Men’s"] = "'$5, Men’’s'"
		all["a,b"] = `"a,b"`
		all[`C:\Program Files\x.exe`] = `"C:\Program Files\x.exe"`
		all[`S:\Finance`] = `S:\Finance`
	}
	for s, want := range all {
		if got := quoted(s); got != want {
			t.Errorf("%q: %s, want %s", s, got, want)
		}
	}
}

func TestNearest(t *testing.T) {
	for typed, want := range map[string]string{"mount": "on", "umount": "off", "stauts": "status", "logni": "login", "LS": "ls", "xyzzy": "", "serv": "send", "foo": "", "lgo": "", "lof": "log"} {
		if got := nearest(typed); got != want {
			t.Errorf("%q: %q, want %q", typed, got, want)
		}
	}
}

// TestAttempts looks at when something that fails is tried again.
func TestAttempts(t *testing.T) {
	var a attempt
	now := time.Date(2026, 1, 2, 9, 0, 0, 0, time.UTC)
	if !a.due("one", now) || !a.failed("no", now, latest) || a.due("one", now.Add(14*time.Second)) || !a.due("one", now.Add(15*time.Second)) {
		t.Errorf("the first: %+v", a)
	}
	// The same failure is said once.
	if a.failed("no", now, latest) || !a.failed("another", now, latest) {
		t.Errorf("said: %+v", a)
	}
	for range 10 {
		a.failed("no", now, latest)
	}
	if a.due("one", now.Add(9*time.Minute)) || !a.due("one", now.Add(10*time.Minute)) {
		t.Errorf("the last: %+v", a)
	}
	if !a.due("two", now) {
		t.Error("another one has to wait")
	}
}

func TestEveryCommandIsExplained(t *testing.T) {
	for _, c := range commands {
		if c.group == "" {
			continue
		}
		if c.what == "" || strings.HasSuffix(c.what, ".") {
			t.Errorf("%s: %q", c.name, c.what)
		}
	}
	// On a terminal of the usual width no line breaks, in any of the helps.
	for _, c := range append([]command{{}}, commands...) {
		var out strings.Builder
		a := &app{ui: &ui{out: &out, width: 80, blocks: true}}
		var words []string
		if c.group != "" {
			words = []string{c.name}
		}
		if err := a.help(words); err != nil {
			t.Fatal(err)
		}
		for _, f := range c.shown() {
			if !strings.Contains(out.String(), "  "+dashed(f)+"  ") {
				t.Errorf("help %s: %s runs into what it does", c.name, dashed(f))
			}
		}
		for line := range strings.Lines(out.String()) {
			if line = strings.TrimSuffix(line, "\n"); width(line) > 80 || strings.HasSuffix(line, " ") {
				t.Errorf("help %s: %q", c.name, line)
			}
		}
	}
}

// TestJSONHasNoCommandsForTheTerminal writes a name with what some terminals take for one.
func TestJSONHasNoCommandsForTheTerminal(t *testing.T) {
	var out strings.Builder
	a := &app{ui: &ui{out: &out}}
	const name = "a\u009b31mb\u007f & ü"
	if err := a.json(name); err != nil {
		t.Fatal(err)
	}
	if got, want := strings.TrimSpace(out.String()), `"a\u009b31mb\u007f & ü"`; got != want {
		t.Errorf("%s, want %s", got, want)
	}
	var back string
	if err := json.Unmarshal([]byte(out.String()), &back); err != nil || back != name {
		t.Errorf("%q, %v", back, err)
	}
}

// TestLinesAfterTheEnd writes to the output of a drive that has ended.
func TestLinesAfterTheEnd(t *testing.T) {
	var out strings.Builder
	l := newLines(&out)
	for _, text := range []string{"one ", "two "} {
		if _, err := l.Write([]byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	l.end()
	if _, err := l.Write([]byte("three")); err != nil || out.String() != "one two " {
		t.Errorf("%q, %v", out.String(), err)
	}
}

// TestStepsForAnotherComputer reads the lines that somebody copies to another computer.
func TestStepsForAnotherComputer(t *testing.T) {
	const at = "https://raw.githubusercontent.com/kanggu12/spoondrive/"
	for _, one := range []struct{ host, version, line string }{
		{"", "0.1.0", `powershell -c "irm ` + at + `v0.1.0/scripts/signin.ps1 | iex"`},
		{"", "0.1.0", "curl -fsSL " + at + "v0.1.0/scripts/signin.sh | bash\n"},
		{"", "0.1.0", "spoondrive login --copy\n"},
		// What is not released has no tag of its own.
		{"", "dev", at + "main/scripts/signin.sh"},
		{"", "0.2.0-snapshot", at + "main/scripts/signin.sh"},
		{"https://contoso.sharepoint.com", "0.1.0", at + `v0.1.0/scripts/signin.ps1))) contoso.sharepoint.com"`},
		{"https://contoso.sharepoint.com", "0.1.0", "signin.sh | bash -s -- contoso.sharepoint.com\n"},
		{"https://contoso.sharepoint.com", "0.1.0", "spoondrive login contoso.sharepoint.com --copy\n"},
	} {
		if got := steps(one.host, one.version); !strings.Contains(got, one.line) {
			t.Errorf("%q is not in %s", one.line, got)
		}
	}
	for host, line := range map[string]string{
		"":                               "1. Open https://www.office.com/launch/sharepoint and sign in.\n",
		"https://contoso.sharepoint.com": "1. Open https://contoso.sharepoint.com/_layouts/15/sharepoint.aspx and sign in.\n",
	} {
		if got := browserOnly(host); !strings.Contains(got, line) {
			t.Errorf("%q is not in %s", line, got)
		}
	}
	// The addresses in it lead to files that are there.
	for _, name := range []string{"signin.ps1", "signin.sh"} {
		if _, err := os.Stat("../../scripts/" + name); err != nil {
			t.Error(err)
		}
	}
}

// TestTheContainerHasAName reads what Docker mounts into a container.
func TestTheContainerHasAName(t *testing.T) {
	id := strings.Repeat("0123456789abcdef", 4)
	line := "643 632 8:48 /var/lib/docker/containers/" + id + "/hostname /etc/hostname rw,relatime - ext4 /dev/sdd rw\n"
	if got := containerIn("1 2 0:1 / / rw - overlay overlay rw\n" + line); got != "0123456789ab" {
		t.Errorf("%q", got)
	}
	if got := containerIn("1 2 0:1 / / rw - ext4 /dev/sda rw\n"); got != "" {
		t.Errorf("%q", got)
	}
}

// TestALongPathHasALineOfItsOwn holds for a terminal. In a file it stays one line, for the programs that read it.
func TestALongPathHasALineOfItsOwn(t *testing.T) {
	const name, at = "Finance/Documents", "~/SharePoint/Finance/Documents"
	one, two := name+" is on: "+at+"\n", name+" is on:\n  "+at+"\n"
	for columns, want := range map[int]string{0: one, len(one) - 1: one, len(one) - 2: two} {
		var out strings.Builder
		(&ui{out: &out, width: columns}).isOn(name, at)
		if out.String() != want {
			t.Errorf("%d columns: %q", columns, out.String())
		}
	}
}

// People type numbers in many ways, and mean the same.
func TestNumbered(t *testing.T) {
	for line, want := range map[string]string{
		"2": "[1]", "2,8": "[1 7]", "2, 8": "[1 7]", "2 8": "[1 7]", " 2 ,8, ": "[1 7]", "2;8": "[1 7]", "2，8": "[1 7]", "２、８": "[1 7]",
		"1-3": "[0 1 2]", "1 - 3": "[0 1 2]", "1~3": "[0 1 2]", "1–3,3 9": "[0 1 2 8]", "3 1 3": "[2 0]",
		"0": "[] 0", "11": "[] 11", "2 11": "[] 11", "8 - 12": "[] 8-12", "3-1": "[] 3-1", "99999999999999999999": "[] 99999999999999999999",
		"": "[]", "design": "[]", "2 design": "[]", "2026 plan": "[]", "1-": "[]", "-1": "[]", "1-2-3": "[]", ",": "[]",
	} {
		picked, wrong := numbered(line, 10)
		if got := strings.TrimSpace(fmt.Sprint(picked) + " " + wrong); got != want {
			t.Errorf("%q: %s, and not %s", line, got, want)
		}
	}
}

// What the examples say has to work: the numbers are in the list, and the word finds something.
func TestExamples(t *testing.T) {
	var all []config.Known
	for i, name := range []string{"Design/Assets", "Design/Documents", "서울 사무소/문서", "Finance/Documents", "[2026] Plans & Budgets - Global/Documents"} {
		all = append(all, config.Known{Library: config.Library{Name: name, Root: fmt.Sprint(i)}})
		var out strings.Builder
		a := &app{ui: &ui{out: &out, blocks: true, width: 60}}
		a.examples(all, all)
		for line := range strings.SplitSeq(strings.TrimSpace(out.String()), "\n") {
			typed, _, _ := strings.Cut(strings.TrimSpace(line), "   ")
			if picked, _ := numbered(typed, len(all)); len(picked) == 0 && !strings.HasPrefix(typed, "https://") && len(config.Match(all, typed)) == 0 {
				t.Errorf("%q leads to nothing in %d", typed, len(all))
			}
			if width(line) > 60 {
				t.Errorf("%q is too wide", line)
			}
		}
	}
	if word := telling(all, all); word != "assets" {
		t.Errorf("%q", word)
	}
}

func TestBack(t *testing.T) {
	for n, want := range map[int]string{1: "Your library is back in ~/SharePoint", 2: "Your libraries are back in ~/SharePoint"} {
		if got := back(n, "~/SharePoint"); got != want {
			t.Errorf("%d: %q, want %q", n, got, want)
		}
	}
}

// TestTabAfterWeb: in the folder of the drive the shell completes the names of files, and elsewhere the libraries are offered. Nothing that was typed goes away.
func TestTabAfterWeb(t *testing.T) {
	dir := t.TempDir()
	places := place.Places{Config: filepath.Join(dir, "config"), State: filepath.Join(dir, "state")}
	drive, home := filepath.Join(dir, "SharePoint"), filepath.Join(dir, "home")
	if err := errors.Join(os.MkdirAll(filepath.Join(drive, "Finance", "Documents"), 0o755), os.Mkdir(home, 0o755)); err != nil {
		t.Fatal(err)
	}
	if _, err := config.Change(places, func(c *config.Config) error {
		c.Folder = drive
		c.On = []config.Library{{Name: "Finance/Documents"}, {Name: "Design/Assets"}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	a := &app{ui: &ui{out: &strings.Builder{}}, places: places}
	for _, c := range []struct{ in, typed, want string }{
		{home, "", "Finance/Documents Design/Assets"},
		{home, "fin", "Finance/Documents"},
		{home, "Finance/Documents/N", ""},
		{home, filepath.Join(drive, "Fin"), ""},
		{drive, "", ""},
		{drive, "Finance/Documents/N", ""},
		{filepath.Join(drive, "Finance", "Documents"), "Des", ""},
	} {
		t.Chdir(c.in)
		if got := strings.Join(a.candidates(named("web"), nil, c.typed), " "); got != c.want {
			t.Errorf("%q in %s: %q", c.typed, c.in, got)
		}
	}
}

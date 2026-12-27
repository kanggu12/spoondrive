//go:build !windows

package commands

import (
	"archive/zip"
	"bytes"
	"fmt"
	"os"
	"path"
	"strings"
	"testing"
	"time"

	"github.com/kanggu12/spoondrive/internal/fakepoint"
	"github.com/kanggu12/spoondrive/internal/service"
)

// document makes a file of Word with some paragraphs.
func document(t *testing.T, lines ...string) fakepoint.File {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	w, err := z.Create("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprint(w, "<w:document><w:body>")
	for _, l := range lines {
		fmt.Fprintf(w, "<w:p><w:r><w:t>%s</w:t></w:r></w:p>", l)
	}
	fmt.Fprint(w, "</w:body></w:document>")
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return fakepoint.File{Data: b.Bytes(), Size: int64(b.Len()), Modified: time.Now().Add(-time.Hour)}
}

// names are the paths in an answer, in order.
func names(f service.Files) string {
	var all []string
	for _, one := range f.Files {
		all = append(all, one.Path)
	}
	return strings.Join(all, "|")
}

// TestFindAndRead looks for files and reads them, as a person and as a program.
func TestFindAndRead(t *testing.T) {
	p := newPerson(t)
	const lib = "/sites/finance/Shared Documents"
	p.fake.Put(lib+"/Quarter 3/Plan.docx", document(t, "The plan of 2026", "회의에서 정한 것: 예산은 4억", "\x1b"))
	for i := range 120 {
		p.fake.Put(fmt.Sprintf("%s/Many/%03d.txt", lib, i), fakepoint.File{Data: []byte("x"), Size: 1, Modified: time.Now().AddDate(-2, 0, 0)})
	}
	p.want(3, "Try: spoondrive login", "find", "plan")
	if f := p.json(3, nil, "on", "finance/doc"); f.Kind != "sign-in" {
		t.Errorf("%+v", f)
	}
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")

	out := p.want(0, "Finance/Documents/Quarter 3/Plan.docx", "find", "plan", "--type", "docx")
	if strings.Contains(out, "Notes") {
		t.Error(out)
	}
	p.want(0, "Finance/Documents/Quarter 3/", "find", "quarter")
	p.want(0, "Nothing fits.", "find", "elephant")
	p.want(2, "is no order", "find", "--sort", "colour")
	p.want(2, "no time", "find", "--newer", "soon")
	p.want(2, "no unit", "find", "--larger", "10")
	p.want(2, "--in is empty", "find", "--in", "")
	p.want(1, `there is no "Nowhere" in Finance/Documents`, "find", "--in", "Finance/Documents/Nowhere")
	p.want(1, "nothing that is on is called", "find", "--in", "Design/Assets")
	p.want(2, "does not go with it", "find", "--here", "--type", "docx")

	var got service.Files
	p.json(0, &got, "find", "--in", "finance/documents/many", "--sort", "name", "-n", "50")
	if got.Total != 120 || len(got.Files) != 50 || got.Next != 50 || got.Files[0].Path != "Finance/Documents/Many/000.txt" || got.Folder != p.file("") && got.Folder+"/" != p.file("")+"/" {
		t.Errorf("%d of %d, next %d, %+v in %s", len(got.Files), got.Total, got.Next, got.Files[0], got.Folder)
	}
	got = service.Files{}
	p.json(0, &got, "find", "--in", "finance/documents/many", "--sort", "name", "--offset", "100")
	if len(got.Files) != 20 || got.Next != 0 || got.Files[19].Path != "Finance/Documents/Many/119.txt" {
		t.Errorf("the rest: %d, next %d", len(got.Files), got.Next)
	}
	// A path of this computer, an address and what an answer had are all the same place.
	for _, in := range []string{p.file("Finance/Documents/Quarter 3"), "~/SharePoint/Finance/Documents/quarter 3/", "Finance/Documents/Quarter 3", p.host + lib + "/Quarter%203"} {
		got = service.Files{}
		p.json(0, &got, "find", "--in", in, "--type", "docx", "plan")
		if n := names(got); n != "Finance/Documents/Quarter 3/[draft] plan #2 100%.docx|Finance/Documents/Quarter 3/Plan.docx" && n != "Finance/Documents/Quarter 3/Plan.docx|Finance/Documents/Quarter 3/[draft] plan #2 100%.docx" {
			t.Errorf("%s: %s", in, n)
		}
	}
	// All that can be read opens on this computer too.
	if _, err := os.Stat(path.Join(got.Folder, got.Files[0].Path)); err != nil {
		t.Error(err)
	}
	got = service.Files{}
	p.json(0, &got, "find", "--here", "--in", "Finance/Documents")
	if !strings.HasPrefix(names(got), "Finance/Documents/Many|Finance/Documents/Quarter 3|Finance/Documents/Quarter 4|") || got.Files[0].Type != "folder" {
		t.Errorf("the folder: %s", names(got))
	}
	got = service.Files{}
	if p.json(0, &got, "find", "--here"); names(got) != "Finance/Documents" {
		t.Errorf("above all: %s", names(got))
	}

	// What is left out is said beside the files, where no program takes it for one of them.
	c := p.command("find", "--in", "finance/documents/many", "-n", "60")
	var said bytes.Buffer
	c.Stderr = &said
	if out, err := c.Output(); err != nil || strings.Count(string(out), "\n") != 61 || strings.Contains(string(out), "More") || said.String() != "60 of 120. More with -n 500\n" {
		t.Errorf("%v, %d lines, %q", err, bytes.Count(out, []byte("\n")), said.String())
	}
	p.want(0, "Only 120 fit.", "find", "--in", "finance/documents/many", "--offset", "500")
	p.want(0, "110 of 120. More with --offset 110", "find", "--in", "finance/documents/many", "--offset", "100", "-n", "10")
	p.want(1, "Finance/Documents/Notes.txt is a file", "find", "--in", "Finance/Documents/Notes.txt")
	p.want(2, "Try: spoondrive help find", "find", "--sort", "colour")
	// At a terminal, where the questions are asked bit by bit.
	x := p.terminal(program + " find --here --in finance/documents; echo end-$?")
	if out := x.sees("end-0"); !strings.Contains(out, "Finance/Documents/Many/") {
		t.Error(out)
	}
	x = p.terminal(fmt.Sprintf("%[1]s find --in finance/documents/many -n 60; %[1]s search plan; %[1]s read Finance/Documents/Quarter\\ 3/Plan.docx; echo end-$?", program))
	if out := x.sees("end-0"); !strings.Contains(out, "60 of 120. More with -n 500") || !strings.Contains(out, "The plan of 2026") {
		t.Error(out)
	}

	var counts service.Counts
	p.json(0, &counts, "find", "--count-by", "folder")
	if counts.Files < 125 || counts.Folders < 3 || counts.Groups[0].Name != "Finance/Documents/Many" || counts.Groups[0].Files != 120 {
		t.Errorf("%+v", counts)
	}
	p.want(0, "files, ", "find", "--count-by", "type", "--newer", "1y")

	// Reading.
	if out := p.want(0, "The plan of 2026\n회의에서 정한 것: 예산은 4억\n", "read", "finance/documents/quarter 3/plan.DOCX"); strings.Contains(out, "PK") {
		t.Error(out)
	}
	p.want(0, "예산은 4억", "read", p.file("Finance/Documents/Quarter 3/Plan.docx"), "--about", "예산")
	p.want(1, "nothing in it is about", "read", "Finance/Documents/Quarter 3/Plan.docx", "--about", "elephants")
	p.want(1, "Try: spoondrive find No.docx", "read", "Finance/Documents/Quarter 3/No.docx")
	p.want(1, `Try: spoondrive find "Plan of today.docx"`, "read", "Plan of today.docx")
	p.want(1, `Try: spoondrive find -- "-a draft.docx"`, "read", "Finance/Documents/-a draft.docx")
	p.want(0, "Nothing fits.", "find", "--", "-a draft.docx")
	if out := p.want(0, "12 of ", "read", "Finance/Documents/Quarter 3/Plan.docx", "-n", "12"); !strings.Contains(out, "More with --offset 12") || strings.Contains(out, "{") {
		t.Error(out)
	}
	p.want(1, "is a folder", "read", "Finance/Documents/Quarter 3")
	p.want(1, `there is no "Quarter 3/No.docx"`, "read", "Finance/Documents/Quarter 3/No.docx")
	p.want(1, "the file is damaged", "read", "Finance/Documents/Quarter 3/보고서 최종.pdf")
	p.want(1, "The file itself is "+p.file("Finance/Documents/Quarter 3/보고서 최종.pdf"), "read", "Finance/Documents/Quarter 3/보고서 최종.pdf")
	p.want(2, "read needs a file", "read")
	var text service.Text
	p.json(0, &text, "read", "Finance/Documents/Quarter 3/Plan.docx", "-n", "20")
	if text.Text != "The plan of 2026\n" || text.Next != 17 || text.Length < 40 || text.Type != "docx" || text.Size == 0 {
		t.Errorf("%+v", text)
	}

	// Searching in them, which is what the server does.
	found := p.want(0, "Finance/Documents/Quarter 3/Plan.docx", "search", "plan")
	if strings.Contains(found, "<c0>") {
		t.Error(found)
	}
	p.want(2, "search needs words", "search")

	// Something new is found soon, and without the server what was there is.
	p.fake.Counts()
	p.fake.Put(lib+"/Brand new.txt", fakepoint.File{Data: []byte("x"), Size: 1, Modified: time.Now()})
	p.soon("the new file is found", func() bool { out, _ := p.run("find", "brand"); return strings.Contains(out, "Brand new.txt") })
	if n := p.fake.Counts()["items"]; n > 6 {
		t.Errorf("%d times all names", n)
	}
	p.fake.SignOut()
	// For half a minute after it was asked, nobody asks the server again.
	p.within(45*time.Second, "it says that it is old", func() bool {
		out, code := p.run("find", "brand")
		return code == 0 && strings.Contains(out, "Brand new.txt") && strings.Contains(out, "signed out. This is how it was")
	})
	if f := p.json(3, nil, "search", "plan"); f.Kind != "sign-in" || f.Try != "spoondrive login" {
		t.Errorf("%+v", f)
	}
}

// TestFindForAgents does the same over MCP, where an answer has little room.
func TestFindForAgents(t *testing.T) {
	p := newPerson(t)
	const lib = "/sites/finance/Shared Documents"
	long := strings.Repeat("A line of a long document that says little.\n", 3000)
	p.fake.Put(lib+"/Long.txt", fakepoint.File{Data: []byte(long), Size: int64(len(long)), Modified: time.Now()})
	for i := range 1500 {
		p.fake.Put(fmt.Sprintf("%s/Many/A file with a name that is not short %04d.txt", lib, i), fakepoint.File{Data: []byte("x"), Size: 1, Modified: time.Now().AddDate(-2, 0, 0)})
	}
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	c := p.connect()
	c.ask("initialize", object{"protocolVersion": "2025-06-18", "capabilities": object{}, "clientInfo": object{"name": "test", "version": "1"}})

	// More than there is room for comes in parts, and none is left out between them.
	seen := map[string]bool{}
	for offset := 0; ; {
		var got service.Files
		if c.call(&got, "find_files", object{"in": "Finance/Documents/Many", "limit": 5000, "offset": offset, "sort": "name"}) || got.Total != 1500 || len(got.Files) == 0 {
			t.Fatalf("%+v", got)
		}
		for _, f := range got.Files {
			if seen[f.Path] {
				t.Errorf("%s comes twice", f.Path)
			}
			seen[f.Path] = true
		}
		if got.Next == 0 {
			break
		}
		if got.Next != offset+len(got.Files) {
			t.Fatalf("after %d and %d files comes %d", offset, len(got.Files), got.Next)
		}
		offset = got.Next
	}
	if len(seen) != 1500 {
		t.Errorf("%d files", len(seen))
	}
	all := ""
	for offset := 0; ; {
		var got service.Text
		if c.call(&got, "read_file", object{"path": "Finance/Documents/Long.txt", "limit": 100_000, "offset": offset}) || got.Text == "" {
			t.Fatalf("%+v", got)
		}
		all += got.Text
		if got.Next == 0 {
			break
		}
		offset = got.Next
	}
	if all != long {
		t.Errorf("%d bytes, not %d", len(all), len(long))
	}
	var got service.Files
	// What models fill in although they could leave it out.
	if c.call(&got, "find_files", object{"words": "long", "in": "", "types": []string{}, "newer": "", "sort": ""}) || !strings.Contains(names(got), "Finance/Documents/Long.txt") {
		t.Errorf("%+v", got)
	}
	got = service.Files{}
	if c.call(&got, "list_folder", object{}) || names(got) != "Finance/Documents" {
		t.Errorf("%+v", got)
	}
	got = service.Files{}
	if bad := c.call(&got, "search_text", object{"words": "little"}); bad || names(got) != "Finance/Documents/Long.txt" || !strings.Contains(got.Files[0].Summary, "says little") {
		t.Errorf("%v %+v", bad, got)
	}
	var counts service.Counts
	if c.call(&counts, "count_files", object{"in": "Finance/Documents"}) || counts.Groups[0].Name != "txt" || counts.Files < 1500 {
		t.Errorf("%+v", counts)
	}
	var fault object
	if !c.call(&fault, "read_file", object{"path": ""}) || fault["kind"] != "usage" {
		t.Errorf("%v", fault)
	}
	fault = nil
	if !c.call(&fault, "find_files", object{"words": "x", "in": "Nowhere/Else"}) || fault["tool"] != "get_status" {
		t.Errorf("%v", fault)
	}
}

// TestFindInTrouble looks for files while the server is slow, and after the sign-in has ended.
func TestFindInTrouble(t *testing.T) {
	p := newPerson(t)
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	p.fake.Break(fakepoint.Faults{Slow: 1500 * time.Millisecond})
	// At first the names are on their way, and then they are here, and nobody waits for more.
	began := time.Now()
	if said := p.terminal(program + " find budget; echo end-$?").sees("end-0"); !strings.Contains(said, "Names") || strings.Contains(said, "time\r\n") {
		t.Errorf("the line of the wait stays: %q", said)
	}
	if took := time.Since(began); took > 15*time.Second {
		t.Errorf("it took %v", took)
	}
	p.want(0, "budget", "find", "--here", "--in", "finance/documents")
	p.fake.Break(fakepoint.Faults{})
	p.fake.SignOut()
	// This is how long nobody asks whether something changed.
	time.Sleep(31 * time.Second)
	for _, args := range [][]string{{"find", "budget"}, {"find", "--here", "--in", "finance/documents"}} {
		// What was there is there still. That it is old is not among the files.
		c := p.command(args...)
		var out, other strings.Builder
		c.Stdout, c.Stderr = &out, &other
		if err := c.Run(); err != nil || !strings.Contains(out.String(), "2026 budget.xlsx") || strings.Contains(out.String(), "signed out") || !strings.Contains(other.String(), "signed out. This is how it was") {
			t.Errorf("%v: %v, %q, %q", args, err, out.String(), other.String())
		}
	}
	p.want(0, "Nothing fits.", "find", "elephant")
	// A folder that is not among old names can be a new one.
	p.want(0, "signed out. This is how it was", "find", "--in", "finance/documents/Fresh")
}

func TestFindWithoutNetwork(t *testing.T) {
	p := newPerson(t)
	// Before the first sign-in only that helps, and not to start the drive.
	p.want(3, "nobody is signed in", "find", "budget")
	p.want(3, "Try: spoondrive login", "read", "Finance/Documents/Notes.txt")
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	// It is known that this file is there, and nothing of it is here.
	p.want(0, "Notes.txt", "find", "--here", "--in", "finance/documents")
	p.web.Close()
	began := time.Now()
	p.want(1, "does not answer", "read", "Finance/Documents/Notes.txt")
	if took := time.Since(began); took > 15*time.Second {
		t.Errorf("who asks for a text waits for %v", took)
	}
	// No names are here from before, and nobody has to read an address of the program's own.
	if out := p.want(1, "Try: spoondrive doctor", "find", "budget"); strings.Contains(out, "http") {
		t.Error(out)
	}
}

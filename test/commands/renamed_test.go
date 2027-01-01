//go:build !windows

package commands

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kanggu12/spoondrive/internal/fakepoint"
)

// docs is the library of the tests, as the server calls it.
const docs = "/sites/finance/Shared Documents"

// shows waits until ls has a name. A listing is good for half a minute.
func (p *person) shows(name string) {
	p.Helper()
	p.within(time.Minute, name+" is there", func() bool {
		time.Sleep(time.Second)
		return p.sees("Finance/Documents", name)
	})
}

// types writes a file in a library with a program that ends at once, so that nobody has anything in hand after that.
func (p *person) types(name, text string) error {
	out, err := exec.Command("sh", "-c", `printf %s "$2" > "$1"`, "sh", p.file("Finance/Documents/"+name), text).CombinedOutput()
	if err != nil {
		return errors.New(string(out))
	}
	return nil
}

// sees looks into a folder, as a person does, and says whether something is there.
func (p *person) sees(folder, name string) bool {
	out, _ := exec.Command("ls", p.file(folder)).CombinedOutput()
	return strings.Contains("\n"+string(out), "\n"+name+"\n")
}

// TestTheOpenFolderGetsAnotherName has a colleague give a folder another name that is open for changes.
func TestTheOpenFolderGetsAnotherName(t *testing.T) {
	const its, now = "Finance/Documents/Plans", "Finance/Documents/Plans 2027"
	p := newWriter(t)
	p.want(0, "", "write", "on", "--delete", its)
	p.save("a.txt", "one\n")
	p.want(0, "", "send")
	if !p.fake.Move(plans, plans+" 2027") {
		t.Fatal("it was not moved")
	}
	// Without a word from anybody. The drive finds out when it sends this.
	p.save("b.txt", "two\n")
	p.want(0, "", "send")
	if got, _ := p.fake.Has(plans + " 2027/b.txt"); string(got) != "two\n" {
		t.Errorf("the server has %q", got)
	}
	if got := p.can(); got != now+" delete" {
		t.Errorf("open are %q", got)
	}
	if err := os.Rename(p.file(now+"/a.txt"), p.file(now+"/c.txt")); err != nil {
		t.Error(err)
	}
	if out, _ := p.run("log"); strings.Count(out, "Finance/Documents: Plans has another name on SharePoint, and is open for changes as Plans 2027 now\n") != 1 {
		t.Errorf("the log: %s", out)
	}

	// It gets another name while the drive is down.
	p.want(0, "", "down")
	if !p.fake.Move(plans+" 2027", plans+" 2028") {
		t.Fatal("it was not moved")
	}
	p.want(0, "", "up")
	const next = "Finance/Documents/Plans 2028"
	p.soon("it is open under that one", func() bool { return p.can() == next+" delete" && p.sees("Finance/Documents", "Plans 2028") })
	if err := os.WriteFile(p.file(next+"/d.txt"), []byte("four\n"), 0o644); err != nil {
		t.Error(err)
	}
	p.want(0, "", "send")

	// Whoever closes it closes it under all of its names.
	if out := p.want(0, next+" is for reading only again.", "write", "off", "Plans 2028"); strings.Count(out, "again.") != 1 {
		t.Errorf("%s", out)
	}
	p.want(0, "for reading only", "write")
	if all := p.settings(nil); all["write"] != nil || all["called"] != nil {
		t.Errorf("a folder with an old name would be open: %v", all)
	}
}

// TestTheOpenFolderIsMoved has a colleague put it into another folder, where other people may see it. A press on the notification is enough to go on.
func TestTheOpenFolderIsMoved(t *testing.T) {
	const its, now = "Finance/Documents/Plans", "Finance/Documents/Quarter 3/Plans"
	p := newWriter(t)
	p.want(0, "", "down")
	folder := p.desk()
	p.want(0, "", "up")
	p.save("a.txt", "one\n")
	p.want(0, "", "send")
	f, err := os.OpenFile(p.file(its+"/a.txt"), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString("two\n"); err != nil {
		t.Fatal(err)
	}
	if !p.fake.Move(plans, plans[:strings.LastIndex(plans, "/")]+"/Quarter 3/Plans") {
		t.Fatal("it was not moved")
	}
	// A listing is good for half a minute.
	p.within(time.Minute, "a notification", func() bool {
		time.Sleep(time.Second)
		p.sees("Finance/Documents", "")
		return strings.Contains(told(folder, "notices"), "Plans is in another folder now")
	})
	if said := told(folder, "notices"); !strings.Contains(said, "--action=yes=Save there") || !strings.Contains(said, "moved to "+now+". Others may see it there. What you save stays on this computer until you let it go there.") {
		t.Errorf("%s", said)
	}
	if got := p.open(); got != its {
		t.Errorf("open are %q before anybody has said so", got)
	}
	// Whoever goes by the terminal types what stands there, and that keeps what programs can do.
	for _, command := range []string{"status", "write"} {
		if out := p.want(0, "somebody has moved it to "+now, command); !strings.Contains(out, "Next: spoondrive write on \""+now+"\"\n") {
			t.Errorf("%s", out)
		}
	}
	if err := os.WriteFile(filepath.Join(folder, "press"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	p.soon("it is open there", func() bool { return p.open() == now })
	if err := f.Close(); err != nil {
		t.Error(err)
	}
	p.want(0, "", "send")
	if got, _ := p.fake.Has(plans[:strings.LastIndex(plans, "/")] + "/Quarter 3/Plans/a.txt"); string(got) != "one\ntwo\n" {
		t.Errorf("the server has %q", got)
	}
}

// TestTheNextCommandGoesOn types what the status says after a colleague has moved a folder that is open for deleting too. Later there is another one with
// the old name, and a file waits that was saved in the first one.
func TestTheNextCommandGoesOn(t *testing.T) {
	const its, now, last = "Finance/Documents/Plans", "Finance/Documents/Archive/Plans", "Finance/Documents/Archive/2027/Plans"
	p := newWriter(t)
	p.fake.Folder(docs + "/Archive")
	p.fake.Folder(docs + "/Archive/2027")
	p.want(0, "", "write", "on", "--delete", its)
	p.save("a.txt", "one\n")
	p.want(0, "", "send")
	p.fake.Move(plans, docs+"/Archive/Plans")
	p.save("b.txt", "two\n")
	p.save("c.txt", "three\n")
	// The reason is there once for both.
	if out := p.want(1, "2 files are not on SharePoint yet: the folder is "+now+" now, and saving is not on there", "send"); strings.Count(out, "saving is not on") != 1 {
		t.Errorf("%s", out)
	}
	p.want(0, "Next: spoondrive write on --delete "+now+"\n", "status")
	// Whoever asks for the old place hears of the new one too. What waits is still in view there.
	const moved = "somebody has moved " + its + " to " + now + "\nTry: spoondrive "
	p.want(1, moved+"web "+now+"\n", "web", "--print", its)
	p.want(1, moved+"write on --delete "+now+"\n", "write", "on", its)
	if got := p.can(); got != its+" delete" {
		t.Errorf("open are %q", got)
	}
	p.want(0, "", "write", "on", "--delete", now)
	p.want(0, "", "send")
	if got := p.can(); got != now+" delete" {
		t.Errorf("open are %q", got)
	}
	if err := os.Remove(p.file(now + "/b.txt")); err != nil {
		t.Error(err)
	}

	// Another folder gets the name while a file waits. What waits does not go in there, and the way on is still in the status.
	p.fake.Move(docs+"/Archive/Plans", docs+"/Archive/2027/Plans")
	if err := os.WriteFile(p.file(now+"/a.txt"), []byte("four\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p.want(1, "the folder is "+last+" now, and saving is not on there", "send")
	p.fake.Folder(docs + "/Archive/Plans")
	p.want(0, "Next: spoondrive write on --delete "+last+"\n", "write")
	if out := p.want(0, "Deleting is off now in "+last, "write", "on", last); strings.Count(out, "Deleting is off") != 1 {
		t.Errorf("%s", out)
	}
	p.want(0, "", "send")
	if got, _ := p.fake.Has(docs + "/Archive/2027/Plans/a.txt"); string(got) != "four\n" {
		t.Errorf("the folder has %q", got)
	}
	if got, is := p.fake.Has(docs + "/Archive/Plans/a.txt"); is {
		t.Errorf("the other one has %q", got)
	}
	// That was a name in between, and what has it now is not open.
	p.soon("only the first one is open", func() bool { return p.open() == last && p.settings(nil)["past"] != nil })
	p.want(0, last+" is for reading only again.", "write", "off", "Plans")
	p.is("it is closed", "")
}

// TestSomebodyKnowsTheOldName asks for a folder by the name that it had when it was opened, and for what is in it.
func TestSomebodyKnowsTheOldName(t *testing.T) {
	const its, now = "Finance/Documents/Plans", "Finance/Documents/Plans 2027"
	p := newWriter(t)
	p.fake.Folder(plans + "/Drafts")
	p.want(0, "", "write", "on", "--delete", its)
	p.save("a.txt", "one\n")
	p.want(0, "", "send")
	p.fake.Move(plans, plans+" 2027")
	p.shows("Plans 2027")
	p.soon("it is open under its new name", func() bool { return p.can() == now+" delete" })
	p.want(1, its+" is called "+now+" now\nTry: spoondrive open \""+now+"\"\n", "open", its)
	// Nobody loses deleting by typing what stands there.
	p.want(1, "Try: spoondrive write on --delete \""+now+"\"\n", "write", "on", its)
	p.want(1, "Try: spoondrive write on --delete \""+now+"/Drafts\"\n", "write", "on", its+"/Drafts")
	// What is not there is not there under the new name either, and a file is no folder.
	called := its + " is called " + now + " now, and there is no none in it\nTry: spoondrive "
	p.want(1, called+"open \""+now+"\"\n", "open", its+"/none")
	p.want(1, called+"web \""+now+"\"\n", "web", "--print", its+"/none")
	p.want(1, called+"write on --delete \""+now+"\"\n", "write", "on", its+"/none")
	called = its + "/a.txt is called " + now + "/a.txt now"
	p.want(1, called+", and it is a file\nTry: spoondrive open \""+now+"\"\n", "open", its+"/a.txt")
	p.want(1, called+", and it is a file\nTry: spoondrive write on --delete \""+now+"\"\n", "write", "on", its+"/a.txt")
}

// TestSomebodyKnowsTheOldPlace asks for a folder that a colleague has moved while nothing waited in it.
func TestSomebodyKnowsTheOldPlace(t *testing.T) {
	const its, now = "Finance/Documents/Plans", "Finance/Documents/Archive/Plans"
	p := newWriter(t)
	p.fake.Folder(docs + "/Archive")
	p.want(0, "", "write", "on", "--delete", its)
	// By a program that has ended. What this one has saved there itself it would still find under the old path, and so would all that it starts.
	if err := p.types("Plans/a.txt", "one\n"); err != nil {
		t.Fatal(err)
	}
	p.want(0, "", "send")
	p.fake.Move(plans, docs+"/Archive/Plans")
	// The system remembers a name for a second after the folder has lost it.
	p.within(time.Minute, "it is gone from its old place", func() bool { return exec.Command("ls", p.file(its)).Run() != nil })
	for command, words := range map[string][]string{"open ": {"open", its}, "web ": {"web", "--print", its}, "write on --delete ": {"write", "on", its}} {
		p.want(1, "somebody has moved "+its+" to "+now+"\nTry: spoondrive "+command+now+"\n", words...)
	}
}

// TestSomebodyHasJustMadeIt has a colleague make a folder and send its path along. The drive has listed the folder above it a moment before.
func TestSomebodyHasJustMadeIt(t *testing.T) {
	p := newWriter(t)
	for command, name := range map[string]string{"web": "New 1", "open": "New 2"} {
		at := "Finance/Documents/" + name
		if p.sees("Finance/Documents", name) {
			t.Fatal("it is there before")
		}
		p.want(1, "there is no", command, at)
		// Within five seconds of an answer the drive does not ask again for the same folder.
		time.Sleep(6 * time.Second)
		p.fake.Folder(docs + "/" + name)
		if command == "web" {
			p.want(0, "Shared%20Documents/"+strings.ReplaceAll(name, " ", "%20")+"\n", "web", "--print", at)
			continue
		}
		// There is no screen here, and the folder is what it would have opened.
		p.want(1, "no screen for a file manager\nTry: cd ", "open", at)
	}
}

// TestAContainerKeepsItsFolder starts a drive with --write again after a colleague has given the folder another name. The command line has the old one.
func TestAContainerKeepsItsFolder(t *testing.T) {
	const its, now = "Finance/Documents/Plans", "Finance/Documents/Plans 2027"
	p := newPerson(t)
	p.fake.Folder(plans)
	file := p.secret()
	r, said, ends := p.begin(file, "--write", its, "--delete", "finance/doc")
	p.soon("its folder is open for deleting", func() bool { return p.can() == its+" delete" })
	p.soon("a file is saved there", func() bool { return os.WriteFile(p.file(its+"/a.txt"), []byte("one\n"), 0o644) == nil })
	p.want(0, "", "send")
	if !p.fake.Move(plans, plans+" 2027") {
		t.Fatal("it was not moved")
	}
	p.save("b.txt", "two\n")
	p.want(0, "", "send")
	p.is("while it runs", now+" delete")
	p.stop(r, said, ends)
	r, said, ends = p.begin(file, "--write", its, "--delete", "finance/doc")
	p.soon("the drive is ready", func() bool { return p.can() == now+" delete" })
	p.soon("a file is saved after the restart", func() bool { return os.WriteFile(p.file(now+"/c.txt"), []byte("three\n"), 0o644) == nil })
	if strings.Contains(said.String(), "not open for changes yet") {
		t.Errorf("%s", said.String())
	}
	p.stop(r, said, ends)
	// The command line can mean this one too.
	p.fake.Folder(plans)
	r, said, ends = p.begin(file, "--write", its, "--delete", "finance/doc")
	p.within(time.Minute, "and in a new one with the old name", func() bool {
		time.Sleep(time.Second)
		return p.sees("Finance/Documents", "Plans") && os.WriteFile(p.file(its+"/d.txt"), []byte("four\n"), 0o644) == nil
	})
	p.soon("both are open", func() bool { return p.can() == its+" delete|"+now+" delete" })
	p.stop(r, said, ends)
}

// TestLastYearsFolder has a colleague put the year behind the name of the open folder, and make a new one with the name that it had. Both are open and in
// the list, also after a start, and each of them is closed by itself.
func TestLastYearsFolder(t *testing.T) {
	const old, new = "Finance/Documents/Plans 2026", "Finance/Documents/Plans"
	p := newWriter(t)
	p.want(0, "", "write", "on", "--delete", new)
	p.save("a.txt", "one\n")
	p.want(0, "", "send")
	p.fake.Move(plans, plans+" 2026")
	p.fake.Folder(plans)
	p.shows("Plans 2026")
	p.soon("both are in the list", func() bool { return p.can() == new+" delete|"+old+" delete" })
	p.want(0, "", "down")
	p.want(0, "", "up")
	p.soon("both are in the list after a start", func() bool { return p.can() == new+" delete|"+old+" delete" })
	if out := p.want(0, old+" is for reading only again.", "write", "off", old); strings.Count(out, "again.") != 1 {
		t.Errorf("%s", out)
	}
	p.is("only that one is closed", new+" delete")
	if err := p.types("Plans/b.txt", "two\n"); err != nil {
		t.Error(err)
	}
	if err := p.types("Plans 2026/b.txt", "two\n"); err == nil {
		t.Error("something can be saved in the one that was closed")
	}
	p.want(0, "", "send")
	if got, _ := p.fake.Has(plans + "/b.txt"); string(got) != "two\n" {
		t.Errorf("the server has %q", got)
	}
}

// TestDeletingGoesAlong gives a part of the open folder another name, in which files can be deleted too.
func TestDeletingGoesAlong(t *testing.T) {
	p := newWriter(t, "Drafts/old.txt")
	p.want(0, "", "write", "on", "--delete", "Finance/Documents/Plans/Drafts")
	p.sees("Finance/Documents/Plans/Drafts", "")
	p.fake.Move(plans+"/Drafts", plans+"/Drafts 2")
	p.within(time.Minute, "its new name", func() bool {
		time.Sleep(time.Second)
		return p.sees("Finance/Documents/Plans", "Drafts 2") && p.can() == "Finance/Documents/Plans save|Finance/Documents/Plans/Drafts 2 delete"
	})
	// ls has read there a moment ago, and what programs read is not deleted before they have ended.
	p.soon("something is deleted there", func() bool { return os.Remove(p.file("Finance/Documents/Plans/Drafts 2/old.txt")) == nil })
	p.want(0, "", "send")
	if _, there := p.fake.Has(plans + "/Drafts 2/old.txt"); there {
		t.Error("it is still on SharePoint")
	}
}

// TestWhatIsSaidUnderTheNewName asks and answers with names that nothing has any more.
func TestWhatIsSaidUnderTheNewName(t *testing.T) {
	const its, now = "Finance/Documents/Plans", "Finance/Documents/Plans 2027"
	p := newWriter(t)
	p.want(0, "", "write", "on", "--delete", its)
	// Two versions of a file, which the status names until somebody has looked after them.
	p.save("a.txt", "one\n")
	p.want(0, "", "send")
	p.has("a.txt", "one\n")
	p.save("a.txt", "mine\n")
	p.fake.Put(plans+"/a.txt", fakepoint.File{Data: []byte("theirs\n")})
	p.soon("there are two versions", func() bool { return len(p.status().Conflicts) == 1 })
	p.want(0, "", "down")
	p.settings(func(all map[string]any) {
		// As it is after too much was deleted at once.
		all["braked"], all["braked_in"] = time.Now().Format(time.RFC3339), its
	})
	p.want(0, "", "up")
	p.fake.Move(plans, plans+" 2027")
	p.shows("Plans 2027")
	p.soon("it is open under that name", func() bool { return p.can() == now+" save" })
	if out := p.want(0, `Next: spoondrive write on --delete "`+now+`"`, "status"); !strings.Contains(out, now+"/a.txt") || strings.Contains(out, its+"/a.txt") {
		t.Errorf("the two versions are not where the status has them: %s", out)
	}
	const called = its + " is called " + now + " now, and is open for changes under that name\nTry: spoondrive write on "
	p.want(1, called+`"`+now+`"`, "write", "on", its)
	p.want(1, called+`--delete "`+now+`"`, "write", "on", "--delete", its)
	p.want(0, "", "write", "on", "--delete", now)
	p.is("both again", now+" delete")
	if out := p.want(0, "Deleting is off now in "+now, "write", "on", now); strings.Count(out, "Deleting is off now in") != 1 {
		t.Errorf("%s", out)
	}
	if out, _ := p.run("log"); strings.Contains(out, "in Plans, Plans 2027") {
		t.Errorf("the log has a name that no list shows: %s", out)
	}
}

// TestTwoAreMovedAtOnce has a colleague tidy up. One press on the notification is for both, and the commands say the same.
func TestTwoAreMovedAtOnce(t *testing.T) {
	const its, work = "Finance/Documents/Plans", "Finance/Documents/Work"
	p := newWriter(t)
	p.fake.Folder(docs + "/Work")
	p.want(0, "", "down")
	folder := p.desk()
	p.want(0, "", "up")
	p.within(time.Minute, "the other one can be opened", func() bool { _, code := p.run("write", "on", "--delete", work); return code == 0 })
	if err := errors.Join(p.types("Plans/a.txt", "one\n"), p.types("Work/a.txt", "one\n")); err != nil {
		t.Fatal(err)
	}
	p.want(0, "", "send")
	p.fake.Move(plans, docs+"/Quarter 3/Plans")
	p.fake.Move(docs+"/Work", docs+"/Quarter 3/Work")
	if err := errors.Join(p.types("Plans/b.txt", "two\n"), p.types("Work/b.txt", "two\n")); err != nil {
		t.Fatal(err)
	}
	p.soon("a notification", func() bool { return strings.Contains(told(folder, "notices"), "2 folders are in other places now") })
	if said := told(folder, "notices"); !strings.Contains(said, "--action=yes=Save there") {
		t.Errorf("%s", said)
	}
	const next = `Next: spoondrive write on "Finance/Documents/Quarter 3/Plans"`
	for _, one := range []string{"status", "write"} {
		if out := p.want(0, next, one); strings.Count(out, "somebody has moved it to Finance/Documents/Quarter 3/") != 2 {
			t.Errorf("%s: %s", one, out)
		}
	}
	if err := os.WriteFile(filepath.Join(folder, "press"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	p.soon("both are open there", func() bool {
		return p.can() == "Finance/Documents/Quarter 3/Plans save|Finance/Documents/Quarter 3/Work delete"
	})
	p.want(0, "", "send")
	for _, name := range []string{"Plans", "Work"} {
		if got, _ := p.fake.Has(docs + "/Quarter 3/" + name + "/b.txt"); string(got) != "two\n" {
			t.Errorf("in %s the server has %q", name, got)
		}
	}
	// Whoever has pressed knows it.
	time.Sleep(5 * time.Second)
	if said := told(folder, "notices"); strings.Count(said, "--app-name") != 1 {
		t.Errorf("there was more than one: %s", said)
	}
}

// TestTheNextOneHasItsName has two folders open. A colleague moves one of them into another folder and gives its name to the other one. Once the person has
// opened the new place both are open, each for itself, and what waited for the first one is there.
func TestTheNextOneHasItsName(t *testing.T) {
	const its, work, now = "Finance/Documents/Plans", "Finance/Documents/Work", "Finance/Documents/Quarter 3/Work"
	for _, button := range []bool{false, true} {
		t.Run(fmt.Sprintf("with the button %v", button), func(t *testing.T) {
			p := newWriter(t)
			p.fake.Folder(docs + "/Work")
			p.want(0, "", "down")
			folder := p.desk()
			p.want(0, "", "up")
			p.within(time.Minute, "the other one can be opened", func() bool { _, code := p.run("write", "on", work); return code == 0 })
			if err := errors.Join(p.types("Plans/a.txt", "one\n"), p.types("Work/a.txt", "one\n")); err != nil {
				t.Fatal(err)
			}
			p.want(0, "", "send")
			p.fake.Move(docs+"/Work", docs+"/Quarter 3/Work")
			if err := p.types("Work/b.txt", "two\n"); err != nil {
				t.Fatal(err)
			}
			p.soon("a notification", func() bool { return strings.Contains(told(folder, "notices"), "--action=yes=Save there") })
			p.fake.Move(plans, docs+"/Work")
			p.within(time.Minute, "the drive knows both", func() bool {
				// Somebody looks, and the next listing has the new name.
				p.sees("Finance/Documents", "Work")
				out, _ := p.run("status", "--json")
				return strings.Contains(out, `"taken"`)
			})
			if button {
				if err := os.WriteFile(filepath.Join(folder, "press"), nil, 0o644); err != nil {
					t.Fatal(err)
				}
			} else {
				p.want(0, "", "write", "on", now)
			}
			p.within(time.Minute, "both are open", func() bool { return p.can() == now+" save|"+work+" save" })
			p.want(0, "", "send")
			if got, _ := p.fake.Has(docs + "/Quarter 3/Work/b.txt"); string(got) != "two\n" {
				t.Errorf("the first one has %q", got)
			}
			p.soon("the other one takes what is saved", func() bool { return p.types("Work/c.txt", "three\n") == nil })
			p.want(0, "", "send")
			if got, _ := p.fake.Has(docs + "/Work/c.txt"); string(got) != "three\n" {
				t.Errorf("the other one has %q", got)
			}
			time.Sleep(5 * time.Second)
			if can := p.can(); can != now+" save|"+work+" save" {
				t.Errorf("a moment later it is %s", can)
			}
			p.want(0, "", "write", "off", now)
			p.soon("only that one is closed", func() bool { return p.can() == work+" save" })
		})
	}
}

// TestTheCommandGetsTheNewPlace starts a drive with --write again, after somebody has moved the folder and with a file that waits. The command line has
// the place where it is now, and that is an answer too. Another folder can have the old name by then, and nothing goes into that one.
func TestTheCommandGetsTheNewPlace(t *testing.T) {
	const its, now, other = "Finance/Documents/Plans", "Finance/Documents/Archive/Plans", "Finance/Documents/Other"
	for _, one := range []struct {
		name, write string
		taken       bool
		// goes is whether the file gets to where the folder is, and aside whether it is put aside.
		goes, aside bool
	}{
		{"the new place", now, false, true, false},
		{"the new place, and the old name is taken", now, true, true, false},
		{"another folder, and the old name is taken", other, true, false, true},
		{"the same line, and the old name is taken", its, true, false, false},
	} {
		t.Run(one.name, func(t *testing.T) {
			p := newPerson(t)
			p.fake.Folder(plans)
			p.fake.Folder(docs + "/Archive")
			p.fake.Folder(docs + "/Other")
			file := p.secret()
			r, said, ends := p.begin(file, "--write", its, "finance/doc")
			p.soon("a file is saved there", func() bool { return p.types("Plans/a.txt", "one\n") == nil })
			p.want(0, "", "send")
			p.fake.Move(plans, docs+"/Archive/Plans")
			if err := p.types("Plans/b.txt", "two\n"); err != nil {
				t.Fatal(err)
			}
			p.want(1, "the folder is "+now+" now, and saving is not on there", "send")
			p.stop(r, said, ends)
			if one.taken {
				p.fake.Folder(plans)
			}
			r, said, ends = p.begin(file, "--write", one.write, "finance/doc")
			// A computer that is busy can take a while for that.
			p.within(time.Minute, "only the folder of the command line is open", func() bool { return p.can() == one.write+" save" })
			if one.goes || one.aside {
				p.want(0, "", "send")
			} else {
				p.within(time.Minute, "it says where the folder is", func() bool {
					out, _ := p.run("write")
					return strings.Contains(out, "somebody has moved it to "+now)
				})
				p.want(1, "the folder is "+now+" now, and saving is not on there", "send")
			}
			if got, _ := p.fake.Has(docs + "/Archive/Plans/b.txt"); one.goes != (string(got) == "two\n") {
				t.Errorf("the folder has %q, and the drive says: %s", got, said)
			}
			if got, is := p.fake.Has(plans + "/b.txt"); is {
				t.Errorf("the other folder with that name has %q", got)
			}
			if at := p.rescued("b.txt"); one.aside != (at != "") {
				t.Errorf("it was put aside as %q", at)
			}
			p.stop(r, said, ends)
		})
	}
}

// TestWhatIsOnIsSomewhereElse has a single folder on by its address, and somebody gives that one another name. Nobody can look for it above that.
func TestWhatIsOnIsSomewhereElse(t *testing.T) {
	const why = "nothing is at the address of Finance/Plans any more. Somebody has renamed, moved or deleted it"
	p := newPerson(t)
	p.signIn()
	p.fake.Folder(plans)
	p.fake.Folder(plans + "/Drafts")
	p.want(0, "", "on", p.host+"/sites/finance/Shared%20Documents/Plans")
	p.want(0, "", "write", "on", "Finance/Plans")
	saves := func(name string) {
		t.Helper()
		if err := os.WriteFile(p.file("Finance/Plans/"+name), []byte("one\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	saves("a.txt")
	saves("Drafts/a.txt")
	p.want(0, "", "send")
	p.fake.Move(plans, plans+" 2027")
	saves("b.txt")
	saves("Drafts/c.txt")
	if out := p.want(1, "2 files are not on SharePoint yet: "+why, "send"); !strings.Contains(out, "Finance/Plans/b.txt\n") || !strings.Contains(out, "Finance/Plans/Drafts/c.txt\n") {
		t.Errorf("%s", out)
	}
	// Also when nothing waits, and before any program has looked there.
	p.want(0, "", "write", "off", "--now")
	p.want(0, "", "down")
	p.want(0, "", "up")
	p.want(0, "not there", "status")
	p.want(1, "Finance/Plans: not there", "status", "--ready")
	p.want(0, "not there", "ls", "Plans")
	p.want(1, "you cannot open Finance/Plans", "web", "--print", "Finance/Plans")
	p.want(1, "you cannot open Finance/Plans. Somebody has renamed, moved or deleted it, or you have no right to it any more", "doctor")
}

//go:build !windows

package commands

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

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

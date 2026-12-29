//go:build !windows

package mount

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hanwen/go-fuse/v2/fuse"

	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/fakepoint"
)

// opened is setup with one folder of a library open for changes: Finance/Documents/Work, which has a file in it.
func opened(t *testing.T) (work string, d *drive.Drive, fake *fakepoint.Server) {
	t.Helper()
	folder, _, fake, all := setup(t)
	fake.Put(docs+"/Work/Plan.txt", fakepoint.File{Data: []byte("the old plan"), Modified: time.Now().Add(-time.Hour)})
	for _, l := range all {
		if l.Name == "Finance/Documents" {
			d = l.Drive
		}
	}
	if err := d.Allow([]string{"Work"}, t.TempDir(), teller(t)); err != nil {
		t.Fatal(err)
	}
	return folder + "/Finance/Documents/Work", d, fake
}

// sent has everything go out, and says whether it did.
func sent(t *testing.T, d *drive.Drive) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	if n := d.Settle(ctx); n != 0 {
		t.Errorf("%d changes were not sent: %+v", n, d.Changes())
	}
}

func onServer(fake *fakepoint.Server, name string) string {
	data, there := fake.Has(docs + "/Work/" + name)
	if !there {
		return "nothing"
	}
	return string(data)
}

// Programs that lock a file keep out others on this computer, as on any disk. SharePoint hears nothing of it.
func TestLocksAmongPrograms(t *testing.T) {
	work, d, fake := opened(t)
	file := work + "/Plan.txt"
	open := func() *os.File {
		f, err := os.OpenFile(file, os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		return f
	}
	one, other := open(), open()
	flock := func(f *os.File, how int) error { return syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB) }
	// This is the lock of fcntl. It goes with the open file, or one process could not try it.
	part := func(f *os.File, kind int16, from int64) error {
		return syscall.FcntlFlock(f.Fd(), 37, &syscall.Flock_t{Type: kind, Start: from, Len: 4}) // F_OFD_SETLK
	}
	for _, c := range []struct {
		what string
		err  error
		want error
	}{
		{"the first takes the whole file", flock(one, syscall.LOCK_EX), nil},
		{"the second has to wait", flock(other, syscall.LOCK_EX), syscall.EWOULDBLOCK},
		{"also to read", flock(other, syscall.LOCK_SH), syscall.EWOULDBLOCK},
		{"the first lets go", flock(one, syscall.LOCK_UN), nil},
		{"now the second has it", flock(other, syscall.LOCK_EX), nil},
		{"the first takes a part", part(one, syscall.F_WRLCK, 0), nil},
		{"that part is taken", part(other, syscall.F_WRLCK, 0), syscall.EAGAIN},
		{"the next part is free", part(other, syscall.F_WRLCK, 4), nil},
	} {
		if !errors.Is(c.err, c.want) {
			t.Errorf("%s: %v, want %v", c.what, c.err, c.want)
		}
	}
	// A lock is no reason for a file not to go out.
	if _, err := one.WriteAt([]byte("THE"), 0); err != nil {
		t.Fatal(err)
	}
	one.Close()
	other.Close()
	sent(t, d)
	if is := onServer(fake, "Plan.txt"); is != "THE old plan" {
		t.Errorf("the server has %q", is)
	}
}

func shell(t *testing.T, in, script string) string {
	t.Helper()
	// It goes into the folder by itself: see TestCloseWaitsForPrograms.
	out, err := exec.CommandContext(t.Context(), "sh", "-c", `cd "$1" && eval "$2"`, "sh", in, "set -e; "+script).CombinedOutput()
	if err != nil {
		t.Errorf("%s: %v\n%s", script, err, out)
	}
	return string(out)
}

func TestProgramsWrite(t *testing.T) {
	work, d, fake := opened(t)
	for _, c := range []struct{ does, script, file, want string }{
		{"a new file", `echo one > new.txt`, "new.txt", "one\n"},
		{"more at its end", `echo two >> new.txt; cat new.txt >/dev/null; echo three >> new.txt`, "new.txt", "one\ntwo\nthree\n"},
		{"anew from the start", `echo 2 > Plan.txt`, "Plan.txt", "2\n"},
		{"a place in it", `printf XX | dd of=new.txt bs=1 seek=1 conv=notrunc 2>/dev/null`, "new.txt", "oXX\ntwo\nthree\n"},
		{"a shorter one", `truncate -s 5 new.txt`, "new.txt", "oXX\nt"},
		{"a longer one", `truncate -s 7 new.txt`, "new.txt", "oXX\nt\x00\x00"},
		{"what sed does", `echo hello > a.txt; sed -i s/hello/goodbye/ a.txt`, "a.txt", "goodbye\n"},
		{"what editors do", `echo saved > .goutputstream-X1; mv .goutputstream-X1 Plan.txt`, "Plan.txt", "saved\n"},
		{"with the old one kept", `cp a.txt a.txt~; mv a.txt~ a.bak~; echo next > a.new.tmp; mv a.txt a.old.tmp; mv a.new.tmp a.txt; rm a.old.tmp a.bak~`, "a.txt", "next\n"},
		{"a folder with a folder", `mkdir -p x/y; echo deep > x/y/z.txt`, "x/y/z.txt", "deep\n"},
		{"a name of its own", `mkdir 'New folder'; mv 'New folder' Reports; mkdir 'New folder'; echo 1 > 'New folder/1.txt'; echo 2 > Reports/2.txt; test ! -e Reports/1.txt`, "Reports/2.txt", "2\n"},
		{"an archive", `mkdir /tmp/in$$; echo t > /tmp/in$$/t.txt; tar -C /tmp/in$$ -c t.txt | tar -xp; rm -r /tmp/in$$`, "t.txt", "t\n"},
		{"with its time", `echo p > /tmp/p$$; touch -d 2020-01-02 /tmp/p$$; cp -p /tmp/p$$ p.txt; test "$(stat -c %y p.txt | cut -c-10)" = 2020-01-02; chmod 600 p.txt; rm /tmp/p$$`, "p.txt", "p\n"},
		{"a whole folder with the open one", `mkdir -p /tmp/w$$/all; echo w > /tmp/w$$/all/w.txt; touch -d 2020-01-02 /tmp/w$$; cp -a /tmp/w$$/. .; tar -C /tmp/w$$ -c . | tar -xp; chmod 755 .; rm -r /tmp/w$$`, "all/w.txt", "w\n"},
		{"names with a date", `mkdir 20261228; echo d > 20261228/20261229`, "20261228/20261229", "d\n"},
		{"what Emacs keeps meanwhile", `echo auto > '#e.txt#'; echo e > e.txt; sync '#e.txt#'`, "e.txt", "e\n"},
		{"and is done with", `rm '#e.txt#'; echo f > e.txt`, "e.txt", "f\n"},
		{"one that was put back", `echo one > back.txt; sync back.txt; sleep 3; mv back.txt x.tmp; exec 3>>x.tmp; mv x.tmp back.txt; echo two >&3; exec 3>&-`, "back.txt", "one\ntwo\n"},
		{"what Kate keeps meanwhile", `echo swap > .k.txt.kate-swp; sync .k.txt.kate-swp; sleep 3; echo k > k.txt; rm .k.txt.kate-swp`, "k.txt", "k\n"},
		{"what never has a name", `echo x > gone.txt; rm gone.txt; mkdir gone; rmdir gone; echo there > there.txt`, "there.txt", "there\n"},
	} {
		shell(t, work, c.script)
		if got, err := os.ReadFile(work + "/" + c.file); err != nil || string(got) != c.want {
			t.Errorf("%s: %q here, %v", c.does, got, err)
		}
		sent(t, d)
		if got := onServer(fake, c.file); got != c.want {
			t.Errorf("%s: %q on the server", c.does, got)
		}
	}
	want := []string{"20261228/", "20261228/20261229", "New folder/", "New folder/1.txt", "Plan.txt", "Reports/", "Reports/2.txt", "a.txt", "all/", "all/w.txt", "back.txt", "e.txt", "k.txt", "new.txt", "p.txt", "t.txt", "there.txt", "x/", "x/y/", "x/y/z.txt"}
	var got []string
	for _, p := range fake.Names(docs + "/Work") {
		got = append(got, strings.TrimPrefix(p, docs+"/Work/"))
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("on the server there are %q", got)
	}
	for _, p := range fake.Changed() {
		if !strings.HasPrefix(p, docs+"/Work/") {
			t.Errorf("%s was changed", p)
		}
	}
}

func TestWhatIsOnTheServerStays(t *testing.T) {
	work, d, fake := opened(t)
	fake.Put(docs+"/Work/Old/b.txt", fakepoint.File{Data: []byte("b"), Modified: time.Now()})
	for what, c := range map[string]struct {
		err  error
		want syscall.Errno
	}{
		"delete":        {os.Remove(work + "/Plan.txt"), syscall.EACCES},
		"rename":        {os.Rename(work+"/Plan.txt", work+"/b.txt"), syscall.EACCES},
		"a folder":      {os.Rename(work+"/Old", work+"/New"), syscall.EACCES},
		"empty it":      {os.RemoveAll(work + "/Old"), syscall.EACCES},
		"out of here":   {os.Rename(work+"/Plan.txt", work+"/../b.txt"), syscall.EACCES},
		"elsewhere":     {os.Rename(work+"/Plan.txt", work+"/../../Reports/b.txt"), syscall.EACCES},
		"a second time": {os.Mkdir(work+"/Old", 0o700), syscall.EEXIST},
		"in capitals":   {os.Mkdir(work+"/OLD", 0o700), syscall.EEXIST},
		"a hard link":   {os.Link(work+"/Plan.txt", work+"/b.txt"), syscall.EPERM},
		"a link":        {os.Symlink("Plan.txt", work+"/b.txt"), syscall.EPERM},
		"a bad name":    {os.WriteFile(work+"/a:b.txt", nil, 0o600), syscall.EINVAL},
		"a long name":   {os.WriteFile(work+"/"+strings.Repeat("한", 85), nil, 0o600), 0},
	} {
		if !errors.Is(c.err, c.want) && (c.want != 0 || c.err != nil) {
			t.Errorf("%s: %v", what, c.err)
		}
	}
	if out, err := exec.Command("mv", work+"/Plan.txt", work+"/../../Reports/b.txt").CombinedOutput(); err == nil {
		t.Errorf("moved to another library: %s", out)
	}
	sent(t, d)
	if got := onServer(fake, "Plan.txt"); got != "the old plan" {
		t.Errorf("the plan is %q", got)
	}
	if _, there := fake.Has("/sites/finance/Reports/b.txt"); there {
		t.Error("a copy is in the other library")
	}
}

// TestAllSeeWhatIsWritten has programs with a file open while another one writes to it.
func TestAllSeeWhatIsWritten(t *testing.T) {
	work, d, fake := opened(t)
	big := bytes.Repeat([]byte("0123456789abcde\n"), 1<<16)
	fake.Put(docs+"/Work/big.txt", fakepoint.File{Data: big, Modified: time.Now().Add(-time.Hour)})
	reader, err := os.Open(work + "/big.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if _, err := io.ReadFull(reader, make([]byte, 100)); err != nil {
		t.Fatal(err)
	}
	writer, err := os.OpenFile(work+"/big.txt", os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	want := bytes.Clone(big)
	for _, off := range []int{0, 5000, 1<<19 + 3, len(big) - 2} {
		copy(want[off:], "XYZ")
		if _, err := writer.WriteAt([]byte("XYZ"), int64(off)); err != nil {
			t.Fatal(err)
		}
	}
	want = append(want[:len(big)-2], "XYZ"...)
	look := func(when string) {
		t.Helper()
		got, err := io.ReadAll(io.NewSectionReader(reader, 0, 2<<20))
		if err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s: %d bytes, and not the %d that were written: %v", when, len(got), len(want), err)
		}
		if i, err := reader.Stat(); err != nil || i.Size() != int64(len(want)) {
			t.Errorf("%s: %d long, %v", when, i.Size(), err)
		}
	}
	look("while it is written")
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	sent(t, d)
	look("on the server")
	if got := onServer(fake, "big.txt"); got != string(want) {
		t.Error("the server has something else")
	}
	// Whoever opens it anew has the same file.
	if got, err := os.ReadFile(work + "/big.txt"); err != nil || !bytes.Equal(got, want) {
		t.Errorf("opened again: %d bytes, %v", len(got), err)
	}
}

// throughMemory changes a file the way a database does. It is always a program of its own: a goroutine that waits for the drive because
// of its memory cannot be stopped, and if the drive is in the same process, a collection of garbage waits for both of them forever.
func throughMemory(file string) error {
	f, err := os.OpenFile(file, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	m, err := syscall.Mmap(int(f.Fd()), 0, 12, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_SHARED)
	if err != nil {
		return errors.Join(err, f.Close())
	}
	copy(m[4:], "new")
	// The program closes the file first, and what is in memory comes after that.
	return errors.Join(f.Close(), syscall.Munmap(m))
}

func TestWritingThroughMemory(t *testing.T) {
	work, d, fake := opened(t)
	program := exec.CommandContext(t.Context(), os.Args[0])
	program.Env = append(os.Environ(), "SPOONDRIVE_TEST_MAP="+work+"/Plan.txt")
	if out, err := program.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	for end := time.Now().Add(10 * time.Second); len(d.Changes()) == 0 && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
	}
	sent(t, d)
	if got := onServer(fake, "Plan.txt"); got != "the new plan" {
		t.Errorf("%q", got)
	}
}

// TestAProgramThatTakesItsTime has cut a file off and thinks about what to write.
func TestAProgramThatTakesItsTime(t *testing.T) {
	work, d, fake := opened(t)
	f, err := os.OpenFile(work+"/Plan.txt", os.O_WRONLY|os.O_TRUNC, 0)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(4 * time.Second)
	if got := onServer(fake, "Plan.txt"); got != "the old plan" {
		t.Errorf("%q is on the server while the program is not done", got)
	}
	if _, err := f.WriteString("slowly"); err != nil {
		t.Error(err)
	}
	if err := f.Close(); err != nil {
		t.Error(err)
	}
	sent(t, d)
	if got := onServer(fake, "Plan.txt"); got != "slowly" {
		t.Errorf("%q", got)
	}
}

func TestManyFilesAtOnce(t *testing.T) {
	work, d, fake := opened(t)
	from := t.TempDir()
	for i := range 300 {
		dir := fmt.Sprintf("%s/%d", from, i%7)
		if err := errors.Join(os.MkdirAll(dir, 0o700), os.WriteFile(fmt.Sprintf("%s/%d.txt", dir, i), bytes.Repeat([]byte{byte(i)}, i*31), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	fake.Counts()
	began := time.Now()
	if out, err := exec.Command("cp", "-r", from, work+"/all").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	t.Logf("300 files in %s", time.Since(began))
	if out, err := exec.Command("diff", "-r", from, work+"/all").CombinedOutput(); err != nil {
		t.Errorf("%v %s", err, out)
	}
	sent(t, d)
	for i := range 300 {
		if got := onServer(fake, fmt.Sprintf("all/%d/%d.txt", i%7, i)); got != strings.Repeat(string([]byte{byte(i)}), i*31) {
			t.Errorf("%d: %d bytes", i, len(got))
		}
	}
	if c := fake.Counts(); c["put"] != 300 || c["folder"] != 8 {
		t.Errorf("%v", c)
	}
	if out, err := exec.Command("diff", "-r", from, work+"/all").CombinedOutput(); err != nil {
		t.Errorf("when it is sent: %v %s", err, out)
	}
}

func TestRoomForFileManagers(t *testing.T) {
	work, _, _ := opened(t)
	for _, p := range []string{work, work + "/../../..", work + "/../../../서울 사무소/문서"} {
		var s syscall.Statfs_t
		if err := syscall.Statfs(p, &s); err != nil {
			t.Fatal(err)
		}
		if closed := strings.HasSuffix(p, "문서"); closed != (s.Bavail == 0) {
			t.Errorf("%s has room for %d blocks", p, s.Bavail)
		}
	}
}

func TestWhoMayAsk(t *testing.T) {
	work, d, _ := opened(t)
	if err := errors.Join(syscall.Access(work, 7), syscall.Access(work+"/Plan.txt", 6)); err != nil {
		t.Error(err)
	}
	for _, p := range []string{work + "/..", work + "/../Notes.txt"} {
		if err := syscall.Access(p, 2); !errors.Is(err, syscall.EACCES) {
			t.Errorf("%s: %v", p, err)
		}
	}
	// Somebody else on this computer, who can only look.
	n := &node{tree: &tree{who: Who{true, &Owner{uint32(os.Getuid()), 0}}}, library: Library{Drive: d}, path: "Work", entry: drive.Entry{Folder: true}}
	as := func(uid int) context.Context {
		return fuse.NewContext(t.Context(), &fuse.Caller{Owner: fuse.Owner{Uid: uint32(uid)}})
	}
	if n.may(as(os.Getuid()+1), "Work/b.txt") || n.Access(as(os.Getuid()+1), 2) == 0 {
		t.Error("another person may write")
	}
	if !n.may(as(os.Getuid()), "Work/b.txt") || !n.may(as(0), "Work/b.txt") || n.Access(as(os.Getuid()), 2) != 0 {
		t.Error("the person may not write")
	}
}

// TestWhenItIsClosedAgain has a program write on after the folder was closed for changes.
func TestWhenItIsClosedAgain(t *testing.T) {
	work, d, fake := opened(t)
	f, err := os.Create(work + "/new.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := d.Allow(nil, "", teller(t)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("x"); !errors.Is(err, syscall.EACCES) {
		t.Errorf("%v", err)
	}
	if err := os.WriteFile(work+"/b.txt", nil, 0o600); !errors.Is(err, syscall.EACCES) {
		t.Errorf("%v", err)
	}
	if n := fake.Counts()["write"]; n != 0 {
		t.Errorf("%d requests", n)
	}
}

// TestAReaderOfTheOldVersion has a program keep a file open, and read it only after another one took its place. Elsewhere this
// has cut the new version to the length of the old one.
func TestAReaderOfTheOldVersion(t *testing.T) {
	work, d, fake := opened(t)
	for i, started := range []bool{false, true} {
		old, err := os.Open(work + "/Plan.txt")
		if err != nil {
			t.Fatal(err)
		}
		was := onServer(fake, "Plan.txt")
		buf := make([]byte, 1<<20)
		if started {
			if _, err := old.ReadAt(buf[:4], 0); err != nil {
				t.Error(err)
			}
		}
		fresh := strings.Repeat(fmt.Sprintf("the new plan %d\n", i), 5000)
		f, err := os.OpenFile(work+"/.goutputstream-X7K2M3", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString(fresh); err != nil {
			t.Error(err)
		}
		if err := errors.Join(f.Sync(), os.Rename(f.Name(), work+"/Plan.txt"), f.Close()); err != nil {
			t.Error(err)
		}
		n, err := old.ReadAt(buf, 0)
		if got := string(buf[:n]); got != was && !errors.Is(err, syscall.ESTALE) {
			t.Errorf("the old one: %d bytes, %v", n, err)
		}
		sent(t, d)
		if n, err := old.ReadAt(buf, 0); err == nil && string(buf[:n]) != was {
			t.Errorf("the old one once it is sent: %d bytes, %v", n, err)
		}
		if got := onServer(fake, "Plan.txt"); got != fresh {
			t.Errorf("the server has %d bytes, want %d", len(got), len(fresh))
		}
		if data, err := os.ReadFile(work + "/Plan.txt"); err != nil || string(data) != fresh {
			t.Errorf("%d bytes here, %v", len(data), err)
		}
		old.Close()
	}
	if got := onServer(fake, ".goutputstream-X7K2M3"); got != "nothing" {
		t.Error("the file for one moment went out")
	}
}

// TestWritingGoesOnUnderAnotherName renames a file that a program has open, and the program goes on writing. All of it belongs to
// the new name, also when the first part has been sent meanwhile.
func TestWritingGoesOnUnderAnotherName(t *testing.T) {
	work, d, fake := opened(t)
	for i, step := range []struct{ first, to string }{{"draft.txt", "final.txt"}, {"x.tmp", "Plan.txt"}, {"y.tmp", "Plan.txt"}} {
		f, err := os.OpenFile(work+"/"+step.first, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		want := fmt.Sprintf("the first part %d\n", i)
		if _, err := f.WriteString(want); err != nil {
			t.Error(err)
		}
		if err := errors.Join(f.Sync(), os.Rename(work+"/"+step.first, work+"/"+step.to)); err != nil {
			t.Fatal(err)
		}
		if i > 0 {
			// The first part is on the server before the rest is written.
			sent(t, d)
			if got := onServer(fake, step.to); got != want {
				t.Errorf("%s: %q was sent, want %q", step.to, got, want)
			}
		}
		if _, err := f.WriteString("and the rest\n"); err != nil {
			t.Error(err)
		}
		want += "and the rest\n"
		if err := f.Close(); err != nil {
			t.Error(err)
		}
		if got, err := os.ReadFile(work + "/" + step.to); err != nil || string(got) != want {
			t.Errorf("%s: %q here, %v", step.to, got, err)
		}
		sent(t, d)
		if got := onServer(fake, step.to); got != want {
			t.Errorf("%s: %q on the server, want %q", step.to, got, want)
		}
		if _, err := os.Stat(work + "/" + step.first); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s is still there: %v", step.first, err)
		}
	}
}

// TestTheEndOfAFile has somebody else save a file that a program here goes on writing to. The program goes by its own version, or it
// would write over what it wrote before.
func TestTheEndOfAFile(t *testing.T) {
	work, d, fake := opened(t)
	f, err := os.OpenFile(work+"/Plan.txt", os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := os.Open(work + "/Plan.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	want := "the old plan"
	write := func(n int) {
		t.Helper()
		line := fmt.Sprintf(", line %d", n)
		if _, err := f.WriteString(line); err != nil {
			t.Error(err)
		}
		want += line
	}
	write(1)
	write(2)
	if err := f.Sync(); err != nil {
		t.Error(err)
	}
	fake.Put(docs+"/Work/Plan.txt", fakepoint.File{Data: []byte("theirs"), Modified: time.Now()})
	sent(t, d)
	write(3)
	for _, of := range []*os.File{f, reader} {
		if i, err := of.Stat(); err != nil || i.Size() != int64(len(want)) {
			t.Errorf("%d bytes, want %d: %v", i.Size(), len(want), err)
		}
	}
	write(4)
	if err := f.Close(); err != nil {
		t.Error(err)
	}
	if buf, err := io.ReadAll(reader); err != nil || string(buf) != want {
		t.Errorf("a reader has %q, %v", buf, err)
	}
	sent(t, d)
	names := fake.Names(docs + "/Work")
	if len(names) != 2 || onServer(fake, "Plan.txt") != "theirs" {
		t.Fatalf("%q", names)
	}
	if got, _ := fake.Has(names[0]); string(got) != want {
		t.Errorf("%s has %q, want %q", names[0], got, want)
	}
}

// TestTheSizeUnderAnotherName changes a file and puts it out of the way. All that is asked about it then is about what it is here.
func TestTheSizeUnderAnotherName(t *testing.T) {
	work, d, fake := opened(t)
	f, err := os.OpenFile(work+"/Plan.txt", os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt([]byte("the old plan, and more"), 0); err != nil {
		t.Error(err)
	}
	if err := errors.Join(f.Close(), os.Rename(work+"/Plan.txt", work+"/Plan.txt~")); err != nil {
		t.Fatal(err)
	}
	if i, err := os.Stat(work + "/Plan.txt~"); err != nil || i.Size() != 22 {
		t.Errorf("%v, %v", i, err)
	}
	if err := os.Truncate(work+"/Plan.txt~", 7); err != nil {
		t.Error(err)
	}
	if data, err := os.ReadFile(work + "/Plan.txt~"); err != nil || string(data) != "the old" {
		t.Errorf("%q, %v", data, err)
	}
	if err := os.Rename(work+"/Plan.txt~", work+"/Plan.txt"); err != nil {
		t.Error(err)
	}
	sent(t, d)
	if got := onServer(fake, "Plan.txt"); got != "the old" {
		t.Errorf("%q", got)
	}
	// One that is only for reading has no other time either.
	if err := os.Chtimes(work+"/..", time.Now(), time.Now()); !errors.Is(err, os.ErrPermission) {
		t.Errorf("the folder above it: %v", err)
	}
}

// TestAnyDescriptorAsksTheDisk has a file saved by a program that did not write it, as sync(1) does.
func TestAnyDescriptorAsksTheDisk(t *testing.T) {
	work, d, _ := opened(t)
	f, err := os.Create(work + "/x.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString("text"); err != nil {
		t.Fatal(err)
	}
	if all := d.Changes(); len(all) != 1 || !all[0].Open {
		t.Fatalf("%+v", all)
	}
	shell(t, work, "sync x.txt")
	if all := d.Changes(); len(all) != 1 || all[0].Open {
		t.Errorf("it is not on the disk: %+v", all)
	}
}

// TestAnotherProgramLooks has an editor go on with a version that it has read, while a file manager reads the one that somebody else
// has saved since.
func TestAnotherProgramLooks(t *testing.T) {
	t.Run("and the editor does not", func(t *testing.T) { anotherLooks(t, false, false) })
	t.Run("and the editor too", func(t *testing.T) { anotherLooks(t, true, false) })
	t.Run("and had the old one before the editor", func(t *testing.T) { anotherLooks(t, false, true) })
}

func anotherLooks(t *testing.T, again, first bool) {
	work, d, fake := opened(t)
	if first {
		// Now the system has it, and could give it to the editor by itself.
		shell(t, work, "cat Plan.txt")
	}
	// It reads the file when it hears "read", writes into it when it hears "write", and swaps it for another one when it hears "swap".
	editor := exec.CommandContext(t.Context(), "perl", "-e", `$| = 1; chdir $ARGV[0] or die; $n = 0; while (<STDIN>) {
		if (/read/) { open(F, "<", "Plan.txt") or die $!; local $/; $text = <F>; close F }
		if (/write/) { $text .= ++$n; open(F, ">", "Plan.txt") or die $!; print F $text; close F or die $! }
		if (/swap/) { $text .= ++$n; open(F, ">", "x.tmp") or die $!; print F $text; close F or die $!; rename("x.tmp", "Plan.txt") or die $! }
		print "$text\n" }`, work)
	in, err := editor.StdinPipe()
	out, oerr := editor.StdoutPipe()
	if err := errors.Join(err, oerr, editor.Start()); err != nil {
		t.Fatal(err)
	}
	defer func() { in.Close(); _ = editor.Wait() }()
	answers := bufio.NewScanner(out)
	does := func(what, want string) {
		t.Helper()
		fmt.Fprintln(in, what)
		if answers.Scan(); answers.Text() != want {
			t.Fatalf("%s: it has %q, want %q", what, answers.Text(), want)
		}
	}
	elsewhere := func(text string) {
		t.Helper()
		fake.Put(docs+"/Work/Plan.txt", fakepoint.File{Data: []byte(text), Modified: time.Now()})
		// Listings are used again for a while.
		d.Close()
		d.Reopen()
		for range 100 {
			if shell(t, work, "cat Plan.txt") == text {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatal("the new version does not come")
	}
	is := func(name, want string) {
		t.Helper()
		sent(t, d)
		if got := onServer(fake, name); got != want {
			t.Errorf("%s is %q on the server, want %q", name, got, want)
		}
	}
	copies := func() (all []string) {
		for _, p := range fake.Names(docs + "/Work") {
			if name := path.Base(p); strings.Contains(name, "conflict") {
				all = append(all, name)
			}
		}
		return all
	}

	does("read", "the old plan")
	elsewhere("theirs")
	if again {
		// The system would answer this by itself, because cat was first.
		does("read", "theirs")
		does("write", "theirs1")
		is("Plan.txt", "theirs1")
		if all := copies(); len(all) != 0 {
			t.Errorf("there are %q", all)
		}
		return
	}
	does("write", "the old plan1")
	is("Plan.txt", "theirs")
	one := copies()
	if len(one) != 1 {
		t.Fatalf("there are %q", one)
	}
	is(one[0], "the old plan1")
	// The system had one file of that name, with what the editor wrote. Now there are two.
	for name, want := range map[string]string{"Plan.txt": "theirs", one[0]: "the old plan1"} {
		if got := shell(t, work, "cat '"+name+"'"); got != want {
			t.Errorf("%s is %q here, want %q", name, got, want)
		}
	}
	// The next one goes there too, whichever way it is saved.
	does("swap", "the old plan12")
	is("Plan.txt", "theirs")
	is(one[0], "the old plan12")
}

// program is one that does what it hears, each time in the same process.
type program struct {
	does func(what string) (said string)
}

func begins(t *testing.T, in string) program {
	t.Helper()
	c := exec.CommandContext(t.Context(), "perl", "-e", `$| = 1; chdir $ARGV[0] or die; while (<STDIN>) { chomp; ($do, $arg) = split(/ /, $_, 2); $said = "ok";
		if ($do eq "read") { open(F, "<", "Plan.txt") or die $!; local $/; $said = <F>; close F }
		if ($do eq "open") { open(R, $arg, "Plan.txt") or die $! }
		if ($do eq "reads") { local $/; $said = <R> }
		if ($do eq "writes") { seek(R, 0, 0); syswrite(R, $arg) }
		if ($do eq "close") { close R }
		if ($do eq "write") { open(F, ">", "Plan.txt") or die $!; print F $arg; close F or die $! }
		if ($do eq "swap") { open(F, ">", "x$$.tmp") or die $!; print F $arg; close F or die $!; rename("x$$.tmp", "Plan.txt") or die $! }
		if ($do eq "vim") { rename("Plan.txt", "Plan.txt~") or die $!; open(F, ">", "Plan.txt") or die $!; print F $arg; close F or die $!; unlink("Plan.txt~") or die $! }
		print "$said\n" }`, in)
	c.Stderr = os.Stderr
	to, err := c.StdinPipe()
	from, ferr := c.StdoutPipe()
	if err := errors.Join(err, ferr, c.Start()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { to.Close(); _ = c.Wait() })
	answers := bufio.NewScanner(from)
	return program{func(what string) string {
		t.Helper()
		fmt.Fprintln(to, what)
		if !answers.Scan() {
			t.Fatalf("%s: the program ended", what)
		}
		return answers.Text()
	}}
}

// TestTwoProgramsAndSomebodyElsewhere has an editor with an old version on the screen, while another program here goes on from what
// somebody elsewhere has saved. What that one saved is still there at the end.
func TestTwoProgramsAndSomebodyElsewhere(t *testing.T) {
	const theirs, old = "theirs, which is a longer text", "the old plan, of the editor"
	for name, does := range map[string]func(editor, other program, saved func()){
		"the other one has saved, and the editor writes": func(editor, other program, saved func()) {
			editor.does("read")
			saved()
			other.does("read")
			other.does("swap " + theirs + ", of the other one")
			editor.does("write " + old)
		},
		"and the editor puts the file out of the way": func(editor, other program, saved func()) {
			editor.does("read")
			saved()
			other.does("read")
			other.does("swap " + theirs + ", of the other one")
			editor.does("vim " + old)
		},
		// The system answers the editor by itself.
		"both have read it at the same time": func(editor, other program, saved func()) {
			editor.does("open <")
			other.does("read")
			editor.does("reads")
			saved()
			other.does("read")
			editor.does("swap " + old)
		},
		"both have read it, and the editor could write": func(editor, other program, saved func()) {
			editor.does("open +<")
			other.does("read")
			editor.does("reads")
			editor.does("close")
			saved()
			other.does("read")
			editor.does("write " + old)
		},
		"the other one is still writing": func(editor, other program, saved func()) {
			editor.does("read")
			saved()
			other.does("open +<")
			other.does("writes THEIRS")
			editor.does("write " + old)
			other.does("close")
		},
	} {
		t.Run(name, func(t *testing.T) {
			// In some of these the order of a map in the drive counts.
			for range 3 {
				work, d, fake := opened(t)
				does(begins(t, work), begins(t, work), func() {
					fake.Put(docs+"/Work/Plan.txt", fakepoint.File{Data: []byte(theirs), Modified: time.Now()})
					d.Close()
					d.Reopen()
					for range 100 {
						if i, err := os.Stat(work + "/Plan.txt"); err == nil && i.Size() == int64(len(theirs)) {
							return
						}
						time.Sleep(50 * time.Millisecond)
					}
					t.Fatal("the new version does not come")
				})
				sent(t, d)
				var all []string
				for _, p := range fake.Names(docs + "/Work") {
					all = append(all, onServer(fake, path.Base(p)))
				}
				has := func(text string) bool {
					return slices.ContainsFunc(all, func(one string) bool { return strings.Contains(strings.ToLower(one), text) })
				}
				if len(all) != 2 || !has(theirs) || !has(old) {
					t.Errorf("the server has %q", all)
				}
			}
		})
	}
}

// TestDeletedBehindOthers copies a file into another folder behind many others, and deletes the first one. One came from the server, and one
// was saved here a moment before and read since. Nobody has either of them open.
func TestDeletedBehindOthers(t *testing.T) {
	for _, name := range []string{"Plan.txt", "own.txt"} {
		t.Run(name, func(t *testing.T) {
			work, d, fake := opened(t)
			d.Brake = free{}
			d.AllowDeleting([]string{"Work"})
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			must(os.Mkdir(work+"/out", 0o755))
			must(os.WriteFile(work+"/own.txt", []byte("own"), 0o644))
			must(os.WriteFile(work+"/out/first.txt", []byte("first"), 0o644))
			sent(t, d)
			data, err := os.ReadFile(work + "/" + name)
			must(err)
			// The others are on their way for much longer than a program waits.
			fake.Break(fakepoint.Faults{Slow: 2 * time.Second})
			defer fake.Break(fakepoint.Faults{})
			for i := range 80 {
				must(os.WriteFile(fmt.Sprintf("%s/out/photo%03d.jpg", work, i), []byte("a photo"), 0o644))
			}
			must(os.WriteFile(work+"/out/"+name, data, 0o644))
			began := time.Now()
			err = os.Remove(work + "/" + name)
			if took := time.Since(began); err != nil || took > 10*time.Second {
				t.Errorf("%v after %v", err, took)
			}
			fake.Break(fakepoint.Faults{})
			sent(t, d)
			if left, copied := onServer(fake, name), onServer(fake, "out/"+name); left != "nothing" || copied != string(data) {
				t.Errorf("the server has %q, and %q for the copy", left, copied)
			}
		})
	}
}

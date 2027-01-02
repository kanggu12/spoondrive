package mount

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/fakepoint"
	"github.com/kanggu12/spoondrive/internal/sharepoint"
)

// desk is a drive with the folder Plans open for changes.
type desk struct {
	*testing.T
	mount *Mount
	fake  *fakepoint.Server
	drive *drive.Drive
	// folder is where the open one is.
	folder string
}

func newDesk(t *testing.T) *desk {
	t.Helper()
	if os.Getenv("SPOONDRIVE_THROWAWAY") == "" {
		t.Skip("this puts a drive on the system, and runs only on one that is thrown away")
	}
	fake := fakepoint.New().Sample()
	fake.Folder(docs + "/Plans")
	fake.Put(docs+"/Plans/Old.txt", fakepoint.File{Data: []byte("the old plan\n"), Modified: time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)})
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	sessions := &sharepoint.Sessions{}
	if err := sessions.Save(server.URL, "FedAuth="+fake.SignIn()); err != nil {
		t.Fatal(err)
	}
	files := sharepoint.NewServer(server.URL, sessions, "test").Files(docs, "/sites/finance")
	d := drive.New(files, drive.NewMemory(64<<20), nil, "test")
	if err := d.Allow([]string{"Plans"}, t.TempDir(), teller(t)); err != nil {
		t.Fatal(err)
	}
	free := Free()
	m, err := New(free[len(free)-1], Who{}, func(library, file string, err error) { t.Logf("%s: %s: %v", library, file, err) })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := m.Close(true); err != nil {
			t.Error(err)
		}
		if err := d.Allow(nil, "", teller(t)); err != nil {
			t.Error(err)
		}
	})
	m.Set([]Library{{Name: "Finance/Documents", Drive: d}})
	return &desk{t, m, fake, d, filepath.Join(m.Folder(), "Finance", "Documents", "Plans")}
}

func (d *desk) in(name string) string { return filepath.Join(d.folder, filepath.FromSlash(name)) }

func (d *desk) write(name, text string) {
	d.Helper()
	if err := os.WriteFile(d.in(name), []byte(text), 0o644); err != nil {
		d.Error(err)
	}
}

func (d *desk) read(name string) string {
	data, err := os.ReadFile(d.in(name))
	if err != nil {
		return err.Error()
	}
	return string(data)
}

// sent waits until everything is on the server, and compares what is there in the open folder.
func (d *desk) sent(want map[string]string) {
	d.Helper()
	// Windows tells of a file that was closed a moment later.
	for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		if d.drive.Settle(d.Context()) == 0 && d.same(want) == "" {
			break
		}
	}
	if differs := d.same(want); differs != "" {
		d.Errorf("%s\nit has %q, and this waits: %+v", differs, d.fake.Names(docs+"/Plans"), d.drive.Changes())
	}
	for _, p := range d.fake.Changed() {
		if !strings.HasPrefix(p, docs+"/Plans/") {
			d.Errorf("%s was changed", p)
		}
	}
}

func (d *desk) same(want map[string]string) string {
	names := []string{}
	for name, text := range want {
		names = append(names, docs+"/Plans/"+name)
		if strings.HasSuffix(name, "/") {
			continue
		}
		if data, _ := d.fake.Has(docs + "/Plans/" + name); string(data) != text {
			return fmt.Sprintf("%s has %.60q, want %.60q", name, data, text)
		}
	}
	slices.Sort(names)
	if got := d.fake.Names(docs + "/Plans"); !slices.Equal(got, names) {
		return fmt.Sprintf("the server has %q, want %q", got, names)
	}
	return ""
}

// refused looks whether a program hears that it may not do this.
func (d *desk) refused(what string, err error) {
	d.Helper()
	if !errors.Is(err, os.ErrPermission) {
		d.Errorf("%s: %v", what, err)
	}
}

func TestProgramsSave(t *testing.T) {
	d := newDesk(t)
	d.write("New.txt", "new\n")
	if got := d.read("New.txt"); got != "new\n" {
		t.Errorf("%q", got)
	}
	if i, err := os.Stat(d.in("NEW.TXT")); err != nil || i.Size() != 4 {
		t.Errorf("%v %v", i, err)
	}
	// In any case, as people type it, and with a folder in between.
	if err := os.MkdirAll(d.in("2027/May"), 0o755); err != nil {
		t.Fatal(err)
	}
	shouted := filepath.Join(strings.ToUpper(d.folder), "2027", "MAY", "회의록 #1 100%.txt")
	if err := os.WriteFile(shouted, []byte("안녕하세요\n"), 0o644); err != nil {
		t.Error(err)
	}
	// Over the one that is there, at its end, and shorter.
	d.write("old.TXT", "the new plan\n")
	f, err := os.OpenFile(d.in("New.txt"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("more\n"); err != nil {
		t.Error(err)
	}
	if err := f.Sync(); err != nil {
		t.Error(err)
	}
	if err := f.Close(); err != nil {
		t.Error(err)
	}
	d.write("Short.txt", "a long line\n")
	if err := os.Truncate(d.in("Short.txt"), 6); err != nil {
		t.Error(err)
	}
	at := time.Date(2025, 3, 4, 5, 6, 8, 0, time.UTC)
	if err := os.Chtimes(d.in("Short.txt"), at, at); err != nil {
		t.Error(err)
	}
	if i, err := os.Stat(d.in("Short.txt")); err != nil || !i.ModTime().Equal(at) || i.Size() != 6 {
		t.Errorf("%v %v", i, err)
	}
	if err := os.Chmod(d.in("Short.txt"), 0o444); err != nil {
		t.Error(err)
	}
	// What is only here can go and get another name.
	d.write("Gone.txt", "x")
	if err := os.Remove(d.in("Gone.txt")); err != nil {
		t.Error(err)
	}
	if err := os.Mkdir(d.in("New folder"), 0o755); err != nil {
		t.Error(err)
	}
	if err := os.Rename(d.in("New folder"), d.in("Team")); err != nil {
		t.Error(err)
	}
	d.write("Draft.txt", "draft\n")
	if err := os.Rename(d.in("Draft.txt"), d.in("Final.txt")); err != nil {
		t.Error(err)
	}
	if err := os.Rename(d.in("Final.txt"), d.in("final.txt")); err != nil {
		t.Error(err)
	}
	all := map[string]string{"New.txt": "new\nmore\n", "2027/": "", "2027/May/": "", "2027/May/회의록 #1 100%.txt": "안녕하세요\n", "Old.txt": "the new plan\n", "Short.txt": "a long", "Team/": "", "final.txt": "draft\n"}
	d.sent(all)

	// What is on the server stays, and so does everything next to the folder.
	d.refused("deleting", os.Remove(d.in("Old.txt")))
	d.refused("deleting what was made here", os.Remove(d.in("New.txt")))
	d.refused("deleting a folder", os.Remove(d.in("Team")))
	d.refused("deleting with all that is in it", os.RemoveAll(d.in("2027")))
	d.refused("renaming", os.Rename(d.in("Old.txt"), d.in("Older.txt")))
	d.refused("moving away", os.Rename(d.in("Old.txt"), filepath.Join(filepath.Dir(d.folder), "Old.txt")))
	d.refused("the folder itself", os.Rename(d.folder, d.folder+" 2"))
	beside := filepath.Join(filepath.Dir(d.folder), "Notes.txt")
	d.refused("beside it", os.WriteFile(beside, []byte("x"), 0o644))
	d.refused("a new one beside it", os.WriteFile(filepath.Join(filepath.Dir(d.folder), "x.txt"), []byte("x"), 0o644))
	d.refused("a folder beside it", os.Mkdir(filepath.Join(filepath.Dir(d.folder), "x"), 0o755))
	d.refused("in the site", os.WriteFile(filepath.Join(m(d), "Finance", "x.txt"), []byte("x"), 0o644))
	d.refused("on the drive", os.WriteFile(filepath.Join(m(d), "x.txt"), []byte("x"), 0o644))
	for _, name := range []string{"Old.txt", "New.txt"} {
		if _, err := os.Stat(d.in(name)); err != nil {
			t.Errorf("%s is gone: %v", name, err)
		}
	}
	d.sent(all)
}

func m(d *desk) string { return d.mount.Folder() }

// TestSavingInSteps saves as Word and others do: a new file takes the place of the old one, which was put out of the way.
func TestSavingInSteps(t *testing.T) {
	d := newDesk(t)
	d.write("~$Old.txt", "minji")
	d.write("~WRD0001.tmp", "the new plan\n")
	if err := os.Rename(d.in("Old.txt"), d.in("~WRL0002.tmp")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(d.in("~WRD0001.tmp"), d.in("Old.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(d.in("~WRL0002.tmp")); err != nil {
		t.Error(err)
	}
	if err := os.Remove(d.in("~$Old.txt")); err != nil {
		t.Error(err)
	}
	d.sent(map[string]string{"Old.txt": "the new plan\n"})
	if puts := d.fake.Changed(); len(puts) != 1 {
		t.Errorf("more than one version went out: %q", puts)
	}

	// ReplaceFile does all of this in one call, and takes over what it finds out about the old file.
	d.write("next.tmp", "the plan after that\n")
	replace := windows.NewLazySystemDLL("kernel32.dll").NewProc("ReplaceFileW")
	name := func(n string) uintptr { p, _ := windows.UTF16PtrFromString(d.in(n)); return uintptr(unsafe.Pointer(p)) }
	if ok, _, err := replace.Call(name("Old.txt"), name("next.tmp"), 0, 0, 0, 0); ok == 0 {
		t.Errorf("ReplaceFile: %v", err)
	}
	d.sent(map[string]string{"Old.txt": "the plan after that\n"})
	if puts := d.fake.Changed(); len(puts) != 2 {
		t.Errorf("more than one version went out for each: %q", puts)
	}
}

// TestMain is also the program that writes through its memory.
func TestMain(m *testing.M) {
	if file := os.Getenv("SPOONDRIVE_TEST_MAP"); file != "" {
		if err := throughMemory(file); err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// mapped is what a program writes through its memory.
func mapped() []byte {
	const size = 3<<20 + 5
	return bytes.Repeat([]byte("spoon"), size/5+1)[:size]
}

// throughMemory makes a file as programs do that have it in their memory. It is always a program of its own: a thread that touches such memory waits for
// the drive and cannot be stopped. If the drive is in the same process, a collection of garbage waits for that thread, and the drive for the collection.
// Nothing goes on then, and the process does not even end.
func throughMemory(file string) error {
	want := mapped()
	f, err := os.OpenFile(file, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return err
	}
	size := uintptr(len(want))
	h, err := windows.CreateFileMapping(windows.Handle(f.Fd()), nil, windows.PAGE_READWRITE, 0, uint32(size), nil)
	if err != nil {
		return errors.Join(err, f.Close())
	}
	at, err := windows.MapViewOfFile(h, windows.FILE_MAP_WRITE, 0, 0, size)
	if err != nil {
		return errors.Join(err, windows.CloseHandle(h), f.Close())
	}
	copy(unsafe.Slice((*byte)(*(*unsafe.Pointer)(unsafe.Pointer(&at))), size), want)
	return errors.Join(windows.FlushViewOfFile(at, size), windows.UnmapViewOfFile(at), windows.CloseHandle(h), f.Close())
}

// TestThroughMemory writes to a file as programs do that have it in their memory.
func TestThroughMemory(t *testing.T) {
	d := newDesk(t)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithTimeout(t.Context(), 2*time.Minute)
	defer stop()
	program := exec.CommandContext(ctx, self)
	program.Env = append(os.Environ(), "SPOONDRIVE_TEST_MAP="+d.in("mapped.bin"))
	if out, err := program.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	want := mapped()
	if got, err := os.ReadFile(d.in("mapped.bin")); err != nil || !bytes.Equal(got, want) {
		t.Errorf("%d bytes, %v", len(got), err)
	}
	d.sent(map[string]string{"Old.txt": "the old plan\n", "mapped.bin": string(want)})
}

// TestAllSeeTheSame reads a file that another program writes to.
func TestAllSeeTheSame(t *testing.T) {
	d := newDesk(t)
	reader, err := os.Open(d.in("Old.txt"))
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	writer, err := os.OpenFile(d.in("Old.txt"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.WriteAt([]byte("THE OLD PLAN, AND MORE\n"), 0); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 100)
	n, err := reader.ReadAt(buf, 0)
	if string(buf[:n]) != "THE OLD PLAN, AND MORE\n" || !errors.Is(err, io.EOF) {
		t.Errorf("%q %v", buf[:n], err)
	}
	if err := writer.Close(); err != nil {
		t.Error(err)
	}
	d.sent(map[string]string{"Old.txt": "THE OLD PLAN, AND MORE\n"})
}

// TestTheEndOfAFile has somebody else save a file that a program here goes on writing to. Windows puts each part where the drive says
// that the file ends, and that has to be the one of the program.
func TestTheEndOfAFile(t *testing.T) {
	d := newDesk(t)
	f, err := os.OpenFile(d.in("Old.txt"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	want := "the old plan\n"
	for i := range 6 {
		line := fmt.Sprintf("line %d\n", i)
		if _, err := f.WriteString(line); err != nil {
			t.Error(err)
		}
		if want += line; i == 1 {
			if err := f.Sync(); err != nil {
				t.Error(err)
			}
			d.fake.Put(docs+"/Plans/Old.txt", fakepoint.File{Data: []byte("theirs"), Modified: time.Now()})
			d.drive.Settle(t.Context())
			// Windows keeps a size for a second.
			time.Sleep(1200 * time.Millisecond)
		}
	}
	if err := f.Close(); err != nil {
		t.Error(err)
	}
	name := ""
	for _, p := range d.fake.Names(docs + "/Plans") {
		if strings.Contains(p, "(conflict ") {
			name = strings.TrimPrefix(p, docs+"/Plans/")
		}
	}
	d.sent(map[string]string{"Old.txt": "theirs", name: want})
}

// TestEditor is another program for TestAnotherProgramLooks: it has a text, and does with it what it reads.
func TestEditor(t *testing.T) {
	p := os.Getenv("SPOONDRIVE_EDITOR")
	if p == "" {
		t.Skip("this is a part of another test")
	}
	text := ""
	for in := bufio.NewScanner(os.Stdin); in.Scan(); {
		var err error
		switch what := in.Text(); what {
		case "read":
			var data []byte
			data, err = os.ReadFile(p)
			text = string(data)
		case "write":
			text += "1"
			err = os.WriteFile(p, []byte(text), 0o644)
		case "swap", "aside":
			text += "2"
			err = os.WriteFile(p+".tmp", []byte(text), 0o644)
			if err == nil && what == "aside" {
				err = os.Rename(p, p+"~")
			}
			err = errors.Join(err, os.Rename(p+".tmp", p))
		}
		fmt.Println("has", text, err)
	}
}

// TestAnotherProgramLooks has an editor go on with a version that it has read, while another program reads the one that somebody else
// has saved since.
func TestAnotherProgramLooks(t *testing.T) {
	for _, how := range []string{"write", "swap", "aside"} {
		t.Run(how, func(t *testing.T) {
			d := newDesk(t)
			editor := exec.CommandContext(t.Context(), os.Args[0], "-test.run", "^TestEditor$")
			editor.Env = append(os.Environ(), "SPOONDRIVE_EDITOR="+d.in("Old.txt"))
			in, err := editor.StdinPipe()
			out, oerr := editor.StdoutPipe()
			if err := errors.Join(err, oerr, editor.Start()); err != nil {
				t.Fatal(err)
			}
			answers := bufio.NewScanner(out)
			does := func(what, want string) {
				t.Helper()
				fmt.Fprintln(in, what)
				for answers.Scan() {
					if got, ours := strings.CutPrefix(answers.Text(), "has "); ours {
						if got != want+" <nil>" {
							t.Errorf("%s: %q, want %q", what, got, want)
						}
						return
					}
				}
				t.Fatal("the editor is gone")
			}
			elsewhere := func(text string) {
				t.Helper()
				d.fake.Put(docs+"/Plans/Old.txt", fakepoint.File{Data: []byte(text), Modified: time.Now()})
				d.drive.Close()
				d.drive.Reopen()
				for end := time.Now().Add(10 * time.Second); d.read("Old.txt") != text; time.Sleep(100 * time.Millisecond) {
					if time.Now().After(end) {
						t.Fatal("the new version does not come")
					}
				}
			}
			elsewhere("begin")
			does("read", "begin")
			elsewhere("theirs")
			mark := map[string]string{"write": "1", "swap": "2", "aside": "2"}[how]
			does(how, "begin"+mark)
			name := ""
			// Windows tells of a file that was closed a moment later.
			for end := time.Now().Add(20 * time.Second); name == "" && time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
				d.drive.Settle(t.Context())
				for _, p := range d.fake.Names(docs + "/Plans") {
					if strings.Contains(p, "(conflict ") {
						name = strings.TrimPrefix(p, docs+"/Plans/")
					}
				}
			}
			d.sent(map[string]string{"Old.txt": "theirs", name: "begin" + mark})
			for name, want := range map[string]string{"Old.txt": "theirs", name: "begin" + mark} {
				if got := d.read(name); got != want {
					t.Errorf("%s is %q here, want %q", name, got, want)
				}
			}
			// It reads the new one, and goes on from there.
			does("read", "theirs")
			does(how, "theirs"+mark)
			d.sent(map[string]string{"Old.txt": "theirs" + mark, name: "begin" + mark})
			in.Close()
			_ = editor.Wait()
		})
	}
}

// TestToolsOfWindows copies and moves with what comes with Windows.
func TestToolsOfWindows(t *testing.T) {
	d := newDesk(t)
	from := t.TempDir()
	want := map[string]string{"Old.txt": "the old plan\n", "tree/": "", "tree/a/": "", "tree/a/deep/": "", "shell/": ""}
	for _, one := range []string{"one.txt", "two.txt", "tree/a/three.txt", "tree/a/deep/네 번째.txt", "shell/five.txt", "shell/six.bin"} {
		p := filepath.Join(from, filepath.FromSlash(one))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		text := strings.Repeat(one+"\n", 10_000)
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		// Files that came from the Internet have a mark beside them, which SharePoint has no place for.
		if err := os.WriteFile(p+":Zone.Identifier", []byte("[ZoneTransfer]\r\nZoneId=3\r\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		want[one] = text
	}
	run := func(script string) {
		t.Helper()
		c := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", "$ErrorActionPreference = 'Stop'; $from = $env:FROM; $to = $env:TO; "+script)
		c.Env = append(os.Environ(), "FROM="+from, "TO="+d.folder)
		began := time.Now()
		out, err := c.CombinedOutput()
		t.Logf("%s (%s) %s", script, time.Since(began).Round(time.Millisecond), out)
		if err != nil {
			t.Errorf("%s: %v", script, err)
		}
	}
	run(`Copy-Item "$from\one.txt" $to`)
	run(`cmd /c copy /y "$from\two.txt" "$to\two.txt"; if ($LASTEXITCODE) { throw 'copy' }`)
	run(`robocopy "$from\tree" "$to\tree" /e /copy:DAT /r:0 /njh /njs; if ($LASTEXITCODE -ge 8) { throw "robocopy $LASTEXITCODE" }; exit 0`)
	// Into the folder itself, which is there already.
	run(`robocopy "$from\tree\a" "$to" /e /copy:DAT /dcopy:DAT /r:0 /njh /njs; if ($LASTEXITCODE -ge 8) { throw "robocopy $LASTEXITCODE" }; exit 0`)
	want["three.txt"], want["deep/"], want["deep/네 번째.txt"] = want["tree/a/three.txt"], "", want["tree/a/deep/네 번째.txt"]
	// This is what Explorer does when somebody drops a folder. 1556 is no window, yes to all, and no question about folders.
	run(`$shell = New-Object -ComObject Shell.Application; $shell.NameSpace($to).CopyHere("$from\shell", 1556); foreach ($i in 1..100) { if ((Test-Path "$to\shell\six.bin") -and (Get-Item "$to\shell\six.bin").Length -eq (Get-Item "$from\shell\six.bin").Length) { break }; Start-Sleep -Milliseconds 100 }; Get-ChildItem -Recurse $to | ForEach-Object FullName`)
	run(`Set-Content -Encoding Ascii -NoNewline -Path "$to\seven.txt" -Value 'seven'; Add-Content -Encoding Ascii -NoNewline -Path "$to\seven.txt" -Value ' and more'; attrib +h "$to\seven.txt"; if ($LASTEXITCODE) { throw 'attrib' }`)
	run(`New-Item -ItemType Directory "$to\New folder" | Out-Null; Rename-Item "$to\New folder" 'Eight'; Set-Content -Encoding Ascii -NoNewline -Path "$to\Eight\x.txt" -Value 'x'; Move-Item "$to\Eight\x.txt" "$to\Eight\y.txt"`)
	want["seven.txt"], want["Eight/"], want["Eight/y.txt"] = "seven and more", "", "x"
	d.sent(want)
	// Another copy over the first one makes a new version and no second file.
	if err := os.WriteFile(filepath.Join(from, "one.txt"), []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	want["one.txt"] = "changed\n"
	run(`Copy-Item -Force "$from\one.txt" $to`)
	d.sent(want)
	c := exec.Command("cmd", "/c", "del", d.in("Old.txt"))
	out, _ := c.CombinedOutput()
	t.Logf("del: %s", out)
	if _, err := os.Stat(d.in("Old.txt")); err != nil {
		t.Errorf("del took it away: %v", err)
	}
	d.sent(want)
}

// TestManySaveAtOnce saves many small files side by side, and one that is long.
func TestManySaveAtOnce(t *testing.T) {
	d := newDesk(t)
	want := map[string]string{"Old.txt": "the old plan\n", "many/": ""}
	if err := os.Mkdir(d.in("many"), 0o755); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var wait sync.WaitGroup
	began := time.Now()
	for i := range 10 {
		wait.Go(func() {
			for j := range 30 {
				name, text := fmt.Sprintf("many/%d-%d.txt", i, j), strings.Repeat(fmt.Sprintf("%d of %d\n", j, i), 500)
				if err := os.WriteFile(d.in(name), []byte(text), 0o644); err != nil {
					t.Error(err)
				}
				mu.Lock()
				want[name] = text
				mu.Unlock()
			}
		})
	}
	wait.Wait()
	t.Logf("300 files in %s", time.Since(began).Round(time.Millisecond))
	long := bytes.Repeat([]byte("0123456789abcdef"), 100<<20/16)
	began = time.Now()
	if err := os.WriteFile(d.in("long.bin"), long, 0o644); err != nil {
		t.Error(err)
	}
	t.Logf("100 MB in %s", time.Since(began).Round(time.Millisecond))
	want["long.bin"] = string(long)
	began = time.Now()
	d.sent(want)
	t.Logf("on the server after %s", time.Since(began).Round(time.Millisecond))
}

// TestRoomForCopies looks at what Explorer goes by before it copies.
func TestRoomForCopies(t *testing.T) {
	d := newDesk(t)
	size := func(p string) (free, total uint64) {
		t.Helper()
		at, _ := windows.UTF16PtrFromString(p)
		if err := windows.GetDiskFreeSpaceEx(at, &free, &total, nil); err != nil {
			t.Fatal(err)
		}
		return free, total
	}
	free, total := size(m(d))
	here, _ := size(os.TempDir())
	if free == 0 || free > here || free != total {
		t.Errorf("%d free of %d, and here %d", free, total, here)
	}
	if err := d.drive.Allow(nil, "", teller(t)); err != nil {
		t.Fatal(err)
	}
	// Windows asks again after a second.
	time.Sleep(1500 * time.Millisecond)
	if free, _ := size(m(d)); free < 20<<40 {
		t.Errorf("%d free with nothing open", free)
	}
}

// TestTheLatestVersion opens a file that somebody else saved since its folder was listed.
func TestTheLatestVersion(t *testing.T) {
	d := newDesk(t)
	if got := d.read("Old.txt"); got != "the old plan\n" {
		t.Fatalf("%q", got)
	}
	d.fake.Put(docs+"/Plans/Old.txt", fakepoint.File{Data: []byte("what somebody else saved, and it is longer\n"), Modified: time.Now()})
	// A listing is good for 30 seconds.
	time.Sleep(31 * time.Second)
	if got := d.read("Old.txt"); got != "what somebody else saved, and it is longer\n" {
		t.Errorf("%q", got)
	}
	d.write("Old.txt", "mine\n")
	d.sent(map[string]string{"Old.txt": "mine\n"})
}

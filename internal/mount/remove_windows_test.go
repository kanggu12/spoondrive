package mount

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/fakepoint"
)

// loose is a brake that never stops anything.
type loose struct{}

func (loose) Take(string) error { return nil }
func (loose) Give()             {}

// newCleaner is a desk whose folder is open for deleting too. heard returns what a person was told.
func newCleaner(t *testing.T) (d *desk, heard func() []drive.Trouble) {
	t.Helper()
	d = newDesk(t)
	var mu sync.Mutex
	var all []drive.Trouble
	d.drive.Trouble = func(one drive.Trouble) { mu.Lock(); defer mu.Unlock(); all = append(all, one) }
	d.drive.Brake = loose{}
	d.drive.AllowDeleting([]string{"Plans"})
	t.Cleanup(func() {
		if odd := d.fake.Strange(); len(odd) > 0 {
			t.Errorf("SharePoint was asked for what nothing here may ask for: %q", odd)
		}
	})
	return d, func() []drive.Trouble { mu.Lock(); defer mu.Unlock(); return append([]drive.Trouble(nil), all...) }
}

// run runs a line of PowerShell that knows the folder as $to. An error can open a window that nobody sees, and so it has a minute.
func (d *desk) run(script string) {
	d.Helper()
	ctx, stop := context.WithTimeout(d.Context(), time.Minute)
	defer stop()
	c := exec.CommandContext(ctx, "powershell", "-NoProfile", "-NonInteractive", "-Command", "$ErrorActionPreference = 'Stop'; $to = $env:TO; $from = $env:FROM; "+script)
	c.Env = append(os.Environ(), "TO="+d.folder, "FROM="+d.TempDir())
	if out, err := c.CombinedOutput(); err != nil {
		d.Errorf("%s: %v: %s", script, err, out)
	}
}

func TestDeletingAndMoving(t *testing.T) {
	d, heard := newCleaner(t)
	put := func(names ...string) {
		for _, name := range names {
			d.fake.Put(docs+"/Plans/"+name, fakepoint.File{Data: []byte(name + "\n"), Modified: time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)})
		}
	}
	put("a.txt", "b.txt", "del.txt", "trash.txt", "May/1.txt", "May/deep/2.txt", "tree/1.txt", "tree/deep/2.txt", "cmd/1.txt", "cmd/deep/2.txt", "bin/1.txt", "into/x.txt")
	// The folder was listed before they came.
	time.Sleep(2 * time.Second)
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end) && d.read("into/x.txt") != "into/x.txt\n"; {
		time.Sleep(200 * time.Millisecond)
	}
	id := d.fake.ID(docs + "/Plans/May")
	if err := os.Remove(d.in("a.txt")); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(d.in("a.txt")); !os.IsNotExist(err) {
		t.Errorf("it is there still: %v", err)
	}
	if err := os.Remove(d.in("tree")); err == nil {
		t.Error("a folder with something in it was deleted")
	}
	if err := os.RemoveAll(d.in("tree")); err != nil {
		t.Error(err)
	}
	if err := os.Rename(d.in("b.txt"), d.in("into/c.txt")); err != nil {
		t.Error(err)
	}
	if err := os.Rename(d.in("May"), d.in("June")); err != nil {
		t.Error(err)
	}
	if got := d.fake.ID(docs + "/Plans/June"); got != id {
		t.Errorf("the folder is another one now: %s, %s", got, id)
	}
	if got := d.read("June/deep/2.txt"); got != "May/deep/2.txt\n" {
		t.Errorf("%q", got)
	}
	d.run(`cmd /c del "$to\del.txt"; if (Test-Path "$to\del.txt") { throw 'del' }`)
	d.run(`cmd /c rd /s /q "$to\cmd"; if (Test-Path "$to\cmd") { throw 'rd' }`)
	// These two are what Explorer does.
	d.run(`Add-Type -AssemblyName Microsoft.VisualBasic; [Microsoft.VisualBasic.FileIO.FileSystem]::DeleteFile("$to\trash.txt", 'OnlyErrorDialogs', 'SendToRecycleBin'); [Microsoft.VisualBasic.FileIO.FileSystem]::DeleteDirectory("$to\bin", 'OnlyErrorDialogs', 'SendToRecycleBin')`)
	d.run(`$shell = New-Object -ComObject Shell.Application; $shell.NameSpace("$to\into").MoveHere("$to\Old.txt", 1556); foreach ($i in 1..100) { if ((Test-Path "$to\into\Old.txt") -and !(Test-Path "$to\Old.txt")) { exit 0 }; Start-Sleep -Milliseconds 100 }; throw 'MoveHere'`)
	// Away from the drive, and two folders are made the same.
	d.run(`Move-Item "$to\into\x.txt" "$from\x.txt"; if ((Get-Content -Raw "$from\x.txt") -ne "into/x.txt` + "`n" + `") { throw 'moved' }`)
	d.run(`New-Item -ItemType Directory "$from\m" | Out-Null; [IO.File]::WriteAllText("$from\m\2.txt", "two"); robocopy "$from\m" "$to\June\deep" /mir /copy:DAT /r:0 /njh /njs; if ($LASTEXITCODE -ge 8) { throw "robocopy $LASTEXITCODE" }; exit 0`)
	d.sent(map[string]string{"June/1.txt": "May/1.txt\n", "June/deep/2.txt": "two", "into/Old.txt": "the old plan\n", "into/c.txt": "b.txt\n"})
	if all := heard(); len(all) > 0 {
		t.Errorf("somebody was told %+v", all)
	}
}

// TestDeletedTooLate asks whether a file may go, and somebody saves another version of it before the program is done with it. The
// program hears nothing any more, and so a person has to.
func TestDeletedTooLate(t *testing.T) {
	d, heard := newCleaner(t)
	name, err := windows.UTF16PtrFromString(d.in("Old.txt"))
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.DELETE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	gone := byte(1)
	if err := windows.SetFileInformationByHandle(h, windows.FileDispositionInfo, &gone, uint32(unsafe.Sizeof(gone))); err != nil {
		t.Error(err)
	}
	d.fake.Put(docs+"/Plans/Old.txt", fakepoint.File{Data: []byte("a new plan of somebody else\n")})
	if err := windows.CloseHandle(h); err != nil {
		t.Error(err)
	}
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end) && len(heard()) == 0; {
		time.Sleep(100 * time.Millisecond)
	}
	if all := heard(); len(all) != 1 || all[0].Path != "Plans/Old.txt" || !strings.Contains(all[0].Stays, "somebody else") {
		t.Errorf("%+v", all)
	}
	if data, _ := d.fake.Has(docs + "/Plans/Old.txt"); string(data) != "a new plan of somebody else\n" {
		t.Errorf("%q", data)
	}
	// Beside the folder nothing can be deleted.
	d.refused("beside it", os.Remove(filepath.Join(filepath.Dir(d.folder), "Notes.txt")))
}

// TestDeletedBehindOthers copies a file into another folder behind many others, and deletes the first one. One came from the server, and one
// was saved here a moment before and read since. Nobody has either of them open but the program that deletes it.
func TestDeletedBehindOthers(t *testing.T) {
	for _, name := range []string{"Old.txt", "own.txt"} {
		t.Run(name, func(t *testing.T) {
			d, _ := newCleaner(t)
			if err := os.Mkdir(d.in("out"), 0o755); err != nil {
				t.Fatal(err)
			}
			d.write("own.txt", "own")
			want := map[string]string{"Old.txt": "the old plan\n", "own.txt": "own", "out/": ""}
			d.sent(want)
			text := d.read(name)
			// The others are on their way for much longer than a program waits.
			d.fake.Break(fakepoint.Faults{Slow: 2 * time.Second})
			defer d.fake.Break(fakepoint.Faults{})
			for i := range 80 {
				photo := fmt.Sprintf("out/photo%03d.jpg", i)
				d.write(photo, "a photo")
				want[photo] = "a photo"
			}
			d.write("out/"+name, text)
			began := time.Now()
			err := os.Remove(d.in(name))
			if took := time.Since(began); err != nil || took > 10*time.Second {
				t.Errorf("%v after %v", err, took)
			}
			if _, err := os.Stat(d.in(name)); !os.IsNotExist(err) {
				t.Errorf("it is there still: %v", err)
			}
			d.fake.Break(fakepoint.Faults{})
			want["out/"+name] = text
			delete(want, name)
			d.sent(want)
		})
	}
}

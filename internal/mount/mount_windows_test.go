package mount

import (
	"bufio"
	"bytes"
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

	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/fakepoint"
	"github.com/kanggu12/spoondrive/internal/sharepoint"
)

const docs = "/sites/finance/Shared Documents"

// large is more than any limit of the parts of Windows that could stand in the way: 50 MB, 2 GB and 4 GB.
const large = 5<<30 + 12345

// lettered puts the documents of a fake SharePoint on a letter.
func lettered(t *testing.T) (*Mount, *fakepoint.Server) {
	t.Helper()
	if os.Getenv("SPOONDRIVE_THROWAWAY") == "" {
		t.Skip("this puts a drive on the system, and runs only on one that is thrown away")
	}
	fake := fakepoint.New().Sample()
	at := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	fake.Put(docs+"/Recording.bin", fakepoint.File{Size: large, Modified: at})
	fake.Put(docs+"/회의 자료/보고서 (최종).txt", fakepoint.File{Data: []byte("안녕하세요\n"), Modified: at})
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	sessions := &sharepoint.Sessions{}
	if err := sessions.Save(server.URL, "FedAuth="+fake.SignIn()); err != nil {
		t.Fatal(err)
	}
	files := sharepoint.NewServer(server.URL, sessions, "test").Files(docs, "/sites/finance")
	free := Free()
	if len(free) == 0 {
		t.Fatal("no letter is free")
	}
	began := time.Now()
	m, err := New(free[len(free)-1], Who{}, func(library, file string, err error) { t.Logf("%s: %s: %v", library, file, err) })
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%s after %s", m.Folder(), time.Since(began).Round(time.Millisecond))
	t.Cleanup(func() {
		if slices.Contains(Free(), m.letter) {
			return
		}
		if err := m.Close(true); err != nil {
			t.Error(err)
		}
	})
	d := drive.New(files, drive.NewMemory(64<<20), nil, "test")
	d.Browses, d.Vague, d.Went = Browses, Vague, func(from, to string) { m.Went(d, from, to) }
	m.Set([]Library{{Name: "Finance/Documents", Drive: d}})
	return m, fake
}

// TestLetter reads what is on the drive as any program of Windows does.
func TestLetter(t *testing.T) {
	m, _ := lettered(t)
	in := func(p string) string { return filepath.Join(m.Folder(), "Finance", "Documents", filepath.FromSlash(p)) }
	names := func(p string) (all []string) {
		entries, err := os.ReadDir(p)
		if err != nil {
			t.Error(err)
		}
		for _, e := range entries {
			all = append(all, e.Name())
		}
		return all
	}
	if got := names(m.Folder()); !slices.Equal(got, []string{"Finance"}) {
		t.Errorf("the drive has %q", got)
	}
	if got := names(in("")); !slices.Contains(got, "Recording.bin") || !slices.Contains(got, "회의 자료") {
		t.Errorf("the library has %q", got)
	}
	if data, err := os.ReadFile(in("회의 자료/보고서 (최종).txt")); err != nil || string(data) != "안녕하세요\n" {
		t.Errorf("%q %v", data, err)
	}
	// Windows takes a name in any case.
	if data, err := os.ReadFile(strings.ToUpper(in("Notes.txt"))); err != nil || !strings.Contains(string(data), "Friday") {
		t.Errorf("in capitals: %q %v", data, err)
	}
	if i, err := os.Stat(strings.ToUpper(in("Quarter 3/[draft] plan #2 100%.docx"))); err != nil || i.Size() != 3<<20+17 {
		t.Errorf("further down in capitals: %v %v", i, err)
	}
	// The name that programs get to see is the one of the library.
	if p, err := filepath.EvalSymlinks(strings.ToLower(in("Notes.txt"))); err != nil || !strings.HasSuffix(p, `Finance\Documents\Notes.txt`) {
		t.Errorf("it is written %q %v", p, err)
	}
	if _, err := os.Stat(in("Nothing.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a name that is not there: %v", err)
	}
}

// TestNoLimit reads from the middle and from the end of a file of 5 GB, and fetches no more than parts of it.
func TestNoLimit(t *testing.T) {
	m, fake := lettered(t)
	f, err := os.Open(filepath.Join(m.Folder(), "Finance", "Documents", "Recording.bin"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if i, err := f.Stat(); err != nil || i.Size() != large {
		t.Fatalf("%v %v", i, err)
	}
	for _, off := range []int64{0, 3 << 30, large - 1<<20} {
		began, buf := time.Now(), make([]byte, 1<<20)
		if n, err := f.ReadAt(buf, off); n != len(buf) || err != nil && !errors.Is(err, io.EOF) {
			t.Fatalf("at %d: %d %v", off, n, err)
		}
		if !bytes.Equal(buf, fake.Bytes(docs+"/Recording.bin", off, int64(len(buf)))) {
			t.Errorf("at %d there is something else", off)
		}
		t.Logf("1 MB at %d MB in %s", off>>20, time.Since(began).Round(time.Millisecond))
	}
	t.Logf("asked: %v", fake.Counts())
}

// TestSpeed reads a file from its beginning on, as a copy does.
func TestSpeed(t *testing.T) {
	m, _ := lettered(t)
	f, err := os.Open(filepath.Join(m.Folder(), "Finance", "Documents", "Recording.bin"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	began := time.Now()
	n, err := io.CopyBuffer(struct{ io.Writer }{io.Discard}, io.LimitReader(f, 512<<20), make([]byte, 1<<20))
	if n != 512<<20 || err != nil {
		t.Fatal(n, err)
	}
	t.Logf("%.0f MB/s", 512/time.Since(began).Seconds())
}

// TestNothingChanges tries to write, to delete and to rename.
func TestNothingChanges(t *testing.T) {
	m, _ := lettered(t)
	folder := filepath.Join(m.Folder(), "Finance", "Documents")
	notes := filepath.Join(folder, "Notes.txt")
	for what, err := range map[string]error{
		"write":  os.WriteFile(notes, []byte("x"), 0o644),
		"new":    os.WriteFile(filepath.Join(folder, "New.txt"), []byte("x"), 0o644),
		"delete": os.Remove(notes),
		"rename": os.Rename(notes, filepath.Join(folder, "Other.txt")),
		"folder": os.Mkdir(filepath.Join(folder, "New"), 0o755),
	} {
		if !errors.Is(err, os.ErrPermission) {
			t.Errorf("%s: %v", what, err)
		}
	}
	if data, err := os.ReadFile(notes); err != nil || !strings.Contains(string(data), "Friday") {
		t.Errorf("%q %v", data, err)
	}
}

// TestManyAtOnce has many programs read.
func TestManyAtOnce(t *testing.T) {
	m, fake := lettered(t)
	var all sync.WaitGroup
	for i := range 32 {
		all.Go(func() {
			f, err := os.Open(filepath.Join(m.Folder(), "Finance", "Documents", "Recording.bin"))
			if err != nil {
				t.Error(err)
				return
			}
			defer f.Close()
			off, buf := int64(i)*(150<<20)+7, make([]byte, 100_000)
			if n, err := f.ReadAt(buf, off); err != nil || !bytes.Equal(buf[:n], fake.Bytes(docs+"/Recording.bin", off, int64(n))) {
				t.Errorf("at %d: %d %v", off, n, err)
			}
		})
	}
	all.Wait()
}

// TestTheLetter takes a letter, leaves it, and takes it again.
func TestTheLetter(t *testing.T) {
	m, _ := lettered(t)
	letter := m.letter
	if _, err := New(letter, Who{}, nil); !errors.Is(err, ErrLetter) {
		t.Errorf("a letter that is taken: %v", err)
	}
	if err := m.Close(false); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(Free(), letter) {
		t.Error("the letter is still there")
	}
	again, err := New(letter, Who{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := again.Close(false); err != nil {
		t.Error(err)
	}
	for text, want := range map[string]string{"s": "S:", `T:\`: "T:", " u: ": "U:", "": "", "SS": "", "1": ""} {
		if got, err := Letter(text); got != want || (err == nil) != (want != "") {
			t.Errorf("%q: %q %v", text, got, err)
		}
	}
}

// TestManyFiles lists a folder that is as large as SharePoint shows one.
func TestManyFiles(t *testing.T) {
	m, fake := lettered(t)
	for i := range 5000 {
		fake.Put(fmt.Sprintf("%s/Scans/Scan %04d.pdf", docs, i), fakepoint.File{Size: 1000, Modified: time.Date(2026, 1, 1, 0, 0, i, 0, time.UTC)})
	}
	folder := filepath.Join(m.Folder(), "Finance", "Documents", "Scans")
	for _, what := range []string{"first", "again"} {
		began := time.Now()
		all, err := os.ReadDir(folder)
		if err != nil || len(all) != 5000 {
			t.Fatal(len(all), err)
		}
		t.Logf("%s: %s", what, time.Since(began).Round(time.Millisecond))
	}
	began := time.Now()
	for i := range 200 {
		if _, err := os.Stat(filepath.Join(folder, fmt.Sprintf("nothing %d", i))); !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
	}
	t.Logf("200 names that are not there: %s", time.Since(began).Round(time.Millisecond))
}

// TestClosedAMomentLater asks for the letter when a program is just about to be done with its file. Windows passes on that a file was closed
// after the program goes on, and nobody can tell the two apart.
func TestClosedAMomentLater(t *testing.T) {
	m, _ := lettered(t)
	f, err := os.Open(filepath.Join(m.Folder(), "Finance", "Documents", "Recording.bin"))
	if err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(300*time.Millisecond, func() { f.Close() })
	m.Settle()
	if err := m.Close(false); err != nil {
		t.Errorf("with a file that was closed a moment later: %v", err)
	}
}

// TestLeftBehind does not wait for the threads of WinFsp, which take minutes on a computer that is busy enough. The letter still goes, and until
// then nobody else may have it.
func TestLeftBehind(t *testing.T) {
	defer func(was time.Duration) { patience = was }(patience)
	patience = 0
	m, _ := lettered(t)
	if err := m.Close(true); err != nil {
		t.Fatal(err)
	}
	// With nothing else to do they can be as fast as this.
	if m.left.Load() {
		if err := m.Close(false); err != nil {
			t.Errorf("once more: %v", err)
		}
	} else {
		t.Log("it did not come to that")
	}
	m.Wait()
	for end := time.Now().Add(10 * time.Second); Lingers() || !slices.Contains(Free(), m.letter); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("lingers: %v, free: %v", Lingers(), Free())
		}
	}
}

// TestInUse asks for the letter while a program has a file open, and then takes it while a read waits for the server.
func TestInUse(t *testing.T) {
	m, fake := lettered(t)
	f, err := os.Open(filepath.Join(m.Folder(), "Finance", "Documents", "Recording.bin"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := m.Close(false); !errors.Is(err, ErrBusy) {
		t.Fatalf("with an open file: %v", err)
	}
	if who := Users(m.Folder()); len(who) != 1 || !strings.HasPrefix(who[0], "mount.test (") {
		t.Errorf("it is used by %q", who)
	}
	if on, other := On(m.Folder()), On(`C:\`); on != kind || other != "NTFS" || Usable(`C:\`) == nil || Usable(m.Folder()) != nil {
		t.Errorf("%q %q", on, other)
	}
	fake.Break(fakepoint.Faults{Slow: 10 * time.Second})
	read := make(chan error, 1)
	go func() { _, err := f.ReadAt(make([]byte, 1000), 1<<30); read <- err }()
	time.Sleep(500 * time.Millisecond)
	began := time.Now()
	if err := m.Close(true); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(began); took > 5*time.Second {
		t.Errorf("the letter was gone after %s", took)
	}
	select {
	case err := <-read:
		if err == nil {
			t.Error("the read got something")
		}
	case <-time.After(5 * time.Second):
		t.Error("the read still waits")
	}
}

// TestWaitingReads has more reads wait for the server than the computer has processors. A folder that is known opens all
// the same.
func TestWaitingReads(t *testing.T) {
	m, fake := lettered(t)
	folder := filepath.Join(m.Folder(), "Finance", "Documents")
	if _, err := os.ReadDir(folder); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(filepath.Join(folder, "Recording.bin"))
	if err != nil {
		t.Fatal(err)
	}
	fake.Break(fakepoint.Faults{Slow: 15 * time.Second})
	for i := range 40 {
		go func() { _, _ = f.ReadAt(make([]byte, 1000), int64(i)*100<<20) }()
	}
	time.Sleep(2 * time.Second)
	began := time.Now()
	if all, err := os.ReadDir(folder); err != nil || len(all) == 0 {
		t.Errorf("%d %v", len(all), err)
	}
	if _, err := os.Stat(filepath.Join(folder, "Notes.txt")); err != nil {
		t.Error(err)
	}
	took := time.Since(began)
	t.Logf("a folder beside 40 reads that wait: %s", took.Round(time.Millisecond))
	// They have 13 seconds to go.
	if took > 6*time.Second {
		t.Error("it waits for them")
	}
	// The reads end with the drive, and the file could not be closed before.
	if err := m.Close(true); err != nil {
		t.Error(err)
	}
	f.Close()
}

// TestSameFile compares files as programs do that ask whether two names are one file.
func TestSameFile(t *testing.T) {
	m, _ := lettered(t)
	stat := func(name string) os.FileInfo {
		t.Helper()
		i, err := os.Stat(filepath.Join(m.Folder(), "Finance", "Documents", name))
		if err != nil {
			t.Fatal(err)
		}
		return i
	}
	notes, again, other := stat("Notes.txt"), stat("NOTES.txt"), stat("Recording.bin")
	below, shouted := stat(`Quarter 4\empty.csv`), stat(`QUARTER 4\empty.csv`)
	if !os.SameFile(below, shouted) {
		t.Error("the folder in another case makes another file")
	}
	if !os.SameFile(notes, again) || os.SameFile(notes, other) || os.SameFile(notes, stat(".")) {
		t.Errorf("%t %t", os.SameFile(notes, again), os.SameFile(notes, other))
	}
	// Something below a file is not there, as on any other disk.
	if _, err := os.Stat(filepath.Join(m.Folder(), "Finance", "Documents", "Notes.txt", "x")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("below a file: %v", err)
	}
}

// TestHold is no test. TestKilled runs it as a process of its own.
func TestHold(t *testing.T) {
	if os.Getenv("SPOONDRIVE_HOLD") == "" {
		t.Skip("only for TestKilled")
	}
	m, _ := lettered(t)
	fmt.Println("up", m.letter)
	time.Sleep(time.Minute)
}

// TestKilled ends the program that keeps the drive up in the hard way. The letter has to go with it.
func TestKilled(t *testing.T) {
	if os.Getenv("SPOONDRIVE_THROWAWAY") == "" {
		t.Skip("this puts a drive on the system, and runs only on one that is thrown away")
	}
	c := exec.Command(os.Args[0], "-test.run=^TestHold$", "-test.v")
	c.Env = append(os.Environ(), "SPOONDRIVE_HOLD=1")
	out, err := c.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	letter := ""
	for lines := bufio.NewScanner(out); letter == "" && lines.Scan(); {
		letter, _ = strings.CutPrefix(lines.Text(), "up ")
		if letter == lines.Text() {
			letter = ""
		}
	}
	if letter == "" || slices.Contains(Free(), letter) {
		t.Fatalf("no drive: %q", letter)
	}
	_ = c.Process.Kill()
	_ = c.Wait()
	began := time.Now()
	for !slices.Contains(Free(), letter) {
		if time.Since(began) > 10*time.Second {
			t.Fatal("the letter is still there")
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Logf("%s was gone after %s", letter, time.Since(began).Round(time.Millisecond))
	m, err := New(letter, Who{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Close(false); err != nil {
		t.Error(err)
	}
}

package sharepoint

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kanggu12/spoondrive/internal/fakepoint"
)

// asWindows has the sign-ins locked, on Windows as it does it and elsewhere with something that only looks like it. It returns how to
// become somebody else, and how often something was unlocked.
func asWindows(t *testing.T) (stranger func(), unlocked *int) {
	t.Helper()
	wasLocks, wasLockup, wasUnlock := locks, lockup, unlock
	t.Cleanup(func() { locks, lockup, unlock = wasLocks, wasLockup, wasUnlock })
	locks, unlocked = true, new(int)
	if runtime.GOOS != "windows" {
		backwards := func(data []byte) ([]byte, error) { data = bytes.Clone(data); slices.Reverse(data); return data, nil }
		lockup, unlock = backwards, backwards
	}
	before := unlock
	unlock = func(data []byte) ([]byte, error) { *unlocked++; return before(data) }
	return func() { unlock = func([]byte) ([]byte, error) { return nil, errors.New("the key is not there") } }, unlocked
}

// onDisk returns what stands in the file.
func onDisk(t *testing.T, s *Sessions) string {
	t.Helper()
	data, err := os.ReadFile(s.Path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

const contoso, fabrikam = "https://contoso.sharepoint.com", "https://fabrikam.sharepoint.com"

func TestSignInsAreLocked(t *testing.T) {
	stranger, unlocked := asWindows(t)
	s := &Sessions{Path: filepath.Join(t.TempDir(), "sessions.json")}
	if err := s.Save(contoso, "FedAuth=secret"); err != nil {
		t.Fatal(err)
	}
	if has := onDisk(t, s); strings.Contains(has, "secret") || strings.Contains(has, "contoso") {
		t.Errorf("everybody can read it: %s", has)
	}
	// Another command changes it, and this one hears of that.
	other := &Sessions{Path: s.Path}
	if err := other.Save(fabrikam, "FedAuth=second"); err != nil {
		t.Fatal(err)
	}
	for host, want := range map[string]string{contoso: "FedAuth=secret", fabrikam: "FedAuth=second"} {
		if got, err := s.Cookie(host); got != want || err != nil {
			t.Errorf("%s: %q %v", host, got, err)
		}
	}
	// All requests ask for it, and only the first one after a change has to unlock it.
	*unlocked = 0
	for range 100 {
		_, _ = s.Cookie(contoso)
	}
	if *unlocked != 0 {
		t.Errorf("unlocked %d times for 100 requests", *unlocked)
	}
	// Nobody can do anything with the file on another computer. It counts as signed out there, and a sign-in begins anew.
	stranger()
	there := &Sessions{Path: s.Path}
	if got, err := there.Cookie(contoso); got != "" || !errors.Is(err, ErrNoSession) {
		t.Errorf("a stranger gets %q %v", got, err)
	}
	if err := there.Save(contoso, "FedAuth=new"); err != nil {
		t.Errorf("no new sign-in: %v", err)
	}
	if err := s.Clear(); err != nil || strings.Contains(onDisk(t, s), locked) {
		t.Errorf("after signing out: %v %s", err, onDisk(t, s))
	}
}

// TestSignInsFromBefore has files that a spoondrive from before 0.12 has written.
func TestSignInsFromBefore(t *testing.T) {
	stranger, _ := asWindows(t)
	s := &Sessions{Path: filepath.Join(t.TempDir(), "sessions.json")}
	write := func(all map[string]string) {
		data, err := json.Marshal(all)
		if err == nil {
			err = os.WriteFile(s.Path, data, 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	is := func(host, want string) {
		t.Helper()
		if got, _ := s.Cookie(host); got != want {
			t.Errorf("%s: %q, want %q", host, got, want)
		}
	}
	write(map[string]string{contoso: "FedAuth=old"})
	is(contoso, "FedAuth=old")
	if err := s.LockUp(); err != nil {
		t.Fatal(err)
	}
	has := onDisk(t, s)
	if strings.Contains(has, "old") {
		t.Errorf("it is still open: %s", has)
	}
	is(contoso, "FedAuth=old")
	// Nothing is written when all of it is locked already.
	if err := s.LockUp(); err != nil || onDisk(t, s) != has {
		t.Errorf("written once more: %v", err)
	}
	// Somebody went back to the older one for a while. It keeps what it does not know, and what it has added is newer.
	var all map[string]string
	if err := json.Unmarshal([]byte(has), &all); err != nil {
		t.Fatal(err)
	}
	all[contoso], all[fabrikam] = "FedAuth=newer", "FedAuth=second"
	write(all)
	is(contoso, "FedAuth=newer")
	is(fabrikam, "FedAuth=second")
	if err := s.LockUp(); err != nil || strings.Contains(onDisk(t, s), "newer") {
		t.Errorf("not locked again: %v", err)
	}
	is(contoso, "FedAuth=newer")
	// What nobody can unlock any more is no reason to refuse what stands beside it.
	write(map[string]string{locked: "AAAA", contoso: "FedAuth=beside"})
	stranger()
	is(contoso, "FedAuth=beside")
}

// TestWindowsNeedsAMoment has files that Windows does not unlock now, and does later. No sign-in may get lost by that.
func TestWindowsNeedsAMoment(t *testing.T) {
	asWindows(t)
	works := unlock
	fails := func(times int) {
		unlock = func(data []byte) ([]byte, error) {
			if times--; times >= 0 {
				return nil, errors.New("the keys are not there yet")
			}
			return works(data)
		}
	}
	path := filepath.Join(t.TempDir(), "sessions.json")
	is := func(s *Sessions, want map[string]string) {
		t.Helper()
		for host, cookie := range want {
			if got, _ := s.Cookie(host); got != cookie {
				t.Errorf("%s: %q, want %q", host, got, cookie)
			}
		}
	}
	both := map[string]string{contoso: "FedAuth=one", fabrikam: "FedAuth=two"}
	for host, cookie := range both {
		if err := (&Sessions{Path: path}).Save(host, cookie); err != nil {
			t.Fatal(err)
		}
	}
	// It works after the third time, and whoever asked has not noticed.
	fails(3)
	is(&Sessions{Path: path}, both)
	fails(3)
	if err := (&Sessions{Path: path}).Save(contoso, "FedAuth=one"); err != nil {
		t.Error(err)
	}
	unlock = works
	is(&Sessions{Path: path}, both)

	// It takes longer, and an older spoondrive has put something beside it.
	var all map[string]string
	if err := json.Unmarshal([]byte(onDisk(t, &Sessions{Path: path})), &all); err != nil {
		t.Fatal(err)
	}
	all[contoso] = "FedAuth=beside"
	data, err := json.Marshal(all)
	if err == nil {
		err = os.WriteFile(path, data, 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
	s := &Sessions{Path: path}
	fails(1 << 30)
	if _, err := s.Cookie(fabrikam); !errors.Is(err, ErrNoSession) || !errors.Is(err, ErrLocked) {
		t.Errorf("without its key: %v", err)
	}
	is(s, map[string]string{contoso: "FedAuth=beside"})
	// What the program does by itself changes nothing now.
	if err := s.LockUp(); !errors.Is(err, ErrLocked) {
		t.Errorf("locking it: %v", err)
	}
	if err := s.renew(contoso, "FedAuth=beside", map[string]string{"FedAuth": "fresh"}); !errors.Is(err, ErrLocked) {
		t.Errorf("a fresh cookie: %v", err)
	}
	if done, err := s.Replace(contoso, "FedAuth=beside", "FedAuth=renewed"); done || !errors.Is(err, ErrLocked) {
		t.Errorf("a new sign-in without a window: %v %v", done, err)
	}
	if has := onDisk(t, s); has != string(data) {
		t.Errorf("it has written %s", has)
	}
	began := time.Now()
	for range 100 {
		_, _ = s.Cookie(contoso)
	}
	if took := time.Since(began); took > unlocking {
		t.Errorf("each question waits: %v for 100", took)
	}
	unlock = works
	is(s, map[string]string{contoso: "FedAuth=beside", fabrikam: "FedAuth=two"})
	if err := s.LockUp(); err != nil {
		t.Error(err)
	}
	is(&Sessions{Path: path}, map[string]string{contoso: "FedAuth=beside", fabrikam: "FedAuth=two"})
}

// TestWindowsDoesNotLock has a person for whom Windows keeps no key.
func TestWindowsDoesNotLock(t *testing.T) {
	asWindows(t)
	lockup = func([]byte) ([]byte, error) { return nil, errors.New("no profile") }
	s := &Sessions{Path: filepath.Join(t.TempDir(), "sessions.json")}
	if err := s.Save(contoso, "FedAuth=secret"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Cookie(contoso); got != "FedAuth=secret" || err != nil {
		t.Errorf("%q %v", got, err)
	}
	if err := s.LockUp(); err == nil {
		t.Error("nobody hears that it is not locked")
	}
}

// TestAskWhileItIsReplaced reads the sign-in while another command writes it again and again. Windows refuses to read a file in that moment.
func TestAskWhileItIsReplaced(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions.json")
	writer, reader := &Sessions{Path: path}, &Sessions{Path: path}
	if err := writer.Save(contoso, "FedAuth=0"); err != nil {
		t.Fatal(err)
	}
	over := make(chan error, 1)
	go func() {
		var err error
		for until := time.Now().Add(3 * time.Second); err == nil && time.Now().Before(until); {
			err = errors.Join(writer.Save(contoso, "FedAuth=1"), writer.Save(contoso, "FedAuth=2"))
		}
		over <- err
	}()
	for asked := 0; ; asked++ {
		select {
		case err := <-over:
			if err != nil {
				t.Error(err)
			}
			t.Logf("asked %d times", asked)
			return
		default:
		}
		if _, err := reader.Cookie(contoso); err != nil {
			t.Fatalf("question %d: %v", asked, err)
		}
	}
}

// BenchmarkCookie is what each request pays.
func BenchmarkCookie(b *testing.B) {
	s := &Sessions{Path: filepath.Join(b.TempDir(), "sessions.json")}
	if err := s.Save(contoso, "FedAuth="+fakepoint.New().SignIn()); err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		if _, err := s.Cookie(contoso); err != nil {
			b.Fatal(err)
		}
	}
}

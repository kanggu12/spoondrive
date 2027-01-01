//go:build !windows

package commands

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kanggu12/spoondrive/internal/fakepoint"
)

// crowded puts so many parts beside what is kept, as a large folder has them. The drive has to be down. Each takes a block of the disk and a
// number of its own, and tests beside this one do the same: a runner has room for some hundred thousand of them.
func (p *person) crowded(n int) {
	p.Helper()
	all, _ := filepath.Glob(p.home + "/.cache/spoondrive/kept/*")
	if len(all) != 1 {
		p.Fatalf("%q", all)
	}
	var wait sync.WaitGroup
	for w := range 16 {
		wait.Go(func() {
			for i := w; i < n; i += 16 {
				sum := sha256.Sum256([]byte(fmt.Sprint(i)))
				id := hex.EncodeToString(sum[:])
				_ = os.MkdirAll(all[0]+"/"+id[:2], 0o700)
				if err := os.WriteFile(all[0]+"/"+id[:2]+"/"+id, []byte("x"), 0o600); err != nil {
					p.Error(err)
					return
				}
			}
		})
	}
	wait.Wait()
}

// TestOfflineRightAfterTheStart has a program that starts with the computer, and that opens a file as soon as there is one. There is no connection, and many
// others are on the disk.
func TestOfflineRightAfterTheStart(t *testing.T) {
	p := stocked(t, "Finance/Documents/Plans")
	p.want(0, "", "down")
	p.crowded(50_000)
	p.unplugged()
	up := make(chan struct{})
	go func() {
		defer close(up)
		p.want(0, "", "up")
	}()
	defer func() { <-up }()
	for end := time.Now().Add(time.Minute); ; time.Sleep(time.Millisecond) {
		began := time.Now()
		_, err := os.ReadFile(p.file("Finance/Documents/Plans/a.txt"))
		if took := time.Since(began); took > 2*time.Second {
			t.Fatalf("opening took %v: %v", took, err)
		}
		if err == nil {
			return
		}
		if !errors.Is(err, fs.ErrNotExist) || time.Now().After(end) {
			t.Fatal(err)
		}
	}
}

// TestOfflineWhenTheDiskIsRightAgain has a file where the folder for what is kept would be, and somebody takes it away.
func TestOfflineWhenTheDiskIsRightAgain(t *testing.T) {
	p := stocked(t)
	if err := os.WriteFile(p.home+"/.cache/spoondrive/kept", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	p.want(1, "the folder for it on this disk cannot be used", "offline", "on", "Finance/Documents/Plans")
	// That is the command it names.
	p.want(1, "the folder for it on this disk cannot be used", "doctor")
	if err := os.Remove(p.home + "/.cache/spoondrive/kept"); err != nil {
		t.Fatal(err)
	}
	p.within(90*time.Second, "it comes", func() bool { return p.offline() == "Finance/Documents/Plans here" })
}

// TestOfflineOffOfALibraryThatIsNotKept names a library or a site by its whole name, or by its path in the drive. Only a folder in it is kept.
func TestOfflineOffOfALibraryThatIsNotKept(t *testing.T) {
	p := stocked(t, "Finance/Documents/Plans 2027")
	for _, name := range []string{"Finance/Documents", "finance/documents/", p.file("Finance/Documents"), p.file("Finance"), p.file("Finance/Documents/Plans")} {
		out, code := p.run("offline", "off", name)
		if now := p.offline(); !strings.HasPrefix(now, "Finance/Documents/Plans 2027") {
			t.Errorf("offline off %s: %d, and nothing is kept\n%s", name, code, out)
			p.want(0, "", "offline", "on", "Finance/Documents/Plans 2027")
		}
	}
}

// TestWriteOffOfALibraryThatIsNotOpen does the same with write off.
func TestWriteOffOfALibraryThatIsNotOpen(t *testing.T) {
	p := stocked(t)
	p.want(0, "", "write", "on", "Finance/Documents/Plans 2027")
	for _, name := range []string{"Finance/Documents", p.file("Finance/Documents"), p.file("Finance"), p.file("Finance/Documents/Plans"), "Finance/Documents/Plans"} {
		out, code := p.run("write", "off", name)
		if open := p.status().Libraries[0].Write; len(open) != 1 {
			t.Errorf("write off %s: %d, and %q is open\n%s", name, code, open, out)
			p.want(0, "", "write", "on", "Finance/Documents/Plans 2027")
		}
	}
}

// TestOfflineFolderIsReplaced has somebody else delete one of two folders, and give the other one its name.
func TestOfflineFolderIsReplaced(t *testing.T) {
	p := stocked(t, "Finance/Documents/Other", "Finance/Documents/Plans 2027")
	if !p.fake.Recycle(docs+"/Other") || !p.fake.Move(docs+"/Plans 2027", docs+"/Other") {
		t.Fatal("it was not moved")
	}
	p.want(0, "", "down")
	p.want(0, "", "up")
	began := time.Now()
	last := ""
	for time.Since(began) < 100*time.Second {
		if now := p.offline(); now != last {
			t.Logf("after %v: %s", time.Since(began).Round(time.Second), now)
			last = now
		}
		if strings.Contains(last, " gone") {
			break
		}
		time.Sleep(time.Second)
	}
	if _, err := os.ReadFile(p.file("Finance/Documents/Other/c.txt")); err != nil {
		t.Error(err)
	}
	if last != "Finance/Documents/Other here" && last != "Finance/Documents/Other gone|Finance/Documents/Other here" && last != "Finance/Documents/Other here|Finance/Documents/Other gone" {
		t.Errorf("one is here and the other is gone, and it says %s", last)
	}
}

// TestSomebodyElseAtOneCompany has another person sign in to one of two servers. What is kept of the other server stays, and does not come again.
func TestSomebodyElseAtOneCompany(t *testing.T) {
	p := stocked(t, "Finance/Documents/Plans")
	own := p.fake
	before := p.kept()
	other := fakepoint.New().Sample()
	web := httptest.NewServer(other)
	t.Cleanup(web.Close)
	p.host, p.fake = web.URL, other
	p.signIn()
	own.Counts()
	other.As("Alex Wilber", "alex@contoso.com")
	c := p.command("login", web.URL, "--stdin")
	c.Stdin = strings.NewReader("FedAuth=" + other.SignIn())
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if now := p.kept(); now < before {
		t.Errorf("%d bytes were kept, and now %d", before, now)
	}
	time.Sleep(5 * time.Second)
	if c := own.Counts(); c["read"] > 0 || p.offline() != "Finance/Documents/Plans here" {
		t.Errorf("%v, %s", c, p.offline())
	}
}

// going is a person whose only kept folder is large, and who has just typed offline off. said returns what that command says in the end.
func going(t *testing.T) (p *person, said func() string) {
	p = stocked(t, "Finance/Documents/Plans")
	p.want(0, "", "down")
	p.crowded(60_000)
	p.want(0, "", "up")
	done := make(chan string, 1)
	go func() {
		out, code := p.run("offline", "off", "Finance/Documents/Plans")
		// Others that came meanwhile can be wanted again, and those are few.
		if left := p.parts(); code == 0 && strings.Contains(out, "is deleted") && left > 100 {
			t.Errorf("it says that all is deleted, and there are %d parts", left)
		}
		done <- out
	}()
	time.Sleep(1500 * time.Millisecond)
	return p, func() string { return <-done }
}

// parts is how many there are of all that is kept.
func (p *person) parts() int {
	left, _ := filepath.Glob(p.home + "/.cache/spoondrive/kept/*/??/*")
	return len(left)
}

// TestGoingAndDown stops the drive in the middle of that.
func TestGoingAndDown(t *testing.T) {
	p, said := going(t)
	out, code := p.run("down", "--now")
	left := p.parts()
	t.Logf("down: %d %s, parts left: %d\noffline off: %s", code, out, left, said())
	p.want(0, "", "up")
	p.within(2*time.Minute, "nothing is left after the next start", func() bool { return p.parts() == 0 })
}

// TestGoingAndLogout signs out in the middle of that.
func TestGoingAndLogout(t *testing.T) {
	p, said := going(t)
	out, code := p.run("logout")
	if left := p.parts(); left > 0 || code != 0 {
		t.Errorf("after the sign-out %d parts are left: %d %s", left, code, out)
	}
	t.Logf("logout: %s\noffline off: %s", out, said())
}

// TestGoingAndSomebodyElse has another person sign in in the middle of that.
func TestGoingAndSomebodyElse(t *testing.T) {
	p, said := going(t)
	p.fake.As("Alex Wilber", "alex@contoso.com")
	c := p.command("login", p.host, "--stdin")
	c.Stdin = strings.NewReader("FedAuth=" + p.fake.SignIn())
	out, err := c.CombinedOutput()
	if left := p.parts(); left > 0 || err != nil {
		t.Errorf("after the sign-in of somebody else %d parts are left: %v %s", left, err, out)
	}
	t.Logf("login: %s\noffline off: %s", out, said())
}

// TestGoingAndOnAgain wants it back in the middle of that.
func TestGoingAndOnAgain(t *testing.T) {
	p, said := going(t)
	began := time.Now()
	out, code := p.run("offline", "on", "Finance/Documents/Plans")
	t.Logf("offline on after %v: %d %s\n%s", time.Since(began), code, out, p.offline())
	p.within(3*time.Minute, "it says here", func() bool { return p.offline() == "Finance/Documents/Plans here" })
	p.unplugged()
	for name, want := range map[string]string{"/a.txt": "/Plans/a.txt", "/2027/b.txt": "/Plans/2027/b.txt"} {
		if text, err := os.ReadFile(p.file("Finance/Documents/Plans" + name)); err != nil || !bytes.Equal(text, bytes.Repeat([]byte(want), 5000)) {
			t.Errorf("it says here, and %s: %d bytes, %v", name, len(text), err)
		}
	}
	t.Logf("offline off: %s", said())
}

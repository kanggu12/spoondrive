//go:build !windows

package commands

import (
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/kanggu12/spoondrive/internal/fakepoint"
	"github.com/kanggu12/spoondrive/internal/system"
)

// TestUpWhileItGoesDown wants the drive again while another command still takes it down. The folder is off by then, and the service goes on
// for some seconds, because it tries once more to send what was changed.
func TestUpWhileItGoesDown(t *testing.T) {
	for _, one := range []struct {
		name  string
		words []string
	}{
		{"up", []string{"up"}},
		{"on", []string{"on", "finance/doc"}},
		{"write", []string{"write", "on", "finance/documents/plans"}},
	} {
		t.Run(one.name, func(t *testing.T) {
			p := newWriter(t)
			// SharePoint takes its time, so the service has something to send until its own is over.
			p.fake.Break(fakepoint.Faults{Slow: 20 * time.Second})
			p.save("late.txt", "late\n")
			down := p.command("down")
			if err := down.Start(); err != nil {
				t.Fatal(err)
			}
			p.within(20*time.Second, "the folder is off", func() bool { return !p.mounted() })
			p.want(0, "the drive is stopping", "status")
			p.want(0, "", one.words...)
			p.fake.Break(fakepoint.Faults{})
			if err := down.Wait(); err != nil {
				t.Errorf("down: %v", err)
			}
			// Longer than the first one had left.
			time.Sleep(8 * time.Second)
			if data, err := os.ReadFile(p.file("Finance/Documents/Notes.txt")); err != nil || !strings.Contains(string(data), "Friday") {
				t.Errorf("%q, %v", data, err)
			}
			p.want(0, "", "status", "--up")
		})
	}
}

// TestAnotherFolderWhileItIsWanted moves the folder while another command wants the drive, which is faster and starts it in the old one.
func TestAnotherFolderWhileItIsWanted(t *testing.T) {
	p := newPerson(t)
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	// Nobody can change the settings for a moment.
	lock, err := os.OpenFile(p.home+"/.local/state/spoondrive/config.lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := system.Lock(lock); err != nil {
		t.Fatal(err)
	}
	folder := p.command("folder", p.home+"/Work")
	if err := folder.Start(); err != nil {
		t.Fatal(err)
	}
	p.soon("the drive is down", func() bool { return len(p.services()) == 0 })
	p.want(0, "~/SharePoint", "up")
	lock.Close()
	if err := folder.Wait(); err != nil {
		t.Errorf("folder: %v", err)
	}
	if st := p.status(); !st.Running || st.Folder != p.home+"/Work" {
		t.Errorf("the drive is in %s, and up: %v", st.Folder, st.Running)
	}
}

// TestSignInWhileItGoesDown signs in again while another command takes the drive down. The libraries are not back then.
func TestSignInWhileItGoesDown(t *testing.T) {
	p := newWriter(t)
	// The server takes its time for the file alone, and the service tries to send it until its own is over.
	sent := make(chan struct{})
	p.way.Store(new(func(_ http.ResponseWriter, r *http.Request) bool {
		if strings.Contains(r.URL.String(), "late.txt") {
			<-sent
		}
		return false
	}))
	defer close(sent)
	p.save("late.txt", "late\n")
	down := p.command("down")
	if err := down.Start(); err != nil {
		t.Fatal(err)
	}
	p.within(20*time.Second, "the folder is off", func() bool { return !p.mounted() })
	c := p.command("login", p.host, "--stdin")
	c.Stdin = strings.NewReader("Cookie: FedAuth=" + p.fake.SignIn() + "\n")
	out, err := c.CombinedOutput()
	if err != nil || strings.Contains(string(out), "back") || !strings.Contains(string(out), "spoondrive up") {
		t.Errorf("%v: %s", err, out)
	}
	if err := down.Wait(); err != nil {
		t.Errorf("down: %v", err)
	}
}

// TestDownClosesItsWindowFirst has the page still open that says that a sign-in is done, and a browser that takes its time to close. down waits for
// that: systemd starts no new drive while the process of the old one is there.
func TestDownClosesItsWindowFirst(t *testing.T) {
	p := newPerson(t)
	desk := p.desk()
	p.more = append(p.more, "INVOCATION_ID=1")
	p.ended("ask")
	put(t, desk+"/slow")
	put(t, desk+"/press")
	if _, err := os.ReadDir(p.file("Finance/Documents/Quarter 3")); err != nil {
		t.Error(err)
	}
	p.soon("the window stays", func() bool { return strings.Contains(told(desk, "browser"), "shows You can close this window") })
	p.want(0, "", "down")
	if did := told(desk, "browser"); !strings.Contains(did, "closed") {
		t.Errorf("down did not wait for the window: %s", did)
	}
}

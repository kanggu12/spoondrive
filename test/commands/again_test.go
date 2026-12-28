//go:build !windows

package commands

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kanggu12/spoondrive/internal/fakepoint"
	"github.com/kanggu12/spoondrive/internal/service"
)

// browse is a browser as the sign-in needs it, without a screen: it takes questions from its file 3 and
// answers them on its file 4. In the folder it writes down what it was asked, and a file "asks" there says that
// Microsoft wants to see the person, which a hidden window cannot do. While there is a file "hold", nobody gets
// anywhere. With a file "shut" the person closes the window that says that the sign-in is done.
func browse(folder string, args []string) {
	note := func(what string) {
		f, err := os.OpenFile(filepath.Join(folder, "browser"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err == nil {
			f.WriteString(what + "\n")
			f.Close()
		}
	}
	// Everybody on the computer can read this line, and so it names nobody.
	if last := args[len(args)-1]; last != "about:blank" || strings.Contains(strings.Join(args, " "), "@") {
		note("the command line says " + strings.Join(args, " "))
	}
	page, hidden := "", slices.Contains(args, "--headless=new")
	word := "window"
	if hidden {
		word = "hidden"
	}
	defer note("closed")
	// A file "slow" makes it hang when it closes, as one that saves much.
	if _, err := os.Stat(filepath.Join(folder, "slow")); err == nil {
		defer time.Sleep(3 * time.Second)
	}
	_, err := os.Stat(filepath.Join(folder, "asks"))
	asks := err == nil
	began, cookie, last, shut := time.Now(), "", 0, atomic.Bool{}
	in, out := bufio.NewReader(os.NewFile(3, "questions")), os.NewFile(4, "answers")
	for {
		line, err := in.ReadBytes(0)
		if err != nil {
			return
		}
		var q struct {
			ID     int
			Method string
			Params struct{ URL, Body string }
		}
		if json.Unmarshal(line[:len(line)-1], &q) != nil {
			return
		}
		var result any = struct{}{}
		say := func(what map[string]any) {
			data, _ := json.Marshal(what)
			out.Write(append(data, 0))
		}
		switch q.Method {
		case "Target.getTargets":
			at := page
			if asks && hidden && page != "" {
				at = "https://login.contoso.com/"
			}
			result = map[string]any{"targetInfos": []any{map[string]string{"targetId": "1", "type": "page", "url": at}}}
			if shut.Load() {
				// Some go on for a while without a window.
				result = map[string]any{"targetInfos": []any{}}
			}
		case "Target.attachToTarget":
			result = map[string]string{"sessionId": "s"}
		case "Page.navigate":
			if page == "" {
				page, began = q.Params.URL, time.Now()
				note(word + " " + page)
			} else {
				note("goes to " + q.Params.URL)
				// This request does not leave the browser, and the answer comes when the page is there.
				last = q.ID
				say(map[string]any{"method": "Fetch.requestPaused", "sessionId": "s", "params": map[string]any{"requestId": "r"}})
				continue
			}
		case "Fetch.fulfillRequest":
			body, _ := base64.StdEncoding.DecodeString(q.Params.Body)
			for _, text := range regexp.MustCompile(`<(?:h1|b|span|p class="who")>([^<]+)`).FindAllSubmatch(body, -1) {
				note("shows " + html.UnescapeString(string(text[1])))
			}
			say(map[string]any{"id": last, "result": struct{}{}})
		case "Target.setDiscoverTargets":
			go func() {
				for ; ; time.Sleep(50 * time.Millisecond) {
					if _, err := os.Stat(filepath.Join(folder, "shut")); err == nil {
						shut.Store(true)
						say(map[string]any{"method": "Target.targetDestroyed", "params": map[string]any{"targetId": "1"}})
						return
					}
				}
			}()
		case "Storage.getCookies":
			_, held := os.Stat(filepath.Join(folder, "hold"))
			if cookie == "" && page != "" && !(asks && hidden) && held != nil && time.Since(began) > time.Second {
				cookie = signedInAt(page)
			}
			u, _ := url.Parse(page)
			result = map[string]any{"cookies": []any{map[string]string{"name": "FedAuth", "value": cookie, "domain": u.Hostname()}}}
		}
		say(map[string]any{"id": q.ID, "result": result})
		if q.Method == "Browser.close" {
			return
		}
	}
}

// signedInAt does what the sign-in page of the fake server does with a browser.
func signedInAt(page string) string {
	u, _ := url.Parse(page)
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Get("http://" + u.Host + "/signin?done=1&back=/")
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	for _, k := range resp.Cookies() {
		if k.Name == "FedAuth" {
			return k.Value
		}
	}
	return ""
}

// desk gives a person a screen with a browser and with notifications, and returns the folder in which both write down
// what they do. A file "press" in it presses the button.
func (p *person) desk() string {
	p.Helper()
	folder := p.TempDir()
	for name, does := range map[string]string{
		"xdg-open": `printf '%s\n' "$*" >> '` + folder + `/opened'`,
		"chromium": "SPOONDRIVE_THROWAWAY=1 BROWSE='" + folder + "' exec '" + os.Args[0] + "' \"$@\"",
		"notify-send": `printf '%s\n' "$*" >> '` + folder + `/notices'
trap 'echo gone >> "` + folder + `/notices"; exit 0' INT
while [ ! -e '` + folder + `/press' ]; do sleep 0.1; done
rm '` + folder + `/press'
echo yes`,
	} {
		if err := os.WriteFile(filepath.Join(folder, name), []byte("#!/bin/sh\n"+does+"\n"), 0o755); err != nil {
			p.Fatal(err)
		}
	}
	p.more = []string{"DISPLAY=:0", "PATH=" + folder + ":" + os.Getenv("PATH")}
	return folder
}

// told returns what the browser or the notifications wrote down.
func told(folder, what string) string {
	data, _ := os.ReadFile(filepath.Join(folder, what))
	return string(data)
}

// ended has a library on whose sign-in has ended, and which knows nothing of the folder Quarter 3 yet.
func (p *person) ended(renew string) {
	p.Helper()
	p.signIn()
	p.want(0, "is on", "on", "finance/doc", "design/assets")
	if renew != "" {
		p.want(0, "* "+renew, "renew", renew)
	}
	names, err := os.ReadDir(p.file("Finance/Documents"))
	if err != nil || len(names) == 0 {
		p.Fatal(err)
	}
	p.fake.SignOut()
}

// TestItSignsInAgainByItself has Microsoft remember the person. Whoever reads notices nothing but a short wait.
func TestItSignsInAgainByItself(t *testing.T) {
	p := newPerson(t)
	desk := p.desk()
	p.ended("")
	names, err := os.ReadDir(p.file("Finance/Documents/Quarter 3"))
	if err != nil || len(names) != 2 {
		t.Errorf("%v %v", names, err)
	}
	if data, err := os.ReadFile(p.file("Finance/Documents/Notes.txt")); err != nil || !strings.Contains(string(data), "Friday") {
		t.Errorf("%q %v", data, err)
	}
	did := told(desk, "browser")
	if !strings.HasPrefix(did, "hidden "+p.host+"/_layouts/15/sharepoint.aspx?login_hint=minji%40contoso.com\n") || strings.Contains(did, "window") || strings.Contains(did, "shows") {
		t.Errorf("the browser: %s", did)
	}
	if n := told(desk, "notices"); n != "" {
		t.Errorf("somebody was asked: %s", n)
	}
	// Whoever waited goes on at once, and the line follows when the browser has closed.
	p.soon("the log says so", func() bool {
		out, code := p.run("log")
		return code == 0 && strings.Contains(out, "again without a window, in")
	})
	if st := p.status(); st.Accounts[0].State != "ok" || st.Accounts[0].Email != fakepoint.Email || st.Renew != "auto" {
		t.Errorf("%+v", st)
	}
}

// TestSomebodyIsAsked has Microsoft ask for the password. A press on the notification opens the window, and
// what was opened goes on.
func TestSomebodyIsAsked(t *testing.T) {
	for _, renew := range []string{"auto", "ask"} {
		t.Run(renew, func(t *testing.T) {
			p := newPerson(t)
			desk := p.desk()
			if err := os.WriteFile(desk+"/asks", nil, 0o600); err != nil {
				t.Fatal(err)
			}
			p.ended(renew)
			listed, read := make(chan error, 1), make(chan error, 1)
			go func() { _, err := os.ReadDir(p.file("Finance/Documents/Quarter 3")); listed <- err }()
			go func() { _, err := os.ReadFile(p.file("Design/Assets/film.mp4")); read <- err }()
			p.soon("a notification", func() bool { return strings.Contains(told(desk, "notices"), "Sign in to SharePoint again") })
			if hidden := strings.HasPrefix(told(desk, "browser"), "hidden "); hidden != (renew == "auto") {
				t.Errorf("the browser: %s", told(desk, "browser"))
			}
			if strings.Contains(told(desk, "browser"), "window ") {
				t.Errorf("a window before anybody pressed: %s", told(desk, "browser"))
			}
			if err := os.WriteFile(desk+"/press", nil, 0o600); err != nil {
				t.Fatal(err)
			}
			for what, ends := range map[string]chan error{"the folder": listed, "the file": read} {
				select {
				case err := <-ends:
					if err != nil {
						t.Errorf("%s: %v", what, err)
					}
				case <-time.After(40 * time.Second):
					t.Fatalf("%s still waits", what)
				}
			}
			since := func() string { _, did, _ := strings.Cut(told(desk, "browser"), "window "); return did }
			p.soon("the window says that it is done", func() bool {
				return strings.Contains(since(), "shows You can close this window\nshows Your libraries are back in ~/SharePoint")
			})
			time.Sleep(time.Second)
			if strings.Contains(since(), "closed") {
				t.Errorf("it closes by itself: %s", since())
			}
			put(t, desk+"/shut")
			p.soon("the person closes it", func() bool { return strings.Contains(since(), "closed") })
			if n := strings.Count(told(desk, "notices"), "Sign in to SharePoint again"); n != 1 {
				t.Errorf("%d notifications", n)
			}
		})
	}
}

// TestSignedInAnotherWay takes the notification away when nobody has to press it any more.
func TestSignedInAnotherWay(t *testing.T) {
	p := newPerson(t)
	desk := p.desk()
	p.ended("ask")
	listed := make(chan error, 1)
	go func() { _, err := os.ReadDir(p.file("Finance/Documents/Quarter 3")); listed <- err }()
	p.soon("a notification", func() bool { return told(desk, "notices") != "" })
	began := time.Now()
	out := p.want(0, "2 libraries are back", "login")
	if strings.Contains(out, "looking") || strings.Contains(out, "Libraries") {
		t.Errorf("it looks for all libraries: %s", out)
	}
	t.Logf("signed in again after %s:\n%s", time.Since(began), out)
	select {
	case err := <-listed:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(10 * time.Second):
		t.Error("the folder still waits")
	}
	p.soon("the notification goes", func() bool { return strings.Contains(told(desk, "notices"), "gone") })
}

// put makes an empty file, which tells the browser or the notifications something.
func put(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestSignedOutMeanwhile signs out while the drive signs in by itself. That counts, and nothing comes back.
func TestSignedOutMeanwhile(t *testing.T) {
	for name, words := range map[string][]string{"everything": {"logout"}, "one of two": {"logout", ""}} {
		t.Run(name, func(t *testing.T) {
			p := newPerson(t)
			desk := p.desk()
			p.ended("auto")
			if len(words) > 1 {
				words[1] = p.host
				other := fakepoint.New().Sample().Abroad()
				web := httptest.NewServer(other)
				defer web.Close()
				c := p.command("login", web.URL, "--stdin")
				c.Stdin = strings.NewReader("Cookie: FedAuth=" + other.SignIn() + "\n")
				if out, err := c.CombinedOutput(); err != nil {
					t.Fatalf("%v %s", err, out)
				}
			}
			put(t, desk+"/hold")
			listed := make(chan error, 1)
			go func() { _, err := os.ReadDir(p.file("Finance/Documents/Quarter 3")); listed <- err }()
			p.soon("a hidden one", func() bool { return strings.Contains(told(desk, "browser"), "hidden ") })
			p.want(0, "Signed out of", words...)
			if err := os.Remove(desk + "/hold"); err != nil {
				t.Fatal(err)
			}
			select {
			case <-listed:
			case <-time.After(10 * time.Second):
				t.Error("the folder still waits")
			}
			p.soon("the browser closes", func() bool { return strings.Contains(told(desk, "browser"), "closed") })
			time.Sleep(2 * time.Second)
			for _, one := range p.status().Accounts {
				if one.Host == p.host && (len(words) > 1 || one.State != "signed out") {
					t.Errorf("signed in again: %+v", one)
				}
			}
			if n := told(desk, "notices"); n != "" {
				t.Errorf("somebody was asked: %s", n)
			}
		})
	}
}

// TestNobodyKnowsWho has the server's first site closed to the person. A library that is on says who it is.
func TestNobodyKnowsWho(t *testing.T) {
	p := newPerson(t)
	desk := p.desk()
	p.ended("auto")
	p.fake.Close("/", true)
	if _, err := os.ReadDir(p.file("Finance/Documents/Quarter 3")); err != nil {
		t.Error(err)
	}
	if st := p.status(); st.Accounts[0].Email != fakepoint.Email || st.Accounts[0].Name == "" {
		t.Errorf("%+v", st.Accounts)
	}
	if n := told(desk, "notices"); n != "" {
		t.Errorf("somebody was asked: %s", n)
	}
}

// TestSomebodyElseInTheWindow has another person sign in, in the window that the notification opened. That one is signed
// in then, and sees nothing of the first person.
func TestSomebodyElseInTheWindow(t *testing.T) {
	p := newPerson(t)
	desk := p.desk()
	p.ended("ask")
	if _, err := os.Stat(p.file("Design/Assets")); err != nil {
		t.Error(err)
	}
	go func() { _, _ = os.ReadDir(p.file("Finance/Documents/Quarter 3")) }()
	p.soon("a notification", func() bool { return strings.Contains(told(desk, "notices"), "Sign in to SharePoint again") })
	p.fake.As("Alex Wilber", "alex@contoso.com")
	p.fake.Close("/sites/finance", true)
	put(t, desk+"/press")
	p.soon("the other person is signed in", func() bool {
		st := p.status()
		return len(st.Accounts) == 1 && st.Accounts[0].Email == "alex@contoso.com" && st.Accounts[0].State == service.Good
	})
	if names, err := os.ReadDir(p.file("Finance/Documents")); err == nil {
		t.Errorf("the folder of the first person: %v", names)
	}
	if names, err := os.ReadDir(p.file("Design/Assets")); err != nil || len(names) == 0 {
		t.Errorf("what both may open: %v %v", names, err)
	}
	out, _ := p.run("log")
	t.Logf("%s", out)
}

// TestDoesNotWaitForTheWindow opens a folder as soon as the new sign-in is there, though the browser takes its time.
func TestDoesNotWaitForTheWindow(t *testing.T) {
	p := newPerson(t)
	desk := p.desk()
	p.ended("auto")
	put(t, desk+"/slow")
	if _, err := os.ReadDir(p.file("Finance/Documents/Quarter 3")); err != nil {
		t.Error(err)
	}
	if did := told(desk, "browser"); strings.Contains(did, "closed") {
		t.Errorf("it waited for the browser: %s", did)
	}
	p.soon("the browser closes", func() bool { return strings.Contains(told(desk, "browser"), "closed") })
}

// TestDownWhileSomebodySignsIn stops the drive with a window open that takes its time to close. down waits for that,
// and the drive comes up again at once.
func TestDownWhileSomebodySignsIn(t *testing.T) {
	p := newPerson(t)
	desk := p.desk()
	p.ended("ask")
	put(t, desk+"/hold")
	put(t, desk+"/slow")
	go os.ReadDir(p.file("Finance/Documents/Quarter 3"))
	p.soon("a notification", func() bool { return told(desk, "notices") != "" })
	put(t, desk+"/press")
	p.soon("a window", func() bool { return strings.Contains(told(desk, "browser"), "window ") })
	p.want(0, "", "down", "--now")
	if did := told(desk, "browser"); !strings.Contains(did, "closed") {
		t.Errorf("the window is still there: %s", did)
	}
	p.want(0, "", "up")
}

// TestResetWhileSomebodyIsAsked leaves no file of the drive behind, though a program was waiting.
func TestResetWhileSomebodyIsAsked(t *testing.T) {
	p := newPerson(t)
	desk := p.desk()
	p.ended("ask")
	go os.ReadDir(p.file("Finance/Documents/Quarter 3"))
	p.soon("a notification", func() bool { return told(desk, "notices") != "" })
	p.want(0, "as it was after the installation", "reset", "--yes", "--now")
	p.soon("the notification goes", func() bool { return strings.Contains(told(desk, "notices"), "gone") })
	time.Sleep(time.Second)
	if left, err := os.ReadDir(filepath.Join(p.home, ".local/state/spoondrive")); err == nil {
		t.Errorf("left: %v", left)
	}
}

// TestSignInAgainForPrograms tells a program how many libraries there are, also when nobody looked for them.
func TestSignInAgainForPrograms(t *testing.T) {
	p := newPerson(t)
	p.desk()
	p.ended("off")
	p.want(0, `"libraries": `, "login", "--json")
}

// TestNobodyIsAsked has renew off: programs get the error, and nothing opens.
func TestNobodyIsAsked(t *testing.T) {
	p := newPerson(t)
	desk := p.desk()
	p.ended("off")
	began := time.Now()
	out, err := exec.Command("ls", p.file("Finance/Documents/Quarter 3")).CombinedOutput()
	if err == nil || !strings.Contains(string(out), "expired") || time.Since(began) > 10*time.Second {
		t.Errorf("after %s: %v %s", time.Since(began), err, out)
	}
	if did := told(desk, "browser") + told(desk, "notices"); did != "" {
		t.Errorf("it did: %s", did)
	}
	p.want(0, "Signed out of", "ls", "--refresh")
	p.want(2, "auto, ask or off", "renew", "sometimes")
	p.want(2, "auto, ask or off", "renew", "")
	p.want(0, `"renew": "off"`, "renew", "--json")
}

// TestTheWindowStays leaves the window to the person after the sign-in. Nothing waits for it, and it goes when its
// profile is needed.
func TestTheWindowStays(t *testing.T) {
	p := newPerson(t)
	desk := p.desk()
	socket := p.home + "/.local/state/spoondrive/window.socket"
	did := func() string { return told(desk, "browser") }
	p.want(0, "Minji Kim", "login", p.host)
	if got := did(); !strings.Contains(got, "goes to https://spoondrive.localhost/signed-in\nshows You are signed in\nshows Minji Kim\nshows minji@contoso.com\nshows You can close this window\n") || strings.Contains(got, "closed") {
		t.Errorf("the window: %s", got)
	}
	// Another sign-in needs the profile, and two browsers never have it at the same time.
	p.want(0, "Minji Kim", "login", p.host)
	if got := strings.Split(did(), "window ")[1:]; len(got) != 2 || !strings.HasSuffix(got[0], "closed\n") || strings.Contains(got[1], "closed") {
		t.Errorf("the second one: %q", got)
	}
	p.want(0, "Signed out", "logout")
	if n := strings.Count(did(), "closed"); n != 2 {
		t.Errorf("%d closed after the sign-out: %s", n, did())
	}
	p.want(0, "Minji Kim", "login", p.host)
	put(t, desk+"/shut")
	p.soon("the person closes it", func() bool { return strings.Count(did(), "closed") == 3 })
	p.soon("and nothing is left of it", func() bool { _, err := os.Lstat(socket); return err != nil })
	if err := os.Remove(desk + "/shut"); err != nil {
		t.Fatal(err)
	}

	// Where it cannot stay, it closes, and the sign-in counts all the same.
	if err := os.MkdirAll(socket+"/in the way", 0o700); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	p.want(0, "Minji Kim", "login", p.host)
	if n := strings.Count(did(), "closed"); n != 4 || time.Since(began) > 5*time.Second {
		t.Errorf("%d closed after %s: %s", n, time.Since(began), did())
	}
}

// TestWhatTheWindowSays has the window name what comes next, which is not the same after every command.
func TestWhatTheWindowSays(t *testing.T) {
	p := newPerson(t)
	desk := p.desk()
	did := func() string { return told(desk, "browser") }
	x := p.terminal(program + " login " + p.host)
	x.sees("numbers, or part of a name.")
	if !strings.Contains(did(), "shows Choose your libraries in the terminal\n") {
		t.Errorf("before the choice: %s", did())
	}
	x.types("\x03")
	if !x.ends(10 * time.Second) {
		t.Fatalf("it goes on: %s", x.said)
	}
	p.want(0, "Signed out", "logout")
	// Here the library is chosen already.
	x = p.terminal(program + " on " + p.host + "/sites/finance/Shared%20Documents")
	x.sees("Finance/Documents is on")
	if _, last, _ := strings.Cut(did(), "closed\n"); !strings.Contains(last, "shows You can close this window\nshows Go on in the terminal\n") {
		t.Errorf("after an address: %s", last)
	}

	// Signed out of this server and not of the other one, the window does not go on saying the opposite.
	other := fakepoint.New().Sample().Abroad()
	web := httptest.NewServer(other)
	defer web.Close()
	c := p.command("login", web.URL, "--stdin")
	c.Stdin = strings.NewReader("Cookie: FedAuth=" + other.SignIn() + "\n")
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	p.want(0, "Signed out", "logout", p.host)
	if n := strings.Count(did(), "closed\n"); n != 2 {
		t.Errorf("%d closed: %s", n, did())
	}
}

// TestTheDriveClosesItsWindow is for systemd, which kills all that a service has started. The browser saves its profile
// before that.
func TestTheDriveClosesItsWindow(t *testing.T) {
	p := newPerson(t)
	desk := p.desk()
	p.more = append(p.more, "INVOCATION_ID=1")
	p.ended("ask")
	put(t, desk+"/press")
	if _, err := os.ReadDir(p.file("Finance/Documents/Quarter 3")); err != nil {
		t.Error(err)
	}
	p.soon("the window stays", func() bool { return strings.Contains(told(desk, "browser"), "shows You can close this window") })
	time.Sleep(500 * time.Millisecond)
	if did := told(desk, "browser"); strings.Contains(did, "closed") {
		t.Errorf("it closes by itself: %s", did)
	}
	p.want(0, "", "down")
	p.soon("it closes with the drive", func() bool { return strings.Contains(told(desk, "browser"), "closed") })
}

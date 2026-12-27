//go:build !windows

package commands

import (
	"bufio"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kanggu12/spoondrive/internal/fakepoint"
	"github.com/kanggu12/spoondrive/internal/service"
)

// browse is a browser as the sign-in needs it, without a screen: it takes questions from its file 3 and
// answers them on its file 4. In the folder it writes down what it was asked, and a file "asks" there says that
// Microsoft wants to see the person, which a hidden window cannot do. While there is a file "hold", nobody gets
// anywhere.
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
	began, cookie := time.Now(), ""
	in, out := bufio.NewReader(os.NewFile(3, "questions")), os.NewFile(4, "answers")
	for {
		line, err := in.ReadBytes(0)
		if err != nil {
			return
		}
		var q struct {
			ID     int
			Method string
			Params struct{ URL string }
		}
		if json.Unmarshal(line[:len(line)-1], &q) != nil {
			return
		}
		var result any = struct{}{}
		switch q.Method {
		case "Target.getTargets":
			at := page
			if asks && hidden && page != "" {
				at = "https://login.contoso.com/"
			}
			result = map[string]any{"targetInfos": []any{map[string]string{"targetId": "1", "type": "page", "url": at}}}
		case "Target.attachToTarget":
			result = map[string]string{"sessionId": "s"}
		case "Page.navigate":
			if page == "" {
				page, began = q.Params.URL, time.Now()
				note(word + " " + page)
			} else {
				note("shows " + q.Params.URL[:min(20, len(q.Params.URL))])
			}
		case "Storage.getCookies":
			_, held := os.Stat(filepath.Join(folder, "hold"))
			if cookie == "" && page != "" && !(asks && hidden) && held != nil && time.Since(began) > time.Second {
				cookie = signedInAt(page)
			}
			u, _ := url.Parse(page)
			result = map[string]any{"cookies": []any{map[string]string{"name": "FedAuth", "value": cookie, "domain": u.Hostname()}}}
		}
		data, _ := json.Marshal(map[string]any{"id": q.ID, "result": result})
		out.Write(append(data, 0))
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
			p.soon("the window says goodbye and closes", func() bool {
				_, did, _ := strings.Cut(told(desk, "browser"), "window ")
				return strings.Contains(did, "shows data:text/html") && strings.Contains(did, "closed")
			})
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

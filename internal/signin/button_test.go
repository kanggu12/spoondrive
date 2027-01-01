package signin

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// within is for a question to the browser. A page that closes at this moment never answers, and Edge can take more than ten seconds right after its
// start.
func within(t *testing.T) context.Context {
	ctx, stop := context.WithTimeout(t.Context(), 40*time.Second)
	t.Cleanup(stop)
	return ctx
}

// target is a page of the browser, a window of an extension, or its worker.
func (w *Window) targets(t *testing.T) (all []page) {
	var is struct {
		TargetInfos []page `json:"targetInfos"`
	}
	if err := w.ask(within(t), "Target.getTargets", map[string]any{"filter": []map[string]any{{}}}, &is); err != nil {
		t.Fatal(err)
	}
	return is.TargetInfos
}

// talk begins to talk to one of them as soon as it is there.
func (w *Window) talk(t *testing.T, which func(page) bool) string {
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		for _, p := range w.targets(t) {
			var to struct {
				SessionID string `json:"sessionId"`
			}
			if which(p) && w.ask(within(t), "Target.attachToTarget", map[string]any{"targetId": p.ID, "flatten": true}, &to) == nil {
				return to.SessionID
			}
		}
	}
	t.Fatalf("it never came: %+v", w.targets(t))
	return ""
}

// says runs something in a page, and returns what comes of it as text.
func (w *Window) says(ctx context.Context, session, code string) (string, error) {
	var is struct {
		Result struct {
			Value any `json:"value"`
		} `json:"result"`
		Wrong *struct {
			Exception struct {
				Description string `json:"description"`
			} `json:"exception"`
		} `json:"exceptionDetails"`
	}
	if err := w.askPage(ctx, session, "Runtime.evaluate", map[string]any{"expression": code, "awaitPromise": true, "returnByValue": true, "userGesture": true}, &is); err != nil {
		return "", err
	}
	if is.Wrong != nil {
		return "", errorText(is.Wrong.Exception.Description)
	}
	text, _ := is.Result.Value.(string)
	return text, nil
}

type errorText string

func (e errorText) Error() string { return string(e) }

// TestButton loads the extension into a real browser, presses its button on pages, and reads its window.
func TestButton(t *testing.T) {
	browser, program, link := os.Getenv("SPOONDRIVE_TEST_BUTTON"), os.Getenv("SPOONDRIVE_TEST_PROGRAM"), os.Getenv("SPOONDRIVE_TEST_LINK")
	if browser == "" {
		t.Skip("this needs a browser, spoondrive, and a drive with a library")
	}
	var is struct {
		Folder   string
		Browsers []string
	}
	command := func() {
		out, err := exec.Command(program, "extension", "--json").Output()
		if err != nil || json.Unmarshal(out, &is) != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	if out, err := exec.Command(program, "extension", "off").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	command()
	if len(is.Browsers) > 0 {
		t.Fatalf("%v have the button before", is.Browsers)
	}
	b, err := Find(browser)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SPOONDRIVE_BROWSER_FLAGS", os.Getenv("SPOONDRIVE_BROWSER_FLAGS")+" --enable-unsafe-extension-debugging")
	profiles := os.Getenv("SPOONDRIVE_TEST_PROFILES")
	if profiles == "" {
		if profiles, err = os.MkdirTemp("", "button"); err != nil {
			t.Fatal(err)
		}
		// On Windows a part of the browser can have a file of its profile for a few seconds more than the browser runs. t.TempDir waits for two.
		t.Cleanup(func() {
			for end := time.Now().Add(20 * time.Second); ; time.Sleep(200 * time.Millisecond) {
				if err := os.RemoveAll(profiles); err == nil || time.Now().After(end) {
					t.Logf("the profile of the browser has gone: %v", err == nil)
					return
				}
			}
		})
	}
	apart(t, profiles)
	w, err := Open(t.Context(), b, profiles, "about:blank", false)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	var about struct {
		Product string `json:"product"`
	}
	if err := w.ask(within(t), "Browser.getVersion", nil, &about); err != nil {
		t.Fatal(err)
	}
	t.Log(about.Product)
	var has struct {
		ID string `json:"id"`
	}
	if err := w.ask(within(t), "Extensions.loadUnpacked", map[string]any{"path": is.Folder}, &has); err != nil {
		t.Fatal(err)
	}
	ours := "chrome-extension://" + has.ID + "/"
	t.Log(ours)
	for end := time.Now().Add(15 * time.Second); len(is.Browsers) == 0 && time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		command()
	}
	t.Logf("said hello: %v", is.Browsers)
	if len(is.Browsers) != 1 {
		t.Error("the browser did not say that it has the button")
	}
	worker := w.talk(t, func(p page) bool { return p.Type == "service_worker" && strings.HasPrefix(p.URL, ours) })

	// The page is there without a network.
	tab := w.talk(t, func(p page) bool { return p.Type == "page" && !strings.HasPrefix(p.URL, ours) })
	const shows = "https://contoso.sharepoint.com/sites/finance/Shared%20Documents/Forms/AllItems.aspx?id=%2Fsites%2Ffinance%2FShared%20Documents%2FQuarter%203"
	w.heard = make(chan reply, 10)
	if err := w.askPage(within(t), tab, "Fetch.enable", nil, nil); err != nil {
		t.Fatal(err)
	}
	go func() {
		for r := range w.heard {
			var p struct {
				RequestID string `json:"requestId"`
			}
			if r.Method == paused && json.Unmarshal(r.Params, &p) == nil {
				_ = w.askPage(context.Background(), r.Session, "Fetch.fulfillRequest", map[string]any{"requestId": p.RequestID, "responseCode": 200, "body": base64.StdEncoding.EncodeToString([]byte("<title>Documents</title><h1>Documents</h1>"))}, nil)
			}
		}
	}()
	if err := w.askPage(within(t), tab, "Page.navigate", map[string]any{"url": shows}, nil); err != nil {
		t.Fatal(err)
	}

	// The browser gives the address only to a press on the page that has it.
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if at, err := w.says(within(t), tab, `document.readyState + " " + location.href`); err == nil && at == "complete "+shows {
			break
		} else if time.Now().After(end) {
			t.Fatalf("the page does not come: %s %v", at, err)
		}
	}

	popup := func(p page) bool { return strings.HasPrefix(p.URL, ours+"popup.html") }
	pictures := os.Getenv("SPOONDRIVE_TEST_PICTURES")
	picture := func(name, session string) {
		var shot struct {
			Data []byte `json:"data"`
		}
		if pictures == "" {
			return
		}
		if name == "dark" {
			_ = w.askPage(within(t), session, "Emulation.setEmulatedMedia", map[string]any{"features": []map[string]string{{"name": "prefers-color-scheme", "value": "dark"}}}, nil)
		}
		if err := w.askPage(within(t), session, "Page.captureScreenshot", nil, &shot); err != nil {
			t.Logf("no picture of %s: %v", name, err)
			return
		}
		if err := os.WriteFile(filepath.Join(pictures, "button-"+strings.ReplaceAll(strings.ToLower(b.Name), " ", "-")+"-"+name+".png"), shot.Data, 0o600); err != nil {
			t.Error(err)
		}
	}
	// window waits until the window says something, and takes a picture of it. again presses once more if the file manager of the step before came late and closed it.
	window := func(name, want string, again func()) string {
		session, text := w.talk(t, popup), ""
		for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			said, err := w.says(within(t), session, `document.body?.innerText ?? ""`)
			if err != nil {
				t.Logf("%s: %v", name, err)
				if again == nil {
					break
				}
				again()
				session, text, again = w.talk(t, popup), "", nil
				continue
			}
			if said != text {
				t.Logf("%s: %q", name, said)
				text = said
			}
			if strings.Contains(said, want) {
				break
			}
		}
		if !strings.Contains(text, want) {
			t.Errorf("%s: it says %q and never %q", name, text, want)
		}
		picture(name, session)
		return session
	}
	gone := func(session string) {
		if runtime.GOOS == "windows" {
			// The window of Explorer comes a moment after the answer, and would close that of the next step.
			time.Sleep(2 * time.Second)
		}
		if _, err := w.says(within(t), session, `window.close()`); err != nil {
			t.Logf("the window closed without an answer: %v", err)
		}
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			there := false
			for _, p := range w.targets(t) {
				there = there || popup(p)
			}
			if !there {
				return
			}
		}
		t.Error("the window of the button stays")
	}
	// read is how often the window could be read to its end.
	read := 0
	// opened does something that opens a folder, and waits until the file manager shows that. The window closes when that comes in front of it, and a browser
	// that is not in front shows none.
	opened := func(name, folder string, does func()) {
		shows := fileManager(t)
		does()
		shown := make(chan bool, 1)
		go func() {
			for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
				if shows(folder) {
					shown <- true
					return
				}
			}
			shown <- false
		}()
		session, of, text, is, there := "", "", "", false, true
		// The worker has nothing under way any more when a window has asked it what came of the link, or when none comes.
		under := func() bool {
			begun, err := w.says(within(t), worker, `String(begun)`)
			return err == nil && begun != "null"
		}
		for open := shown; open != nil || there && !strings.Contains(text, "Opened"); time.Sleep(50 * time.Millisecond) {
			select {
			case is = <-open:
				open = nil
				for end := time.Now().Add(15 * time.Second); under() && time.Now().Before(end); {
					time.Sleep(50 * time.Millisecond)
				}
			default:
			}
			there = false
			for _, p := range w.targets(t) {
				if !popup(p) {
					continue
				}
				if there = true; of != p.ID {
					var to struct {
						SessionID string `json:"sessionId"`
					}
					if w.ask(within(t), "Target.attachToTarget", map[string]any{"targetId": p.ID, "flatten": true}, &to) != nil {
						continue
					}
					of, session = p.ID, to.SessionID
				}
				said, err := w.says(within(t), session, `document.body?.innerText ?? ""`)
				if err != nil || said == text {
					continue
				}
				t.Logf("%s: %q", name, said)
				if text = said; strings.Contains(said, "Opened") {
					read++
					picture(name, session)
				}
			}
		}
		if !is {
			t.Errorf("%s: %s is not in the file manager, and the window says %q", name, folder, text)
		}
		gone(session)
	}
	click := func(session, label string) {
		data, _ := json.Marshal(label)
		if _, err := w.says(within(t), session, `[...document.querySelectorAll("button")].find((b) => b.textContent === `+string(data)+`).click()`); err != nil {
			t.Error(err)
		}
	}
	press := func() {
		var front string
		for _, p := range w.targets(t) {
			// Edge has others of its own.
			if p.Type == "tab" && p.URL == shows {
				front = p.ID
			}
		}
		if err := w.ask(within(t), "Extensions.triggerAction", map[string]any{"id": has.ID, "targetId": front}, nil); err != nil {
			t.Logf("no press by the browser itself: %v", err)
			if _, err := w.says(within(t), worker, `chrome.action.openPopup()`); err != nil {
				t.Fatal(err)
			}
		}
	}

	// A page of a server that nobody is signed in to.
	press()
	gone(window("off", "Turn it on", press))

	// The menu of a link to a library that is on.
	choose := func(to string) {
		data, _ := json.Marshal(map[string]string{"linkUrl": to, "menuItemId": "link"})
		if _, err := w.says(within(t), worker, `chrome.contextMenus.onClicked.dispatch(`+string(data)+`)`); err != nil {
			t.Fatal(err)
		}
	}
	opened("opened", "Finance/Documents/Quarter 3", func() { choose(link) })

	// One to a library that is not on, which opens after a press.
	server := link[:strings.Index(link, "/sites/")]
	logo := func() { choose(server + "/sites/design/Shared%20Documents/Logo.svg?csf=1&web=1") }
	logo()
	session := window("dark", "Turn it on", logo)
	opened("on", "Design/Documents", func() { click(session, "Turn it on") })
	// It is on, whether or not there was time to say so.
	for end := time.Now().Add(15 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		if out, err := exec.Command(program, "status", "--json").Output(); err == nil && strings.Contains(string(out), `"Design/Documents"`) {
			break
		} else if time.Now().After(end) {
			t.Errorf("the library is not on: %v %s", err, out)
			break
		}
	}

	// One that leads nowhere, and one to a site with several libraries.
	nowhere := func() { choose(strings.Replace(link, "Quarter%203", "Nothing", 1)) }
	nowhere()
	gone(window("nowhere", "There is no", nowhere))
	opened("site", "Finance/Documents", func() { choose(link[:strings.Index(link, "/Shared")]) })

	// Somebody has signed out since. The sign-in is another window, and with that the one of the button can close: all goes on without it.
	if out, err := exec.Command(program, "logout").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	choose(link)
	session = window("signed-out", "Sign in", func() { choose(link) })
	click(session, "Sign in")
	gone(session)
	for end := time.Now().Add(40 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		if out, err := exec.Command(program, "status", "--json").Output(); err == nil && strings.Contains(string(out), `"state": "ok"`) {
			break
		} else if time.Now().After(end) {
			t.Errorf("the sign-in ended with the window of the button: %v %s", err, out)
			break
		}
	}
	opened("signed-in", "Finance/Documents/Quarter 3", func() { choose(link) })
	if read == 0 && runtime.GOOS != "windows" {
		t.Error("the window never said that something is open")
	}

	// As it was before, for another browser.
	for _, words := range [][]string{{"off", "design/documents"}, {"extension", "off"}} {
		if out, err := exec.Command(program, words...).CombinedOutput(); err != nil {
			t.Errorf("%v: %v %s", words, err, out)
		}
	}
}

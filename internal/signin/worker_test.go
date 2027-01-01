//go:build !windows

package signin

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestWorkerOfTheButton has another extension open the window of the button, and the worker end while it waits for the program. It needs the same as TestButton.
func TestWorkerOfTheButton(t *testing.T) {
	browser, program, link := os.Getenv("SPOONDRIVE_TEST_BUTTON"), os.Getenv("SPOONDRIVE_TEST_PROGRAM"), os.Getenv("SPOONDRIVE_TEST_LINK")
	if browser == "" {
		t.Skip("this needs a browser, spoondrive, and a drive with a library")
	}
	var is struct{ Folder string }
	if out, err := exec.Command(program, "extension", "--json").Output(); err != nil || json.Unmarshal(out, &is) != nil {
		t.Fatalf("%v %s", err, out)
	}
	b, err := Find(browser)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SPOONDRIVE_BROWSER_FLAGS", os.Getenv("SPOONDRIVE_BROWSER_FLAGS")+" --enable-unsafe-extension-debugging")
	w, err := Open(t.Context(), b, os.Getenv("SPOONDRIVE_TEST_PROFILES"), "about:blank", false)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	load := func(dir string) string {
		var has struct {
			ID string `json:"id"`
		}
		if err := w.ask(within(t), "Extensions.loadUnpacked", map[string]any{"path": dir}, &has); err != nil {
			t.Fatal(err)
		}
		return "chrome-extension://" + has.ID + "/"
	}
	ours := load(is.Folder)
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		// It says hello when it is ready.
		if out, _ := exec.Command(program, "extension", "--json").Output(); !bytes.Contains(out, []byte(`"browsers": []`)) {
			break
		}
	}
	worker := func(of string) string {
		session := w.talk(t, func(p page) bool { return p.Type == "service_worker" && strings.HasPrefix(p.URL, of) })
		// It is there a moment before it can do anything.
		for range 100 {
			if is, err := w.says(within(t), session, `typeof chrome?.tabs`); err == nil && is == "object" {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		return session
	}
	popup := func(p page) bool { return strings.HasPrefix(p.URL, ours+"popup.html") }
	// says waits until the window of the button has a text, and returns all that it says.
	says := func(want string) (text string) {
		session := w.talk(t, popup)
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end) && !strings.Contains(text, want); time.Sleep(50 * time.Millisecond) {
			if text, err = w.says(within(t), session, `document.body?.innerText ?? ""`); err != nil {
				break
			}
		}
		_, _ = w.says(within(t), session, `window.close()`)
		return text
	}
	gone := func() {
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			if len(windows(w.targets(t), popup)) == 0 {
				return
			}
		}
		t.Error("the window of the button stays")
	}
	choose := func(to string) {
		data, _ := json.Marshal(map[string]string{"linkUrl": to, "menuItemId": "link"})
		if _, err := w.says(within(t), worker(ours), `chrome.contextMenus.onClicked.dispatch(`+string(data)+`)`); err != nil {
			t.Fatal(err)
		}
	}
	// shown is how often the file manager was to show something. A script stands for it, and writes a line each time.
	shown := func() int {
		said, _ := os.ReadFile(os.Getenv("SPOONDRIVE_TEST_SHOWN"))
		return bytes.Count(said, []byte("\n"))
	}
	sofar := shown()
	choose(link)
	if text := says("Opened"); !strings.Contains(text, "Opened") {
		t.Fatalf("it says %q", text)
	}
	gone()
	// The worker has had it opened by the time the window asks, and the window does not have it opened again.
	if n := shown() - sofar; n != 1 {
		t.Errorf("one link is opened %d times", n)
	}

	// The browser shows no window of the button, and says nothing of it. The folder opens without one.
	if _, err := w.says(within(t), worker(ours), `globalThis.was = chrome.action.openPopup, chrome.action.openPopup = () => new Promise(() => {}), ""`); err != nil {
		t.Fatal(err)
	}
	sofar = shown()
	choose(link)
	for end := time.Now().Add(4 * time.Second); shown() == sofar; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the folder waits for the window of the button")
		}
	}
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		if len(windows(w.targets(t), popup)) > 0 {
			t.Fatal("there is a window, and it has nothing to say")
		}
		// The next press on the button is for another page, and does not get this link.
		if is, err := w.says(within(t), worker(ours), `String(begun ?? link)`); err != nil || is == "null" {
			break
		} else if time.Now().After(end) {
			t.Fatalf("it is still %s", is)
		}
	}
	// A library that is not on needs a press, so then another window comes.
	began := time.Now()
	choose(link[:strings.Index(link, "/sites/")] + "/sites/design/Shared%20Documents/Logo.svg?csf=1&web=1")
	if text := says("Turn it on"); !strings.Contains(text, "Turn it on") || time.Since(began) < 4*time.Second {
		t.Errorf("without the window of the button, it says %q after %v", text, time.Since(began))
	}
	gone()
	// A browser that has no place for the window of the button says so, and then nobody waits for it.
	if _, err := w.says(within(t), worker(ours), `chrome.action.openPopup = async () => { throw new Error("no place"); }, ""`); err != nil {
		t.Fatal(err)
	}
	began = time.Now()
	choose(link[:strings.Index(link, "/sites/")] + "/sites/design/Shared%20Documents/Logo.svg?csf=1&web=1")
	if text := says("Turn it on"); !strings.Contains(text, "Turn it on") || time.Since(began) > 4*time.Second {
		t.Errorf("without a place for the window of the button, it says %q after %v", text, time.Since(began))
	}
	gone()
	// That of the button was late and has the link already, so this one goes by itself.
	if _, err := w.says(within(t), worker(ours), `chrome.action.openPopup = was, chrome.windows.create({ url: "popup.html?apart", type: "popup" }).then(() => "")`); err != nil {
		t.Fatal(err)
	}
	gone()

	// It closes as soon as it has the link, as when the file manager comes in front of it. The folder opens all the same, and the next press is a new one.
	if _, err := w.says(within(t), worker(ours), `chrome.action.openPopup = async () => { link = null; }, ""`); err != nil {
		t.Fatal(err)
	}
	choose(link)
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		if is, err := w.says(within(t), worker(ours), `String(begun)`); err != nil || is == "null" {
			break
		} else if time.Now().After(end) {
			t.Fatalf("it is still %s", is)
		}
	}
	// With a question, somebody has to hear it, so another window comes and has the link once more.
	choose(link[:strings.Index(link, "/sites/")] + "/sites/design/Shared%20Documents/Logo.svg?csf=1&web=1")
	if text := says("Turn it on"); !strings.Contains(text, "Turn it on") {
		t.Errorf("after a window that closed with the link, it says %q", text)
	}
	gone()
	if _, err := w.says(within(t), worker(ours), `chrome.action.openPopup = was, ""`); err != nil {
		t.Fatal(err)
	}

	// An extension that is allowed nothing opens the page of the window, with a link of its own.
	other := t.TempDir()
	for name, text := range map[string]string{"manifest.json": `{"manifest_version": 3, "name": "Other", "version": "1", "background": {"service_worker": "w.js"}}`, "w.js": ""} {
		if err := os.WriteFile(filepath.Join(other, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	theirs := worker(load(other))
	for _, query := range []string{"?link=", "?apart&link="} {
		data, _ := json.Marshal(ours + "popup.html" + query + strings.NewReplacer("%", "%25", "&", "%26", "?", "%3F").Replace(link))
		if _, err := w.says(within(t), theirs, `chrome.tabs.create({ url: `+string(data)+`, active: false }).then(() => "")`); err != nil {
			t.Fatal(err)
		}
		if text := says("not on SharePoint"); !strings.Contains(text, "not on SharePoint") {
			t.Errorf("without a press, for another extension, it says %q", text)
		}
		gone()
	}

	// The worker ends while the program is at work.
	named := ""
	all, _ := filepath.Glob(filepath.Join(os.Getenv("SPOONDRIVE_TEST_PROFILES"), filepath.Base(b.Path), "NativeMessagingHosts", "io.github.kanggu12.spoondrive.json"))
	for _, at := range all {
		named = at
	}
	good, err := os.ReadFile(named)
	if err != nil {
		t.Fatal(err)
	}
	slow := filepath.Join(t.TempDir(), "slow")
	var introduction map[string]any
	if err := json.Unmarshal(good, &introduction); err != nil {
		t.Fatal(err)
	}
	introduction["path"] = slow
	data, _ := json.Marshal(introduction)
	if err := os.WriteFile(slow, []byte("#!/bin/sh\nexec sleep 20\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(named, data, 0o600); err != nil {
		t.Fatal(err)
	}
	choose(link)
	session := w.talk(t, popup)
	time.Sleep(time.Second)
	for _, p := range w.targets(t) {
		if p.Type == "service_worker" && strings.HasPrefix(p.URL, ours) {
			if err := w.ask(within(t), "Target.closeTarget", map[string]any{"targetId": p.ID}, nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	_ = w.askPage(within(t), session, "ServiceWorker.enable", nil, nil)
	_ = w.askPage(within(t), session, "ServiceWorker.stopAllWorkers", nil, nil)
	if text := says("did not wait"); !strings.Contains(text, "did not wait") {
		t.Errorf("after the worker has ended it says %q", text)
	}
	gone()
	if err := os.WriteFile(named, good, 0o600); err != nil {
		t.Fatal(err)
	}
	// It comes back when a window asks it for something. On a page that is not on SharePoint that is the folder of all libraries, without an address.
	if err := w.ask(within(t), "Target.createTarget", map[string]any{"url": ours + "popup.html"}, nil); err != nil {
		t.Fatal(err)
	}
	session = w.talk(t, popup)
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if is, err := w.says(within(t), session, `(() => { const is = document.querySelector("h1")?.textContent ?? ""; document.querySelector("button")?.click(); return is; })()`); err == nil && is == "This page is not on SharePoint" {
			break
		} else if time.Now().After(end) {
			t.Fatalf("with a new worker it says %q %v", is, err)
		}
	}
	if text := says("Opened"); !strings.Contains(text, "Opened") {
		t.Errorf("after a press on \"Open the folder\" it says %q", text)
	}
	gone()

	// An update puts a new window on the disk, and the browser still has the worker of before. The press does what it should, and then that one goes.
	file := filepath.Join(is.Folder, "popup.js")
	data, err = os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	later := regexp.MustCompile(`const version = "[^"]*"`).ReplaceAll(data, []byte(`const version = "99.0.0"`))
	if err := os.WriteFile(file, later, 0o600); err != nil || bytes.Equal(later, data) {
		t.Fatalf("there is no version in popup.js: %v", err)
	}
	defer os.WriteFile(file, data, 0o600)
	mine := func(p page) bool { return p.Type == "service_worker" && strings.HasPrefix(p.URL, ours) }
	choose(link)
	before := ""
	for _, p := range windows(w.targets(t), mine) {
		before = p.ID
	}
	if text := says("Opened"); !strings.Contains(text, "Opened") {
		t.Errorf("after an update it says %q", text)
	}
	for end := time.Now().Add(15 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		if now := windows(w.targets(t), mine); before != "" && !slices.ContainsFunc(now, func(p page) bool { return p.ID == before }) {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("the worker from before the update stays: %q", before)
		}
	}
}

// windows are those of all pages that a test looks for.
func windows(all []page, which func(page) bool) (found []page) {
	for _, p := range all {
		if which(p) {
			found = append(found, p)
		}
	}
	return found
}

//go:build !windows

package commands

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kanggu12/spoondrive/internal/extension"
	"github.com/kanggu12/spoondrive/internal/fakepoint"
)

// presses is a browser in which somebody presses the button: it starts the program that is named in its folder, and hands it a message.
func (p *person) presses(browser, origin, wish string) (is extension.Answer, err error) {
	p.Helper()
	var named struct{ Path string }
	data, err := os.ReadFile(browser + "/NativeMessagingHosts/io.github.kanggu12.spoondrive.json")
	if err != nil {
		return is, err
	}
	if err := json.Unmarshal(data, &named); err != nil {
		p.Fatal(err)
	}
	c := p.command()
	c.Path, c.Args = named.Path, []string{named.Path, origin}
	c.Env = append(c.Env, "DISPLAY=:9", "PATH="+p.home+"/bin:"+os.Getenv("PATH"))
	c.Stdin = io.MultiReader(bytes.NewReader(binary.NativeEndian.AppendUint32(nil, uint32(len(wish)))), strings.NewReader(wish))
	var said, wrong bytes.Buffer
	c.Stdout, c.Stderr = &said, &wrong
	if err := c.Run(); err != nil {
		return is, err
	}
	// Nothing else may come out there: the browser would take it for the length of the next message.
	if out := said.Bytes(); len(out) < 4 || int(binary.NativeEndian.Uint32(out)) != len(out)-4 || json.Unmarshal(out[4:], &is) != nil {
		p.Errorf("the browser gets %q, and %q is on the other output", out, wrong.String())
	}
	return is, nil
}

// button makes a browser that knows the program, and returns what presses the button there.
func (p *person) button() func(do, address, chosen string) extension.Answer {
	p.Helper()
	p.viewer()
	p.more = append(p.more, "DISPLAY=:9")
	browser := p.home + "/.config/google-chrome"
	if err := os.MkdirAll(browser, 0o700); err != nil {
		p.Fatal(err)
	}
	p.want(0, "", "extension", "--json")
	return func(do, address, chosen string) extension.Answer {
		p.Helper()
		data, _ := json.Marshal(extension.Wish{Do: do, Address: address, For: chosen})
		a, err := p.presses(browser, extension.Origin, string(data))
		if err != nil {
			p.Errorf("%s %s: %v", do, address, err)
		}
		return a
	}
}

// TestTheButtonTurnsOnWhatItSays has a site that the list does not have, with a name that is a part of that of another one which the list has.
func TestTheButtonTurnsOnWhatItSays(t *testing.T) {
	p := newPerson(t)
	p.fake.Library("/sites/internal", "Internal Audit", "/sites/internal/Shared Documents", "Documents")
	p.fake.Put("/sites/internal/Shared Documents/Other.txt", fakepoint.File{Data: []byte("x"), Modified: time.Now()})
	p.signIn()
	p.want(0, "Internal Audit/Documents", "ls", "--refresh")
	p.fake.Library("/sites/audit", "Audit", "/sites/audit/Shared Documents", "Documents")
	p.fake.Library("/sites/audit", "Audit", "/sites/audit/Plans", "Plans")
	press, site := p.button(), p.host+"/sites/audit"
	a := press("on", site, "")
	if len(a.Choices) != 2 || a.Choices[0].Label != "Audit/Documents" || a.Choices[1].Label != "Audit/Plans" {
		t.Fatalf("%+v", a)
	}
	for _, c := range a.Choices {
		if a := press(c.Do, site, c.For); !a.OK {
			t.Errorf("%s: %+v", c.Label, a)
		}
	}
	on := p.status().Libraries
	if len(on) != 2 || on[0].Name != "Audit/Documents" || on[1].Name != "Audit/Plans" {
		t.Errorf("on are %+v", on)
	}
}

// TestTheButtonOnAPageOfASite has pages that are in no library: a list, and the settings. What was turned on for them opens.
func TestTheButtonOnAPageOfASite(t *testing.T) {
	p := newPerson(t)
	p.signIn()
	press := p.button()
	for at, want := range map[string]string{
		p.host + "/sites/finance/Lists/Tasks/AllItems.aspx":   "~/SharePoint/Finance/Documents",
		p.host + "/sites/seoul/_layouts/15/settings.aspx?x=1": "~/SharePoint/서울 사무소/문서",
	} {
		a := press("open", at, "")
		for range 2 {
			if len(a.Choices) > 0 {
				a = press(a.Choices[0].Do, at, a.Choices[0].For)
			}
		}
		if !a.OK || a.Text != want {
			t.Errorf("%s: %+v", at, a)
		}
	}
}

// wish is a message of the button.
func wish(do, address string) string {
	data, _ := json.Marshal(extension.Wish{Do: do, Address: address})
	return string(data)
}

// TestTheButton goes from a browser that knows nothing to a folder that opens with a press, and back.
func TestTheButton(t *testing.T) {
	p := newPerson(t)
	p.viewer()
	p.more = append(p.more, "DISPLAY=:9")
	p.signIn()
	p.want(1, "no Chrome, Edge or Chromium has been used", "extension")
	browser := p.home + "/.config/google-chrome"
	if err := os.MkdirAll(browser, 0o700); err != nil {
		t.Fatal(err)
	}
	said := p.want(0, "Load unpacked", "extension")
	if !strings.Contains(said, "chrome://extensions") {
		t.Errorf("%s", said)
	}
	var is struct {
		On       bool
		Folder   string
		Browsers []string
	}
	asks := func() {
		t.Helper()
		if err := json.Unmarshal([]byte(p.want(0, "", "extension", "--json")), &is); err != nil {
			t.Fatal(err)
		}
	}
	if asks(); !is.On || len(is.Browsers) != 0 {
		t.Errorf("%+v", is)
	}
	if _, err := os.Stat(filepath.Join(is.Folder, "manifest.json")); err != nil {
		t.Error(err)
	}

	press := func(w string) extension.Answer {
		t.Helper()
		a, err := p.presses(browser, extension.Origin, w)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	if a := press(`{"do":"hello","browser":"Google Chrome"}`); !a.OK {
		t.Errorf("%+v", a)
	}
	press(`{"do":"hello","browser":"Google Chrome"}`)
	if asks(); len(is.Browsers) != 1 || is.Browsers[0] != "Google Chrome" {
		t.Errorf("%q", is.Browsers)
	}
	p.want(0, "has the button already", "extension")

	page := p.host + "/sites/finance/Shared%20Documents/Forms/AllItems.aspx?id=%2Fsites%2Ffinance%2FShared%20Documents%2FQuarter%203"
	a := press(wish("open", page))
	if a.OK || len(a.Choices) != 1 || a.Choices[0].Do != "on" {
		t.Errorf("a library that is not on: %+v", a)
	}
	if a = press(wish("on", page)); !a.OK || !strings.HasSuffix(a.Text, "Finance/Documents/Quarter 3") {
		t.Errorf("turned on: %+v", a)
	}
	if at, _ := os.ReadFile(p.home + "/opened"); !strings.HasSuffix(string(at), "/SharePoint/Finance/Documents/Quarter 3") {
		t.Errorf("the file manager shows %q", at)
	}
	// What no button sends, and what nobody else may ask for.
	for _, w := range []string{wish("", page), wish("reset", page), wish("--yes", page), wish("open", "--help"), wish("on", "--all")} {
		if a := press(w); a.OK {
			t.Errorf("%s: %+v", w, a)
		}
	}
	for _, origin := range []string{"chrome-extension://aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/", extension.Origin + "x"} {
		if _, err := p.presses(browser, origin, wish("open", page)); err == nil {
			t.Errorf("%s has an answer", origin)
		}
	}

	// A new version brings its own files when the drive starts.
	manifest := filepath.Join(is.Folder, "manifest.json")
	if err := os.WriteFile(manifest, []byte(`{"version": "0.0.1"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	p.want(0, "", "down")
	p.want(0, "", "up")
	if data, err := os.ReadFile(manifest); err != nil || !bytes.Contains(data, []byte("nativeMessaging")) {
		t.Errorf("after a start: %s %v", data, err)
	}

	p.want(0, "is taken away", "extension", "off")
	if _, err := p.presses(browser, extension.Origin, wish("open", page)); !os.IsNotExist(err) {
		t.Errorf("after it was taken away: %v", err)
	}
	if _, err := os.Stat(is.Folder); !os.IsNotExist(err) {
		t.Errorf("its folder: %v", err)
	}
	p.want(0, "No browser has the button", "extension", "off")
	p.want(0, "", "down")
	p.want(0, "", "up")
	if _, err := os.Stat(is.Folder); !os.IsNotExist(err) {
		t.Errorf("it came back with a start: %v", err)
	}
	p.want(2, "extension takes on or off", "extension", "now")

	// It goes with everything else, and somebody who is asked about that reads it.
	asks()
	x := p.terminal(program + " reset")
	x.sees("takes the button away from the browsers")
	x.sees("Reset? [y/N] ")
	x.types("\n")
	x.sees("nothing was changed")
	p.want(0, "", "reset", "--yes")
	if _, err := p.presses(browser, extension.Origin, wish("open", page)); !os.IsNotExist(err) {
		t.Errorf("after reset: %v", err)
	}
	if out, _ := exec.Command("find", p.home, "-name", "*xtension*").Output(); len(out) > 0 {
		t.Errorf("reset leaves %s", out)
	}
}

// TestNobodyReadsTheLink looks at the words of all programs while the button opens a link that somebody has shared. Others on the same computer can read
// those, and such a link opens for whoever has it.
func TestNobodyReadsTheLink(t *testing.T) {
	p := newPerson(t)
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	press, looked := p.button(), false
	way := func(w http.ResponseWriter, r *http.Request) bool {
		if !strings.Contains(r.URL.Path, "EhT0c") {
			return false
		}
		all, _ := filepath.Glob("/proc/[0-9]*/cmdline")
		for _, at := range all {
			said, _ := os.ReadFile(at)
			looked = looked || bytes.Contains(said, []byte("__button"))
			if bytes.Contains(said, []byte("EhT0c")) {
				t.Errorf("it is in %q", said)
			}
		}
		http.Redirect(w, r, p.host+"/sites/finance/Shared Documents/Forms/AllItems.aspx?id=/sites/finance/Shared Documents/Quarter 3", http.StatusFound)
		return true
	}
	p.way.Store(&way)
	if a := press("open", p.host+"/:f:/s/finance/EhT0c?e=abc", ""); !a.OK || !strings.HasSuffix(a.Text, "Quarter 3") {
		t.Errorf("%+v", a)
	}
	if !looked {
		t.Error("nobody looked while the button was at work")
	}
}

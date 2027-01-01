//go:build !windows

package commands

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// TestLogoutWhileItIsDown signs out after the drive has stopped. The names of the files that programs had open go too: they are no business of whoever
// signs in next.
func TestLogoutWhileItIsDown(t *testing.T) {
	p := newPerson(t)
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	p.want(0, "", "write", "on", "Finance/Documents/Quarter 3")
	if _, err := os.ReadFile(p.file("Finance/Documents/Notes.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.file("Finance/Documents/Quarter 3/Secret plan.txt"), []byte("the merger"), 0o600); err != nil {
		t.Fatal(err)
	}
	p.want(0, "", "send")
	p.want(0, "", "down")
	p.want(0, "Signed out", "logout")
	if all, _ := filepath.Glob(p.home + "/.cache/spoondrive/copies/*/*"); len(all) != 0 {
		data, _ := os.ReadFile(all[0])
		t.Errorf("%q, and the first has %q", all, data)
	}
}

// TestOnlyTheOwnerReadsIt uses the program in a shell that makes files for everybody, and looks at what others could read then. The sign-in is in one file.
func TestOnlyTheOwnerReadsIt(t *testing.T) {
	p := newPerson(t)
	value := p.fake.SignIn()
	_ = os.WriteFile(p.home+"/loose", []byte("#!/bin/sh\numask 000\nexec \"$@\"\n"), 0o755)
	said := ""
	loose := func(in string, args ...string) {
		t.Helper()
		c := p.command(args...)
		c.Path, c.Args = p.home+"/loose", append([]string{"loose", c.Path}, args...)
		c.Stdin = strings.NewReader(in)
		out, err := c.CombinedOutput()
		if said += string(out); err != nil {
			t.Errorf("%q: %v %s", args, err, out)
		}
	}
	loose("Cookie: FedAuth="+value+"\n", "login", p.host, "--stdin")
	loose("", "on", "finance/doc")
	loose("", "write", "on", "Finance/Documents/Quarter 3")
	loose("", "offline", "on", "Finance/Documents/Quarter 3")
	if err := os.WriteFile(p.file("Finance/Documents/Quarter 3/Mine.txt"), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, words := range []string{"send", "find notes", "read Finance/Documents/Notes.txt", "status --json", "log --all", "doctor --json"} {
		loose("", strings.Fields(words)...)
	}
	if strings.Contains(said, value) {
		t.Error("the sign-in is in what a command says")
	}
	_ = filepath.WalkDir(p.home, func(at string, d fs.DirEntry, err error) error {
		if err != nil || at == p.home || at == p.home+"/loose" {
			return nil
		}
		if at == p.home+"/SharePoint" {
			return fs.SkipDir
		}
		i, err := d.Info()
		if err != nil {
			return nil
		}
		if d.Type().IsRegular() {
			if data, _ := os.ReadFile(at); bytes.Contains(data, []byte(value)) && filepath.Base(at) != "sessions.json" {
				t.Errorf("the sign-in is in %s", at)
			}
		}
		if i.Mode().Perm()&0o077 == 0 {
			return nil
		}
		// In a closed folder nobody comes to it.
		for dir := filepath.Dir(at); len(dir) > len(p.home); dir = filepath.Dir(dir) {
			if above, err := os.Lstat(dir); err == nil && above.Mode().Perm()&0o077 == 0 {
				return nil
			}
		}
		t.Errorf("others can look at %s %s", i.Mode(), at)
		return nil
	})
	loose("", "down", "--now")
}

// TestNobodyElseGetsTheSignIn has the server send the program to another one, and opens links that look like those of SharePoint. The other one never hears of it.
func TestNobodyElseGetsTheSignIn(t *testing.T) {
	p := newPerson(t)
	var mu sync.Mutex
	var came []string
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		came = append(came, r.Method+" "+r.URL.String()+" "+r.Header.Get("Cookie"))
	}))
	t.Cleanup(other.Close)
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	p.want(0, "", "write", "on", "Finance/Documents/Quarter 3")
	open := p.viewer()
	try := func(what string, way func(w http.ResponseWriter, r *http.Request) bool, do func()) {
		t.Helper()
		p.way.Store(&way)
		do()
		p.way.Store(nil)
		mu.Lock()
		defer mu.Unlock()
		if len(came) > 0 {
			t.Errorf("%s: the other server got %q", what, came)
		}
		came = nil
	}
	leads := func(begins string) func(w http.ResponseWriter, r *http.Request) bool {
		return func(w http.ResponseWriter, r *http.Request) bool {
			if !strings.HasPrefix(r.URL.Path, begins) {
				return false
			}
			http.Redirect(w, r, other.URL+"/sites/finance/Shared Documents/x?a=1", http.StatusTemporaryRedirect)
			return true
		}
	}
	says := func(site string) func(w http.ResponseWriter, r *http.Request) bool {
		return func(w http.ResponseWriter, r *http.Request) bool {
			if !strings.Contains(r.URL.Path, "GetWebUrlFromPageUrl") {
				return false
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"value": site})
			return true
		}
	}
	shared, plain, own := p.host+"/:w:/s/finance/EhT0c?e=abc", strings.TrimPrefix(other.URL, "http://"), strings.TrimPrefix(p.host, "http://")
	try("open a link", leads("/:"), func() { open(shared) })
	try("turn on a link", leads("/:"), func() { p.run("on", shared) })
	try("the list", leads("/"), func() { p.run("ls", "--refresh") })
	try("read a file", leads("/sites/finance/Shared Documents/"), func() { _, _ = os.ReadFile(p.file("Finance/Documents/Budget.xlsx")) })
	try("the address of a site", says(other.URL+"/sites/finance"), func() { p.run("on", p.host+"/sites/design/Assets") })
	try("the address of a site with a name in front", says(p.host+"/@"+plain), func() { p.run("on", p.host+"/sites/seoul/x") })
	for _, at := range []string{
		other.URL + "/:w:/s/finance/EhT0c", "http://" + own + "@" + plain + "/:w:/s/finance/x", p.host + "//" + plain + "/:w:/s/x",
		p.host + "\\@" + plain + "/:w:/s/x", "https://eur01.safelinks.protection.outlook.com/?url=http%3A%2F%2F" + plain + "%2F%3Aw%3A%2Fs%2Fx",
	} {
		try(at, func(http.ResponseWriter, *http.Request) bool { return false }, func() { open(at) })
	}
	// Last, because what is saved is sent again and again.
	try("save a file", func(w http.ResponseWriter, r *http.Request) bool {
		return r.Method != http.MethodGet && r.Method != "PROPFIND" && leads("/")(w, r)
	}, func() {
		_ = os.WriteFile(p.file("Finance/Documents/Quarter 3/New.txt"), []byte("new"), 0o600)
		p.run("send", "--wait", "3")
	})
}

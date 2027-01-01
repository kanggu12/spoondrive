//go:build !windows

package commands

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/kanggu12/spoondrive/internal/fakepoint"
)

// viewer is a desk whose file manager only writes down what it is told. It returns how somebody opens something there: what the command said, the
// address of the file that was picked, the folder that was opened, and what it ended with.
func (p *person) viewer() func(words ...string) (said, file, folder string, code int) {
	p.Helper()
	bin, picked, opened := p.home+"/bin", p.home+"/picked", p.home+"/opened"
	_ = os.MkdirAll(bin, 0o755)
	_ = os.WriteFile(bin+"/dbus-send", []byte("#!/bin/sh\nfor one; do case $one in array:string:*) printf '%s' \"${one#array:string:}\" > '"+picked+"';; esac; done\n"), 0o755)
	_ = os.WriteFile(bin+"/xdg-open", []byte("#!/bin/sh\nprintf '%s' \"$1\" > '"+opened+"'\n"), 0o755)
	return func(words ...string) (string, string, string, int) {
		os.Remove(picked)
		os.Remove(opened)
		run := p.command(append([]string{"open"}, words...)...)
		run.Env = append(run.Env, "DISPLAY=:9", "PATH="+bin+":"+os.Getenv("PATH"))
		out, _ := run.CombinedOutput()
		one, _ := os.ReadFile(picked)
		other, _ := os.ReadFile(opened)
		return string(out), string(one), string(other), run.ProcessState.ExitCode()
	}
}

// api asks the service itself.
func (p *person) api(at string, form url.Values) string {
	out, err := exec.Command("curl", "-sS", "--unix-socket", p.status().Socket, "http://localhost/api/"+at+"?"+form.Encode()).CombinedOutput()
	if err != nil {
		return string(out) + err.Error()
	}
	return string(out)
}

// TestLinksNeedASignIn opens what "Copy link" gives when the sign-in has ended. SharePoint answers with the page for a sign-in then, and that is not
// where the link leads.
func TestLinksNeedASignIn(t *testing.T) {
	p := newPerson(t)
	p.more = append(p.more, "DISPLAY=:9", "PATH="+p.desk()+":"+os.Getenv("PATH"))
	shared := p.host + "/:w:/s/finance/EhT0c?e=abc"
	p.ended("auto")
	p.want(0, "Opened", "open", shared)
	p.want(0, "", "renew", "off")
	p.fake.SignOut()
	p.want(3, "signed out", "open", shared)
}

// TestLinksThatWereTakenBack has SharePoint lead to its page that says no.
func TestLinksThatWereTakenBack(t *testing.T) {
	p := newPerson(t)
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	no := func(w http.ResponseWriter, r *http.Request) bool {
		if !strings.HasPrefix(r.URL.Path, "/:") {
			return false
		}
		http.Redirect(w, r, "/sites/finance/_layouts/15/AccessDenied.aspx?Source=x", http.StatusFound)
		return true
	}
	p.way.Store(&no)
	p.want(1, "the link leads to nothing that you can open", "open", p.host+"/:w:/s/finance/EhT0c?e=abc")
}

// TestLinksToAPage has a link to a page that somebody wrote in a site. SharePoint shows it to this person, and only its libraries can be opened here.
func TestLinksToAPage(t *testing.T) {
	p := newPerson(t)
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	to := func(w http.ResponseWriter, r *http.Request) bool {
		if !strings.HasPrefix(r.URL.Path, "/:") {
			return false
		}
		http.Redirect(w, r, "/sites/finance/SitePages/Home.aspx?e=abc", http.StatusFound)
		return true
	}
	p.way.Store(&to)
	if said, _, folder, code := p.viewer()(p.host + "/:u:/s/finance/EhT0c?e=abc"); code != 0 || !strings.HasPrefix(folder, p.file("Finance")) {
		t.Errorf("%s%q", said, folder)
	}
}

// TestLinksToWhatIsOn opens the first page of OneDrive, the pages of a site, a notebook, and a document that an old page shows.
func TestLinksToWhatIsOn(t *testing.T) {
	p := newPerson(t)
	const mine, book = "/personal/minji_contoso_com/Documents", "/sites/finance/Shared Documents/Team notebook"
	p.fake.Library("/personal/minji_contoso_com", "Minji Kim", mine, "Documents")
	p.fake.Put(mine+"/Mine.docx", fakepoint.File{Data: []byte("x"), Modified: time.Now()})
	p.fake.Put(book+"/Open Notebook.onetoc2", fakepoint.File{Data: []byte("x"), Modified: time.Now()})
	p.signIn()
	p.want(0, "is on", "on", "finance/doc", "finance/reports")
	own := p.host + "/personal/minji_contoso_com/_layouts/15/onedrive.aspx"
	p.want(0, "is on", "on", own)
	open, site := p.viewer(), p.host+"/sites/finance"
	for at, want := range map[string]string{
		own:                           "Minji Kim",
		own + "?view=1":               "Minji Kim",
		p.host + "/my":                "Minji Kim",
		site:                          p.file("Finance"),
		site + "/SitePages/Home.aspx": p.file("Finance"),
		p.host + "/:o:/r/sites/finance/_layouts/15/Doc.aspx?sourcedoc=%7B" + p.fake.ID(book) + "%7D&action=edit": p.file("Finance/Documents/Team notebook"),
		site + "/_layouts/15/WopiFrame.aspx?sourcedoc=/sites/finance/Shared%20Documents/Team%20notebook":         p.file("Finance/Documents/Team notebook"),
	} {
		if said, _, folder, code := open(at); code != 0 || !strings.Contains(folder, want) {
			t.Errorf("%s: %s%q, and not %s", at, said, folder, want)
		}
	}
}

// TestLinksToNothingHere has addresses about one document in a form that says nothing here, and a page of a site inside another one. The library that is on
// is not where they lead.
func TestLinksToNothingHere(t *testing.T) {
	p := newPerson(t)
	p.fake.Library("/sites/finance/audit", "Audit", "/sites/finance/audit/Shared Documents", "Documents")
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	open, site := p.viewer(), p.host+"/sites/finance"
	for _, at := range []string{
		site + "/_layouts/15/download.aspx?UniqueId=8e2e616120196933d9c2d2c597779734",
		site + "/_layouts/15/DocIdRedir.aspx?ID=FIN-1234-56",
		site + "/_layouts/15/guestaccess.aspx?docid=0123&authkey=abc",
		site + "/_layouts/15/Doc.aspx?docid=0123",
		site + "/_layouts/15/AccessDenied.aspx?Source=x",
		site + "/audit/SitePages/Home.aspx",
	} {
		if said, file, folder, code := open(at); code == 0 {
			t.Errorf("%s\n  %s  file %q, folder %q", at, said, file, folder)
		}
	}
}

// TestLinksToTheFirstSite has a document of the site at the top of a server, which has no /sites/ in its address.
func TestLinksToTheFirstSite(t *testing.T) {
	p := newPerson(t)
	p.fake.Library("/", "Contoso", "/Shared Documents", "Documents")
	p.fake.Put("/Shared Documents/Start.docx", fakepoint.File{Data: []byte("x"), Modified: time.Now()})
	p.signIn()
	p.want(0, "is on", "on", p.host+"/Shared%20Documents/Forms/AllItems.aspx")
	to := func(w http.ResponseWriter, r *http.Request) bool {
		if !strings.HasPrefix(r.URL.Path, "/:") {
			return false
		}
		http.Redirect(w, r, "/Shared%20Documents/Start.docx?d=abc&csf=1&web=1", http.StatusFound)
		return true
	}
	p.way.Store(&to)
	if said, file, _, code := p.viewer()(p.host + "/:w:/g/EhT0c?e=abc"); code != 0 || !strings.HasSuffix(file, "/Start.docx") {
		t.Errorf("%d %s %q", code, said, file)
	}
}

// TestLinksOfStrangers has links that somebody wrote who means no good. None of them is a command, asks for another page of the server, or ends anything.
func TestLinksOfStrangers(t *testing.T) {
	p := newPerson(t)
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	// What an answer says to try is for a shell.
	var said struct{ Try string }
	_ = json.Unmarshal([]byte(p.api("path", url.Values{"address": {p.host + "/sites/other/'; echo it ran; '"}})), &said)
	if out, _ := exec.Command("sh", "-c", "spoondrive() { :; }; "+said.Try).CombinedOutput(); said.Try == "" || strings.Contains(string(out), "it ran") {
		t.Errorf("%s\n%s", said.Try, out)
	}
	// A link with a code goes out as it is, with the sign-in.
	asked := make(chan string, 9)
	see := func(_ http.ResponseWriter, r *http.Request) bool {
		if strings.Contains(r.RequestURI, "SignOut") {
			asked <- r.RequestURI
		}
		return false
	}
	p.way.Store(&see)
	for _, up := range []string{"..", "%2e%2e", ".%2E"} {
		p.run("open", p.host+"/:w:/s/"+up+"/"+up+"/_layouts/15/SignOut.aspx")
	}
	select {
	case at := <-asked:
		t.Errorf("GET %s went out with the sign-in", at)
	default:
	}
	// Some letters take more room as small ones.
	p.run("open", p.host+"/sites/"+strings.Repeat("Ⱥ", 40)+"/_layouts/15/Doc.aspx?sourcedoc=%7B8E2E6161-2019-6933-D9C2-D2C597779734%7D")
	if log, _ := p.run("log"); strings.Contains(log, "an error in spoondrive itself") {
		t.Error(log)
	}
	p.want(2, "a name in front of the server", "open", "https://contoso.sharepoint.com@example.com/:w:/s/finance/EhT0c")
}

// TestLinksWithoutAScreen asks over SSH, where no file manager can open, and where the path is what helps.
func TestLinksWithoutAScreen(t *testing.T) {
	p := newPerson(t)
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	p.fake.Share("/sites/finance/Shared Documents/Notes.txt")
	shared := p.host + "/:t:/s/finance/EhT0c?e=abc"
	if out := p.want(0, "", "open", shared); out != p.file("Finance/Documents/Notes.txt")+"\n" {
		t.Errorf("%q", out)
	}
	var to struct {
		Folder, File string
		Opened       bool
	}
	if p.json(0, &to, "open", shared); to.Opened || to.File != p.file("Finance/Documents/Notes.txt") || to.Folder != p.file("Finance/Documents") {
		t.Errorf("%+v", to)
	}
}

// TestASilentFileManager has the one that should pick a file not answer. The folder opens in another way.
func TestASilentFileManager(t *testing.T) {
	p := newPerson(t)
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	open := p.viewer()
	// This is how long the command says to wait for an answer.
	if err := os.WriteFile(p.home+"/bin/dbus-send", []byte("#!/bin/sh\nfor one; do case $one in --reply-timeout=*) sleep $((${one#*=} / 1000));; esac; done\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if said, _, folder, code := open("Finance/Documents/Notes.txt"); folder != p.file("Finance/Documents") || code != 0 {
		t.Errorf("%s%q", said, folder)
	}
}

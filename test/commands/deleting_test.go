//go:build !windows

package commands

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

// can returns the folders that are open for changes, each with what can be done in it.
func (p *person) can() string {
	p.Helper()
	var open []struct {
		Path   string
		Delete *bool
	}
	out, _ := p.run("write", "--json")
	if err := json.Unmarshal([]byte(out), &open); err != nil {
		p.Fatalf("%v: %s", err, out)
	}
	var all []string
	for _, o := range open {
		if o.Delete == nil {
			p.Fatalf("it does not say whether something can be deleted in %s", o.Path)
		}
		what := "save"
		if *o.Delete {
			what = "delete"
		}
		all = append(all, o.Path+" "+what)
	}
	return strings.Join(all, "|")
}

// is makes sure of what can be done where.
func (p *person) is(what, want string) {
	p.Helper()
	if got := p.can(); got != want {
		p.Errorf("%s: %q, want %q", what, got, want)
	}
}

// settings changes the file with the settings, as another version or a person with an editor would.
func (p *person) settings(change func(map[string]any)) (all map[string]any) {
	p.Helper()
	name := p.home + "/.config/spoondrive/config.json"
	data, err := os.ReadFile(name)
	if err = errors.Join(err, json.Unmarshal(data, &all)); err != nil {
		p.Fatal(err)
	}
	if change != nil {
		change(all)
		if data, err = json.Marshal(all); err == nil {
			err = os.WriteFile(name, data, 0o600)
		}
		if err != nil {
			p.Fatal(err)
		}
	}
	return all
}

// post asks the socket of the drive, as a program does.
func (p *person) post(at string, form url.Values) (answer string, code int) {
	p.Helper()
	socket := p.status().Socket
	to := func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}
	c := http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{DialContext: to}}
	defer c.CloseIdleConnections()
	r, err := c.PostForm("http://spoondrive"+at, form)
	if err != nil {
		p.Fatal(err)
	}
	defer r.Body.Close()
	text, err := io.ReadAll(r.Body)
	if err != nil {
		p.Fatal(err)
	}
	return string(text), r.StatusCode
}

func TestWriteOnDelete(t *testing.T) {
	p := newPerson(t)
	p.fake.Folder(plans)
	p.fake.Folder(plans + "/2027")
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	const in, all, part = "~/SharePoint/Finance/Documents", "Finance/Documents/Plans", "Finance/Documents/Plans/2027"

	out := p.want(0, "", "write", "on", "--delete", all)
	want := "Programs can now save, rename, move and delete in " + in + "/Plans\n" +
		"What they delete goes to the recycle bin of SharePoint and stays there for 93 days:\n" +
		p.host + "/sites/finance/_layouts/15/RecycleBin.aspx\n"
	if out != want {
		t.Errorf("%s\nwant\n%s", out, want)
	}
	p.is("for deleting too", all+" delete")
	if st := p.status(); len(st.Libraries) != 1 || strings.Join(st.Libraries[0].Delete, "|") != all || strings.Join(st.Libraries[0].Write, "|") != all {
		t.Errorf("%+v", st.Libraries)
	}
	p.want(0, "Plans  save, rename, move, delete", "write")
	p.want(0, "Plans  also rename, move and delete", "status")

	// A part of it for saving only would look safe, and is not.
	out = p.want(1, part+" is in "+all+", where programs can delete too", "write", "on", part)
	if !strings.Contains(out, "Try: spoondrive write on "+all+"\n") {
		t.Errorf("%s", out)
	}
	p.is("after a refusal", all+" delete")

	// Saving only, and it says what is off now.
	out = p.want(0, "Programs can now save in "+in+"/Plans\n", "write", "on", all)
	if !strings.Contains(out, "Deleting is off now in "+all+"\n") {
		t.Errorf("%s", out)
	}
	p.is("for saving only", all+" save")
	if out := p.want(0, "can now save in", "write", "on", all); strings.Contains(out, "Deleting is off") {
		t.Errorf("nothing was on: %s", out)
	}

	// A part of it has a row of its own.
	p.want(0, "save, rename, move and delete in "+in+"/Plans/2027\n", "write", "on", part, "--delete")
	p.is("a part of it", all+" save|"+part+" delete")
	out = p.want(0, "PROGRAMS CAN", "write")
	if !strings.Contains(out, all+"       save\n") || !strings.Contains(out, part+"  save, rename, move, delete\n") {
		t.Errorf("%s", out)
	}
	p.want(0, "Deleting is off now in "+part+"\n", "write", "on", all)
	p.is("all of it for saving", all+" save")

	p.want(0, "", "write", "on", "--delete", "Finance/Documents")
	p.is("the whole library", "Finance/Documents delete")
	p.want(1, "is in Finance/Documents, where programs can delete too", "write", "on", all)

	// It goes with one command only.
	p.want(2, "--delete goes with write on", "write", "off", "--delete", all)
	p.want(2, "--delete goes with write on", "write", "off", "--delete")
	p.want(2, "--delete goes with write on", "write", "--delete")
	p.want(2, "needs a folder", "write", "on", "--delete")
	p.want(2, "is empty", "write", "on", "--delete", "")
	p.is("after words that make no sense", "Finance/Documents delete")
	p.want(0, "is for reading only again", "write", "off")
	p.is("closed", "")
}

func TestWriteOffInsideAnOpenFolder(t *testing.T) {
	p := newPerson(t)
	p.fake.Folder(plans)
	p.fake.Folder(plans + "/2027")
	p.fake.Folder(plans + "/2027 old")
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	const all, part = "Finance/Documents/Plans", "Finance/Documents/Plans/2027"
	p.want(0, "", "write", "on", all)
	p.want(0, "", "write", "on", "--delete", part)
	for _, name := range []string{part, strings.ToUpper(part), p.file(part), p.host + "/sites/finance/Shared%20Documents/Plans/2027"} {
		out := p.want(1, part+" is open because "+all+" is", "write", "off", name)
		if !strings.Contains(out, "Try: spoondrive write on "+part+"\n") {
			t.Errorf("%s: %s", name, out)
		}
	}
	p.is("after a refusal", all+" save|"+part+" delete")
	// What it says to try does what somebody wants there.
	p.want(0, "Deleting is off now in "+part+"\n", "write", "on", part)
	p.is("after what it says", all+" save")

	p.want(0, "", "write", "on", "--delete", part)
	// A part of a name that both have means the one above.
	p.want(0, all+" is for reading only again", "write", "off", "finance")
	p.is("closed", "")
}

func TestOtherLettersAreTheSameFolder(t *testing.T) {
	p := newPerson(t)
	p.fake.Folder(plans)
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	p.want(0, "", "write", "on", "Finance/Documents/Plans")
	p.want(0, "delete in ~/SharePoint/Finance/Documents/Plans\n", "write", "on", "--delete", "finance/DOCUMENTS/plans")
	p.is("one folder", "Finance/Documents/Plans delete")
	p.want(0, "Deleting is off now in Finance/Documents/Plans\n", "write", "on", "FINANCE/documents/PLANS")
	p.is("one folder", "Finance/Documents/Plans save")
}

// TestStepDownStays has somebody take away what the command line of the drive allows.
func TestStepDownStays(t *testing.T) {
	const its = "Finance/Documents/Plans"
	for name, down := range map[string]struct {
		with []string
		is   string
	}{
		"saving only": {[]string{"write", "on", its}, its + " save"},
		"closed":      {[]string{"write", "off", its}, ""},
		"all closed":  {[]string{"write", "off"}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPerson(t)
			p.fake.Folder(plans)
			p.want(2, "--delete needs --write", "run", "--delete", "finance/doc")
			file := p.secret()
			r, said, ends := p.begin(file, "--write", its, "--delete", "finance/doc")
			p.soon("its folder is open for deleting", func() bool { return p.can() == its+" delete" })
			p.stop(r, said, ends)
			// By itself it comes back as it was.
			r, said, ends = p.begin(file, "--write", its, "--delete", "finance/doc")
			p.soon("it is again", func() bool { return p.can() == its+" delete" })

			p.want(0, "", down.with...)
			p.is("a person took it away", down.is)
			p.stop(r, said, ends)
			// The folder is open again because the command line says so, and for saving only.
			r, said, ends = p.begin(file, "--write", its, "--delete", "finance/doc")
			p.soon("its folder is open", func() bool { return p.open() == its })
			p.soon("the log says why", func() bool { return strings.Contains(said.String(), "somebody took that away") })
			p.is("after a restart", its+" save")
			// A sign-out forgets which folders were open, and not that.
			p.want(0, "", "logout")
			p.signIn()
			p.soon("its folder is open after the sign-in", func() bool { return p.open() == its })
			p.is("after a sign-in", its+" save")

			p.want(0, "", "write", "on", "--delete", its)
			p.stop(r, said, ends)
			r, said, ends = p.begin(file, "--write", its, "--delete", "finance/doc")
			p.soon("a person gave it back", func() bool { return p.can() == its+" delete" })
			p.stop(r, said, ends)
		})
	}
}

// TestBrakeAndRestart starts the drive again after so much was deleted that it was stopped.
func TestBrakeAndRestart(t *testing.T) {
	p := newPerson(t)
	p.fake.Folder(plans)
	const its = "Finance/Documents/Plans"
	file := p.secret()
	r, said, ends := p.begin(file, "--write", its, "--delete", "finance/doc")
	p.soon("its folder is open for deleting", func() bool { return p.can() == its+" delete" })
	p.stop(r, said, ends)
	p.settings(func(all map[string]any) { all["braked"] = "2026-12-28T09:00:00Z" })
	// Also while it is down.
	p.want(0, "off, because too much was deleted at once", "status")

	r, said, ends = p.begin(file, "--write", its, "--delete", "finance/doc")
	p.soon("its folder is open", func() bool { return p.open() == its })
	p.soon("the log says why", func() bool { return strings.Contains(said.String(), "too much was deleted") })
	p.is("after a restart", its+" save")
	p.want(0, "Next: spoondrive write on --delete FOLDER", "status")
	if st := p.status(); st.Braked.IsZero() {
		t.Error("the status does not say so")
	}
	p.want(0, "", "logout")
	p.signIn()
	p.soon("its folder is open after the sign-in", func() bool { return p.open() == its })
	p.is("after a sign-in", its+" save")
	// An agent can start over with a tool, and the drive opens its folder again after that.
	p.want(0, "", "reset", "--yes", "--now")
	p.signIn()
	p.soon("its folder is open after starting over", func() bool { return p.open() == its })
	p.is("after starting over", its+" save")
	p.want(0, "", "write", "on", "--delete", its)
	p.is("a person says so", its+" delete")
	if all := p.settings(nil); all["braked"] != nil {
		t.Errorf("still %v", all["braked"])
	}
	p.stop(r, said, ends)
}

func TestNeverDelete(t *testing.T) {
	p := newPerson(t)
	p.fake.Folder(plans)
	const its = "Finance/Documents/Plans"
	p.want(2, "do not go together", "run", "--write", its, "--delete", "--never-delete", "finance/doc")
	file := p.secret()
	r, said, ends := p.begin(file, "--write", its, "--delete", "finance/doc")
	p.soon("its folder is open for deleting", func() bool { return p.can() == its+" delete" })
	p.stop(r, said, ends)

	// It counts for what was in the settings before it, with a folder on the command line and without.
	r, said, ends = p.begin(file, "--never-delete")
	p.soon("ready", p.ready)
	p.stop(r, said, ends)
	r, said, ends = p.begin(file, "--write", its, "--never-delete", "finance/doc")
	p.soon("its folder is open", func() bool { return p.open() == its })
	p.is("from the start", its+" save")
	if !p.status().NeverDelete {
		t.Error("the status does not say so")
	}
	const no = "deleting is off for good here: the drive was started with --never-delete"
	p.want(1, no, "write", "on", "--delete", its)
	if answer, code := p.post("/api/write", url.Values{"folder": {its}, "delete": {"true"}}); code != http.StatusUnprocessableEntity || !strings.Contains(answer, no) {
		t.Errorf("%d %s", code, answer)
	}
	p.is("after two refusals", its+" save")
	// Settings that somebody writes by hand count no more than a command.
	p.settings(func(all map[string]any) { all["delete"] = all["write"] })
	p.want(0, "", "on", "finance/doc")
	if st := p.status(); len(st.Libraries) != 1 || len(st.Libraries[0].Write) != 1 || len(st.Libraries[0].Delete) != 0 {
		t.Errorf("%+v", st.Libraries)
	}
	p.stop(r, said, ends)
}

// TestTakenAwayFromItsOwnFolder has a drive that is started with a folder for deleting. A person or the brake takes that away, and a person
// turns it on somewhere else. After a restart it is still off in the first one.
func TestTakenAwayFromItsOwnFolder(t *testing.T) {
	const its, others = "Finance/Documents/Plans", "Finance/Documents/Drafts"
	for name, brake := range map[string]bool{"by a person": false, "by the brake": true} {
		t.Run(name, func(t *testing.T) {
			p := newPerson(t)
			p.fake.Folder(plans)
			p.fake.Folder("/sites/finance/Shared Documents/Drafts")
			file := p.secret()
			start := func() (stop func()) {
				r, said, ends := p.begin(file, "--write", its, "--delete", "finance/doc")
				p.soon("its folder is open", func() bool { return strings.Contains(p.open(), its) })
				return func() { p.stop(r, said, ends) }
			}
			stop := start()
			p.is("at first", its+" delete")
			if brake {
				stop()
				p.settings(func(all map[string]any) { all["braked"] = "2026-12-28T09:00:00Z" })
				stop = start()
			} else {
				p.want(0, "Deleting is off now", "write", "on", its)
			}
			p.is("taken away", its+" save")
			p.want(0, "", "write", "on", "--delete", others)
			p.is("on somewhere else", others+" delete|"+its+" save")
			stop()
			stop = start()
			p.is("after a restart", its+" save")
			// Who turns it on there means it.
			p.want(0, "", "write", "on", "--delete", its)
			stop()
			stop = start()
			p.is("a person gave it back", its+" delete")
			stop()
		})
	}
}

// TestToolsLeaveDeletingAlone opens folders as programs do. Only a person turns deleting on, or a program that says so.
func TestToolsLeaveDeletingAlone(t *testing.T) {
	p := newPerson(t)
	p.fake.Folder(plans)
	p.fake.Folder(plans + "/2027")
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	const all, part = "Finance/Documents/Plans", "Finance/Documents/Plans/2027"
	c := p.connect()
	c.ask("initialize", object{"protocolVersion": "2025-06-18", "capabilities": object{}, "clientInfo": object{"name": "test", "version": "1"}})
	tool := func(folder string) {
		t.Helper()
		var open []object
		if c.call(&open, "open_for_changes", object{"folder": folder}) {
			t.Errorf("%s: %v", folder, open)
		}
	}
	tool(all)
	p.is("a tool opens a folder", all+" save")
	fault := object{}
	if !c.call(&fault, "open_for_changes", object{"folder": all, "delete": true}) || !strings.Contains(asText(fault), `no parameter`) {
		t.Errorf("%v", fault)
	}
	p.is("a tool that asks for more", all+" save")
	p.want(0, "", "write", "on", "--delete", part)
	tool(all)
	tool(part)
	p.is("a tool opens what is open", all+" save|"+part+" delete")

	post := func(want string, more url.Values) {
		t.Helper()
		answer, code := p.post("/api/write", more)
		if code != http.StatusOK {
			t.Errorf("%v: %d %s", more, code, answer)
		}
		p.is(more.Encode(), want)
	}
	post(all+" save|"+part+" delete", url.Values{"folder": {all}})
	post(all+" delete", url.Values{"folder": {all}, "delete": {"true"}})
	post(all+" delete", url.Values{"folder": {part}})
	post(all+" save", url.Values{"folder": {all}, "delete": {"false"}})
	if answer, code := p.post("/api/write", url.Values{"folder": {all}, "delete": {"perhaps"}}); code != http.StatusBadRequest || !strings.Contains(answer, "true or false") {
		t.Errorf("%d %s", code, answer)
	}
	if answer, code := p.post("/api/write", url.Values{"folder": {all}, "delete": {""}}); code != http.StatusBadRequest {
		t.Errorf("an empty one: %d %s", code, answer)
	}
	p.is("after requests that make no sense", all+" save")
}

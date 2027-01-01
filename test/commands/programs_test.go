//go:build !windows

package commands

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kanggu12/spoondrive/internal/fakepoint"
)

type object = map[string]any

// json runs a command for a program. The answer is alone on the output, and an error alone beside it.
func (p *person) json(code int, into any, args ...string) (fault struct {
	Error, Kind, Try string
	More             []string
}) {
	p.Helper()
	c := p.command(append(args, "--json")...)
	var out, errs bytes.Buffer
	c.Stdout, c.Stderr = &out, &errs
	_ = c.Run()
	if got := c.ProcessState.ExitCode(); got != code {
		p.Errorf("spoondrive %s ended with %d, want %d: %s%s", strings.Join(args, " "), got, code, &out, &errs)
	}
	if into == nil {
		if out.Len() > 0 {
			p.Errorf("spoondrive %s has an answer beside its error: %s", strings.Join(args, " "), &out)
		}
	} else if err := json.Unmarshal(out.Bytes(), into); err != nil {
		p.Errorf("spoondrive %s: %v: %s%s", strings.Join(args, " "), err, &out, &errs)
	}
	if errs.Len() > 0 {
		if err := json.Unmarshal(errs.Bytes(), &fault); err != nil || fault.Error == "" || fault.Kind == "" {
			p.Errorf("spoondrive %s: the error is no JSON: %s", strings.Join(args, " "), &errs)
		}
	}
	return fault
}

// TestAnswersForPrograms runs every command with --json.
func TestAnswersForPrograms(t *testing.T) {
	p := newPerson(t)
	if f := p.json(3, nil, "on", "finance/doc"); f.Kind != "sign-in" || f.Try != "spoondrive login" {
		t.Errorf("%+v", f)
	}
	in := p.command("login", p.host, "--stdin", "--json")
	in.Stdin = strings.NewReader("Cookie: FedAuth=" + p.fake.SignIn() + "\n")
	out, err := in.Output()
	who := object{}
	if json.Unmarshal(out, &who) != nil || err != nil || who["email"] != fakepoint.Email || who["host"] != p.host || who["libraries"].(float64) < 4 {
		t.Fatalf("%v: %s", err, out)
	}

	var libraries []struct {
		Name, Folder string
		On           bool
	}
	path := p.file("Finance/Documents")
	p.json(0, &libraries, "on", "finance/doc")
	if len(libraries) != 1 || libraries[0].Name != "Finance/Documents" || libraries[0].Folder != path {
		t.Errorf("%+v", libraries)
	}
	p.json(0, &libraries, "ls", "finance")
	if len(libraries) < 2 || !libraries[0].On || libraries[1].On {
		t.Errorf("%+v", libraries)
	}
	p.json(0, &libraries, "ls", "no such thing")
	if len(libraries) != 0 {
		t.Errorf("%+v", libraries)
	}
	if f := p.json(1, nil, "on", "doc"); f.Kind != "failed" || len(f.More) < 2 || !strings.HasPrefix(f.Try, "spoondrive on ") {
		t.Errorf("%+v", f)
	}
	for _, wrong := range [][]string{{"on", ""}, {"off", ""}, {"logout", ""}, {"ls", "--no-such"}, {"nonsense"}, {"cache", "size", "much"}, {"log", "-f"}, {"log", "-n", "x"}, {"login", "--print"}} {
		if f := p.json(2, nil, wrong...); f.Kind != "usage" {
			t.Errorf("%v: %+v", wrong, f)
		}
	}

	var one object
	p.json(0, &one, "status")
	if one["running"] != true || one["socket"] != p.home+"/run/spoondrive/socket" && one["socket"] != p.home+"/.local/state/spoondrive/socket" {
		t.Errorf("%v", one)
	}
	p.json(0, &one, "status", "--ready")
	p.json(0, &one, "folder")
	if one["folder"] != p.file("") {
		t.Errorf("%v", one)
	}
	p.json(0, &one, "folder", p.home+"/Elsewhere")
	if one["folder"] != p.home+"/Elsewhere" {
		t.Errorf("%v", one)
	}
	if _, err := os.ReadFile(p.home + "/Elsewhere/Finance/Documents/Notes.txt"); err != nil {
		t.Error(err)
	}
	// What was read goes to the disk after the program has got it.
	for late := time.Now().Add(20 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		if p.json(0, &one, "cache"); one["bytes"].(float64) > 0 {
			break
		}
		if time.Now().After(late) {
			t.Fatalf("%v", one)
		}
	}
	p.json(0, &one, "cache", "size", "1G")
	if one["limit"] != float64(1<<30) {
		t.Errorf("%v", one)
	}
	one = nil
	p.json(0, &one, "cache", "clear")
	if one["bytes"].(float64) == 0 || len(one) != 1 {
		t.Errorf("%v", one)
	}
	var lines []struct {
		At   time.Time
		Text string
	}
	p.json(0, &lines, "log", "-n", "2")
	if len(lines) != 2 || time.Since(lines[1].At) > time.Hour || lines[1].At.Location() != time.UTC || lines[1].Text == "" {
		t.Errorf("%+v", lines)
	}
	var checks []struct {
		Name string
		OK   bool
	}
	// There is no browser here, and none is needed.
	p.json(0, &checks, "doctor")
	if len(checks) < 6 {
		t.Errorf("%+v", checks)
	}
	one = nil
	p.json(0, &one, "down")
	if one["running"] != false {
		t.Errorf("%v", one)
	}
	p.json(1, &checks, "doctor")
	p.json(0, &one, "up")
	if one["running"] != true {
		t.Errorf("%v", one)
	}
	p.json(0, &libraries, "off", "finance/doc")
	if len(libraries) != 1 {
		t.Errorf("%+v", libraries)
	}
	p.json(0, &libraries, "off", "finance/doc")
	if len(libraries) != 0 {
		t.Errorf("off twice: %+v", libraries)
	}
	one = nil
	p.json(0, &one, "version")
	if one["version"] != "1.2.3" {
		t.Errorf("%v", one)
	}
	var help []object
	p.json(0, &help, "help")
	if len(help) < 15 {
		t.Errorf("%v", help)
	}
	one = nil
	p.json(0, &one, "logout")
	if hosts, _ := one["hosts"].([]any); len(hosts) != 1 || hosts[0] != p.host {
		t.Errorf("%v", one)
	}
}

// client is an MCP client.
type client struct {
	*person
	in   io.WriteCloser
	out  *bufio.Reader
	run  *exec.Cmd
	errs bytes.Buffer
	next int
}

func (p *person) connect(more ...string) *client {
	p.Helper()
	return p.start(p.command(append([]string{"mcp"}, more...)...))
}

func (p *person) start(run *exec.Cmd) *client {
	p.Helper()
	c := &client{person: p, run: run}
	in, err := c.run.StdinPipe()
	if err != nil {
		p.Fatal(err)
	}
	out, err := c.run.StdoutPipe()
	if err != nil {
		p.Fatal(err)
	}
	c.in, c.out, c.run.Stderr = in, bufio.NewReader(out), &c.errs
	if err := c.run.Start(); err != nil {
		p.Fatal(err)
	}
	p.Cleanup(func() { c.run.Process.Kill(); c.run.Wait() })
	return c
}

func (c *client) ask(method string, params object) object {
	c.Helper()
	c.next++
	text, _ := json.Marshal(object{"jsonrpc": "2.0", "id": c.next, "method": method, "params": params})
	if _, err := c.in.Write(append(text, '\n')); err != nil {
		c.Fatal(err)
	}
	line, err := c.out.ReadBytes('\n')
	answer := object{}
	if err != nil || json.Unmarshal(line, &answer) != nil || answer["id"] != float64(c.next) {
		c.Fatalf("%s: %v: %s %s", method, err, line, &c.errs)
	}
	result, _ := answer["result"].(object)
	if result == nil {
		c.Fatalf("%s: %s", method, line)
	}
	return result
}

// call uses a tool and returns what it says.
func (c *client) call(into any, tool string, arguments object) (failed bool) {
	c.Helper()
	result := c.ask("tools/call", object{"name": tool, "arguments": arguments})
	text := result["content"].([]any)[0].(object)["text"].(string)
	if strings.Contains(text, "FedAuth") || strings.Contains(text, "cookie") && tool != "check_computer" {
		c.Errorf("%s gives the sign-in away: %s", tool, text)
	}
	if err := json.Unmarshal([]byte(text), into); err != nil {
		c.Errorf("%s: %v: %s", tool, err, text)
	}
	return result["isError"] == true
}

// TestMCP does through an MCP client all that the commands do.
func TestMCP(t *testing.T) {
	p := newPerson(t)
	c := p.connect()
	hello := c.ask("initialize", object{"protocolVersion": "2025-06-18", "capabilities": object{}, "clientInfo": object{"name": "test", "version": "1"}})
	if hello["protocolVersion"] != "2025-06-18" || hello["serverInfo"].(object)["version"] != "1.2.3" || hello["instructions"] == "" {
		t.Errorf("%v", hello)
	}
	if _, err := c.in.Write([]byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n")); err != nil {
		t.Fatal(err)
	}
	tools := c.ask("tools/list", object{})["tools"].([]any)
	if len(tools) < 14 {
		t.Errorf("%d tools", len(tools))
	}

	// Errors name the tool that helps.
	fault := object{}
	if !c.call(&fault, "turn_on", object{"names": []string{"finance/doc"}}) || fault["kind"] != "sign-in" || fault["tool"] != "sign_in" {
		t.Errorf("%v", fault)
	}
	if fault = (object{}); !c.call(&fault, "sign_in", object{"address": p.host}) || !strings.Contains(fault["error"].(string), "no screen") {
		t.Errorf("%v", fault)
	}
	p.signIn()
	var list struct {
		Total int
		Rows  []object
		Next  object
	}
	if c.call(&list, "list_libraries", object{"words": "finance"}) || list.Total != len(list.Rows) || list.Total < 2 {
		t.Errorf("%+v", list)
	}
	// One name where a list goes is what many models write.
	var on []object
	if c.call(&on, "turn_on", object{"names": "finance/doc"}) || on[0]["folder"] != p.file("Finance/Documents") {
		t.Errorf("%v", on)
	}
	notes, err := os.ReadFile(p.file("Finance/Documents/Notes.txt"))
	if err != nil || len(notes) == 0 {
		t.Error(err)
	}
	status := object{}
	if c.call(&status, "get_status", nil) || status["running"] != true || !strings.Contains(asText(status), "Notes.txt") || strings.Contains(asText(status), `"parts"`) {
		t.Errorf("%v", status)
	}
	if fault = (object{}); !c.call(&fault, "turn_on", object{"names": []string{""}}) || fault["kind"] != "usage" {
		t.Errorf("%v", fault)
	}
	if fault = (object{}); !c.call(&fault, "turn_on", object{}) || fault["kind"] != "usage" {
		t.Errorf("%v", fault)
	}
	if fault = (object{}); !c.call(&fault, "sign_out", object{"address": ""}) || fault["kind"] != "usage" {
		t.Errorf("an empty address signs out: %v", fault)
	}
	// What a variable that nobody set becomes in JSON.
	if fault = (object{}); !c.call(&fault, "sign_out", object{"address": nil}) || fault["kind"] != "usage" {
		t.Errorf("null signs out: %v", fault)
	}
	// Two names are two names. Only a person at a shell forgets the quotes around one.
	if fault = (object{}); !c.call(&fault, "turn_on", object{"names": []string{"finance", "doc"}}) || !strings.Contains(fault["error"].(string), "match \"finance\"") {
		t.Errorf("%v", fault)
	}
	if fault = (object{}); !c.call(&fault, "limit_copies", object{"size": "NaNG"}) || fault["kind"] != "usage" {
		t.Errorf("%v", fault)
	}
	if fault = (object{}); !c.call(&fault, "set_folder", object{"path": "Elsewhere"}) || fault["kind"] != "usage" {
		t.Errorf("%v", fault)
	}
	one := object{}
	if c.call(&one, "set_folder", object{"path": "~/Elsewhere"}) || one["folder"] != p.home+"/Elsewhere" {
		t.Errorf("%v", one)
	}
	if one = (object{}); c.call(&one, "limit_copies", object{"size": "2G"}) || one["limit"] != float64(2<<30) {
		t.Errorf("%v", one)
	}
	if one = (object{}); c.call(&one, "clear_copies", nil) || one["bytes"].(float64) == 0 {
		t.Errorf("%v", one)
	}
	if c.call(&list, "get_log", object{"lines": "3"}) || list.Total != 3 {
		t.Errorf("%+v", list)
	}
	var checks []object
	if c.call(&checks, "check_computer", nil) || len(checks) < 6 {
		t.Errorf("%v", checks)
	}
	if fault = (object{}); !c.call(&fault, "open_folder", object{"name": "finance/doc"}) || !strings.Contains(fault["error"].(string), "no screen") {
		t.Errorf("%v", fault)
	}

	// A program that has a file open is named, and stays undisturbed until it is said otherwise.
	tail := exec.Command("tail", "-f", p.home+"/Elsewhere/Finance/Documents/Notes.txt")
	if err := tail.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { tail.Process.Kill(); tail.Wait() }()
	p.soon("tail has the file", func() bool { return strings.Contains(asText(p.status()), "tail") })
	if fault = (object{}); !c.call(&fault, "stop_drive", nil) || fault["tool"] != "stop_drive" || !strings.Contains(asText(fault["more"]), "tail") {
		t.Errorf("%v", fault)
	}
	if one = (object{}); c.call(&one, "stop_drive", object{"now": true}) || one["running"] != false {
		t.Errorf("%v", one)
	}
	p.soon("the service is gone", func() bool { return len(p.services()) == 0 })
	if one = (object{}); c.call(&one, "start_drive", nil) || one["running"] != true {
		t.Errorf("%v", one)
	}
	var off []object
	if c.call(&off, "turn_off", object{"names": []string{"finance/doc"}}) || len(off) != 1 {
		t.Errorf("%v", off)
	}
	if one = (object{}); c.call(&one, "sign_out", nil) || !strings.Contains(asText(one), p.host) {
		t.Errorf("%v", one)
	}
	// It ends with its input, and leaves the drive up.
	c.in.Close()
	if !ending(c.run)(10*time.Second) || c.errs.Len() > 0 || len(p.services()) != 1 {
		t.Errorf("it ended with %v and said %q", c.run.ProcessState, &c.errs)
	}
}

// TestMCPThatOnlyReads offers nothing that changes something.
func TestMCPThatOnlyReads(t *testing.T) {
	p := newPerson(t)
	c := p.connect("--read-only")
	var names []string
	for _, one := range c.ask("tools/list", object{})["tools"].([]any) {
		names = append(names, one.(object)["name"].(string))
		if one.(object)["annotations"].(object)["readOnlyHint"] != true {
			t.Errorf("%v", one)
		}
	}
	if want := []string{"get_status", "list_libraries", "find_files", "list_folder", "count_files", "search_text", "read_file", "get_log", "check_computer"}; !slices.Equal(names, want) {
		t.Errorf("%v, want %v", names, want)
	}
	if _, err := c.in.Write([]byte(`{"jsonrpc":"2.0","id":"x","method":"tools/call","params":{"name":"sign_out"}}` + "\n")); err != nil {
		t.Fatal(err)
	}
	if line, err := c.out.ReadString('\n'); err != nil || !strings.Contains(line, "Unknown tool") {
		t.Errorf("%v: %s", err, line)
	}
	c.next = 100
	// It names no tool that is not there.
	fault := object{}
	if !c.call(&fault, "list_libraries", nil) || fault["kind"] != "sign-in" || fault["tool"] != nil {
		t.Errorf("%v", fault)
	}
}

// TestAnotherServer has a library on a server that nobody is signed in to.
func TestAnotherServer(t *testing.T) {
	p, q := newPerson(t), newServer(t)
	p.signIn()
	fault := object{}
	if !p.connect().call(&fault, "turn_on", object{"names": []string{q.host + "/sites/finance/Shared%20Documents"}}) || fault["tool"] != "sign_in" ||
		!strings.HasSuffix(fault["try"].(string), strings.TrimPrefix(q.host, "http://")) {
		t.Errorf("the error does not say where to sign in: %v", fault)
	}
}

// TestAnOldListForPrograms has a list from before the server went away. That is said as JSON too.
func TestAnOldListForPrograms(t *testing.T) {
	p := newPerson(t)
	p.signIn()
	p.web.CloseClientConnections()
	p.web.Close()
	file := p.home + "/.local/state/spoondrive/libraries.json"
	data, err := os.ReadFile(file)
	all := object{}
	if err != nil || json.Unmarshal(data, &all) != nil {
		t.Fatalf("%v: %s", err, data)
	}
	all["at"] = time.Now().Add(-25 * time.Hour)
	if err := os.WriteFile(file, []byte(asText(all)), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"ls", "--json"}, {"on", "nosuch", "--json"}} {
		c := p.command(args...)
		var errs bytes.Buffer
		c.Stderr = &errs
		out, _ := c.Output()
		said := object{}
		if err := json.Unmarshal(errs.Bytes(), &said); err != nil || len(said["notes"].([]any)) != 1 || json.Valid(out) != (args[0] == "ls") {
			t.Errorf("%v: %v: %s, and %s", args, err, out, &errs)
		}
	}
	c := p.connect()
	content := c.ask("tools/call", object{"name": "list_libraries"})["content"].([]any)
	if len(content) != 2 || !strings.Contains(asText(content[1]), "This is the list from") {
		t.Errorf("%v", content)
	}
}

// TestAFileManagerThatStays runs for as long as its window is open, which is no reason to wait.
func TestAFileManagerThatStays(t *testing.T) {
	p := newPerson(t)
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	bin := p.home + "/bin"
	if err := errors.Join(os.Mkdir(bin, 0o755), os.WriteFile(bin+"/xdg-open", []byte("#!/bin/sh\nexec sleep 60\n"), 0o755)); err != nil {
		t.Fatal(err)
	}
	run := p.command("mcp")
	run.Env = append(run.Env, "DISPLAY=:9", "PATH="+bin+":"+os.Getenv("PATH"))
	c := p.start(run)
	one := object{}
	if c.call(&one, "open_folder", object{"name": "finance/doc"}) || one["folder"] != p.file("Finance/Documents") {
		t.Errorf("%v", one)
	}
	c.in.Close()
	if !ending(c.run)(5 * time.Second) {
		t.Error("it waits for the file manager")
	}
}

// TestOpenTakesThePathThatFindPrints opens a folder in a library, from a shell that is somewhere else.
func TestOpenTakesThePathThatFindPrints(t *testing.T) {
	p := newPerson(t)
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	bin := p.home + "/bin"
	if err := errors.Join(os.Mkdir(bin, 0o755), os.WriteFile(bin+"/xdg-open", []byte("#!/bin/sh\n"), 0o755)); err != nil {
		t.Fatal(err)
	}
	open := func(words ...string) string {
		run := p.command(append([]string{"open"}, words...)...)
		run.Env = append(run.Env, "DISPLAY=:9", "PATH="+bin+":"+os.Getenv("PATH"))
		out, _ := run.CombinedOutput()
		return string(out)
	}
	// Also while there is no drive that could say whether it is there.
	p.want(0, "", "down")
	for at, want := range map[string]string{
		"Finance/Documents/Quarter 3":         "Opened ~/SharePoint/Finance/Documents/Quarter 3\n",
		p.file("Finance/Documents/Quarter 3"): "Opened ~/SharePoint/Finance/Documents/Quarter 3\n",
		p.file("Finance"):                     "Opened ~/SharePoint/Finance\n",
		"Finance/Documents":                   "Opened ~/SharePoint/Finance/Documents\n",
		"Finance/Documents/Notes.txt":         "Opened the folder of ~/SharePoint/Finance/Documents/Notes.txt\n",
		"Finance/Documents/Nothing here":      "there is no folder Finance/Documents/Nothing here\nTry: spoondrive find \"Nothing here\"\n",
		"nothing":                             "no library is called \"nothing\"",
	} {
		if out := open(at); !strings.Contains(out, want) {
			t.Errorf("%s: %s", at, out)
		}
	}
}

// TestOpenTakesLinks opens what somebody has copied from a browser, or got from somebody. The file manager is a program that only writes down what it is told.
func TestOpenTakesLinks(t *testing.T) {
	p := newPerson(t)
	const docs = "/sites/finance/Shared Documents"
	p.fake.Put(docs+"/May/Plan, 100% done #2.docx", fakepoint.File{Data: []byte("x"), Modified: time.Now().Add(-time.Hour)})
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	bin, picked, opened := p.home+"/bin", p.home+"/picked", p.home+"/opened"
	manager := func(ends string) {
		err := errors.Join(os.MkdirAll(bin, 0o755),
			os.WriteFile(bin+"/dbus-send", []byte("#!/bin/sh\nfor one; do case $one in array:string:*) printf '%s' \"${one#array:string:}\" > '"+picked+"';; esac; done\nexit "+ends+"\n"), 0o755),
			os.WriteFile(bin+"/xdg-open", []byte("#!/bin/sh\nprintf '%s' \"$1\" > '"+opened+"'\n"), 0o755))
		if err != nil {
			t.Fatal(err)
		}
	}
	open := func(words ...string) (said, file, folder string) {
		os.Remove(picked)
		os.Remove(opened)
		run := p.command(append([]string{"open"}, words...)...)
		run.Env = append(run.Env, "DISPLAY=:9", "PATH="+bin+":"+os.Getenv("PATH"))
		out, _ := run.CombinedOutput()
		one, _ := os.ReadFile(picked)
		other, _ := os.ReadFile(opened)
		return string(out), string(one), string(other)
	}
	manager("0")
	plan, in := "Finance/Documents/May/Plan, 100% done #2.docx", p.file("Finance/Documents/May")
	address := p.host + "/sites/finance/Shared%20Documents/May/Plan,%20100%25%20done%20%232.docx"
	for _, link := range []string{
		// The address of the file, and what "Copy link" gives to somebody who can open it already.
		address + "?web=1",
		p.host + "/:w:/r/sites/finance/Shared%20Documents/May/Plan,%20100%25%20done%20%232.docx?d=w1f0&csf=1&web=1&e=x",
		// Word has it open.
		p.host + "/sites/finance/_layouts/15/Doc.aspx?sourcedoc=%7B" + strings.ToUpper(p.fake.ID(docs+"/May/Plan, 100% done #2.docx")) + "%7D&file=Plan.docx&action=default",
		// The same as a path.
		plan,
	} {
		said, file, folder := open(link)
		u, err := url.Parse(file)
		if said != "Opened the folder of ~/SharePoint/"+plan+"\n" || err != nil || u.Path != p.file(plan) || strings.Contains(file, ",") || folder != "" {
			t.Errorf("%s: %q %q %q", link, said, file, folder)
		}
	}
	// A link with a code, to a file and to a folder.
	shared := p.host + "/:w:/s/finance/EhT0c?e=abc"
	p.fake.Share(docs + "/May/Plan, 100% done #2.docx")
	if said, file, _ := open(shared); said != "Opened the folder of ~/SharePoint/"+plan+"\n" || file == "" {
		t.Errorf("%q %q", said, file)
	}
	p.fake.Share(docs + "/May")
	if said, file, folder := open(shared); said != "Opened ~/SharePoint/Finance/Documents/May\n" || folder != in || file != "" {
		t.Errorf("%q %q %q", said, file, folder)
	}
	// The page of the library, with a folder open in it.
	if said, _, folder := open(p.host + "/sites/finance/Shared%20Documents/Forms/AllItems.aspx?id=%2Fsites%2Ffinance%2FShared%20Documents%2FMay&viewid=1"); folder != in {
		t.Errorf("%q %q", said, folder)
	}
	// Not every file manager can pick a file. Then it is the folder.
	manager("1")
	if said, _, folder := open(address); folder != in || !strings.HasPrefix(said, "Opened the folder of ") {
		t.Errorf("%q %q", said, folder)
	}
	// What is not there, what is in another library, and what nobody has shared with this person.
	for link, want := range map[string]string{
		p.host + "/sites/finance/Shared%20Documents/May/None.docx":                                          "there is no \"May/None.docx\" in Finance/Documents\n",
		p.host + "/sites/design/Assets/Logo.png":                                                            "that library is not on\nTry: spoondrive on " + p.host + "/sites/design/Assets/Logo.png\n",
		p.host + "/sites/finance/_layouts/15/Doc.aspx?sourcedoc=%7B0f8fad5b-d9cb-469f-a165-70867728950e%7D": "that document is in no library that is on\n",
		"https://contoso.sharepoint.com/:w:/s/finance/EhT0c":                                                "that library is not on\n",
	} {
		if said, file, folder := open(link); !strings.Contains(said, want) || file+folder != "" {
			t.Errorf("%s: %q %q %q", link, said, file, folder)
		}
	}
	// A program gets the path, and so does one that asks the service itself.
	var to struct{ Folder, File string }
	if said, _, _ := open("--json", address); json.Unmarshal([]byte(said), &to) != nil || to.Folder != in || to.File != p.file(plan) {
		t.Errorf("%s", said)
	}
}

// TestInTheBrowser opens files and folders there, and gives their addresses to programs.
func TestInTheBrowser(t *testing.T) {
	p := newPerson(t)
	p.fake.Put("/sites/finance/Shared Documents/May/Plan.txt", fakepoint.File{Data: []byte("x"), Modified: time.Now().Add(-time.Hour)})
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	bin, opened := p.home+"/bin", p.home+"/opened"
	if err := errors.Join(os.Mkdir(bin, 0o755), os.WriteFile(bin+"/xdg-open", []byte("#!/bin/sh\nprintf '%s' \"$1\" > '"+opened+"'\n"), 0o755)); err != nil {
		t.Fatal(err)
	}
	const docs = "/sites/finance/Shared%20Documents"
	web := func(in string, words ...string) (said, to string) {
		os.Remove(opened)
		run := p.command(append([]string{"web"}, words...)...)
		run.Dir = in
		run.Env = append(run.Env, "DISPLAY=:9", "PATH="+bin+":"+os.Getenv("PATH"))
		out, _ := run.CombinedOutput()
		at, _ := os.ReadFile(opened)
		return string(out), strings.TrimPrefix(string(at), p.web.URL)
	}
	for _, c := range []struct{ in, word, said, to string }{
		{p.home, "Finance/Documents/2026 budget.xlsx", "Opened Finance/Documents/2026 budget.xlsx in the browser\n", docs + "/2026%20budget.xlsx?web=1"},
		{p.home, p.file("Finance/Documents/Notes.txt"), "Opened Finance/Documents/Notes.txt in the browser\n", docs + "/Notes.txt?web=1"},
		{p.file("Finance/Documents/Quarter 3"), "", "Opened Finance/Documents/Quarter 3 in the browser\n", docs + "/Quarter%203"},
		{p.home, "finance/doc", "Opened Finance/Documents in the browser\n", docs},
		// The folder of a site has its libraries in it.
		{p.home, "Finance", "Opened Finance in the browser\n", "/sites/finance"},
		// A person writes in any case, and a program puts paths together.
		{p.home, "finance/documents/notes.TXT", "Opened Finance/Documents/Notes.txt in the browser\n", docs + "/Notes.txt?web=1"},
		{p.home, "Finance/Documents/../Documents/Notes.txt", "Opened Finance/Documents/Notes.txt in the browser\n", docs + "/Notes.txt?web=1"},
		{p.home, p.file("Finance") + "/../Finance/Documents/Quarter 3/", "Opened Finance/Documents/Quarter 3 in the browser\n", docs + "/Quarter%203"},
		{p.file("Finance/Documents/Quarter 3"), "..", "Opened Finance/Documents in the browser\n", docs},
		{p.home, "Finance/Documents/Nothing here.txt", `there is no "Nothing here.txt" in Finance/Documents` + "\n", ""},
		{p.home, "", "this folder is in no library that is on\n", ""},
		{p.home, ".", "this folder is in no library that is on\n", ""},
		{p.home, " ", "the path is empty\n", ""},
		{p.file(""), "", "this is the folder of all libraries, and no page shows them together\n", ""},
		{p.home, "design/assets", "Design/Assets is not on\n", ""},
	} {
		var words []string
		if c.word != "" {
			words = []string{c.word}
		}
		if said, to := web(c.in, words...); !strings.Contains(said, c.said) || to != c.to {
			t.Errorf("%q in %s: it said %q and opened %q", c.word, c.in, said, to)
		}
	}
	// Without a screen, or when only the address is wanted, nothing opens.
	p.want(0, p.web.URL+docs+"/2026%20budget.xlsx?web=1\n", "web", "Finance/Documents/2026 budget.xlsx")
	if said, to := web(p.home, "--print", "Finance/Documents/2026 budget.xlsx"); said != p.web.URL+docs+"/2026%20budget.xlsx?web=1\n" || to != "" {
		t.Errorf("--print said %q and opened %q", said, to)
	}
	// What is only here has no page yet.
	p.want(0, "", "write", "on", "Finance/Documents")
	refuse := func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		return r.Method != http.MethodGet
	}
	p.way.Store(&refuse)
	if err := errors.Join(os.WriteFile(p.file("Finance/Documents/Only here.txt"), []byte("mine"), 0o644), os.Mkdir(p.file("Finance/Documents/Mine"), 0o755), os.WriteFile(p.file("Finance/Documents/Mine/x.txt"), []byte("mine"), 0o644)); err != nil {
		t.Error(err)
	}
	for _, at := range []string{"Only here.txt", "Mine", "Mine/x.txt"} {
		p.want(1, "Finance/Documents/"+at+" is not on SharePoint yet", "web", "Finance/Documents/"+at)
	}
	p.way.Store(nil)
	p.want(0, "", "send")
	p.want(0, p.web.URL+docs+"/Mine/x.txt?web=1\n", "web", "Finance/Documents/Mine/x.txt")
	c := p.start(p.command("mcp"))
	one := object{}
	if c.call(&one, "get_address", object{"path": "Finance/Documents/Notes.txt"}) || one["opened"] != false || one["address"] != p.web.URL+docs+"/Notes.txt?web=1" {
		t.Errorf("a program got %v", one)
	}
	// Somebody moves a folder in which a program works. That goes on under the old path, and the browser knows only the new one.
	open, err := os.Open(p.file("Finance/Documents/May/Plan.txt"))
	if err != nil {
		t.Fatal(err)
	}
	defer open.Close()
	if _, err := io.ReadAll(open); err != nil || !p.fake.Move("/sites/finance/Shared Documents/May", "/sites/finance/Shared Documents/June") {
		t.Fatal("it was not moved: ", err)
	}
	p.soon("the browser gets the new place", func() bool {
		said, code := p.run("web", "Finance/Documents/May/Plan.txt")
		return code == 0 && said == p.web.URL+docs+"/June/Plan.txt?web=1\n"
	})
	// Whoever is signed out hears that, and not what the system makes of it.
	p.fake.Put("/sites/finance/Shared Documents/Deep/Down/Plan.txt", fakepoint.File{Data: []byte("x"), Modified: time.Now().Add(-time.Hour)})
	p.fake.SignOut()
	p.want(3, "signed out of", "web", "Finance/Documents/Deep/Down/Plan.txt")
	p.want(3, "spoondrive login", "web", "--json", "Finance/Documents/Deep/Down/Plan.txt")
}

// TestAnOldProgramWithANewDrive goes on with the one from before an update, as clients do for days.
func TestAnOldProgramWithANewDrive(t *testing.T) {
	p := newPerson(t)
	old := p.home + "/old"
	if out, err := exec.Command("go", "build", "-ldflags", "-X github.com/kanggu12/spoondrive/internal/version.Version=1.2.2", "-o", old, "../../cmd/spoondrive").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	run := p.command("mcp")
	run.Path = old
	c := p.start(run)
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	before := p.services()
	one := object{}
	if c.call(&one, "start_drive", nil) || one["version"] != "1.2.3" || !slices.Equal(p.services(), before) {
		t.Errorf("the drive was started again: %v", one)
	}
}

func asText(v any) string { text, _ := json.Marshal(v); return string(text) }

// TestTheSocket asks the service as another program would.
func TestTheSocket(t *testing.T) {
	p := newPerson(t)
	p.signIn()
	p.want(0, "is on", "on", "finance/doc")
	socket := p.status().Socket
	if i, err := os.Stat(filepath.Dir(socket)); err != nil || i.Mode().Perm() != 0o700 {
		t.Errorf("%v %v", i, err)
	}
	web := &http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}}
	ask := func(code int, into any, method, path string, form url.Values) {
		t.Helper()
		var body io.Reader
		if form != nil {
			body = strings.NewReader(form.Encode())
		}
		r, err := http.NewRequest(method, "http://localhost"+path, body)
		if err != nil {
			t.Fatal(err)
		}
		if form != nil {
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		resp, err := web.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		text, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != code || resp.Header.Get("Content-Type") != "application/json" {
			t.Errorf("%s %s: %d, want %d: %s", method, path, resp.StatusCode, code, text)
		}
		if err := json.Unmarshal(text, into); err != nil {
			t.Errorf("%s %s: %v: %s", method, path, err, text)
		}
		if bytes.Contains(text, []byte("FedAuth")) {
			t.Errorf("%s %s gives the sign-in away", method, path)
		}
	}
	var one object
	var list []object
	ask(200, &one, "GET", "/api", nil)
	if len(one["operations"].([]any)) < 11 {
		t.Errorf("%v", one)
	}
	ask(200, &list, "GET", "/api/libraries?words=finance&refresh=1", nil)
	if len(list) < 2 || list[0]["on"] != true {
		t.Errorf("%v", list)
	}
	ask(200, &list, "POST", "/api/on", url.Values{"names": {"design/assets", "finance/rep"}})
	if len(list) != 2 || list[0]["folder"] != p.file("Design/Assets") {
		t.Errorf("%v", list)
	}
	if _, err := os.ReadDir(p.file("Design/Assets")); err != nil {
		t.Error(err)
	}
	ask(200, &list, "POST", "/api/off?names=design/assets", nil)
	ask(200, &one, "GET", "/api/status", nil)
	if n := len(one["libraries"].([]any)); n != 2 {
		t.Errorf("%d are on: %v", n, one)
	}
	ask(200, &one, "PUT", "/api/copies?size=3G", nil)
	if one["limit"] != float64(3<<30) {
		t.Errorf("%v", one)
	}
	ask(200, &one, "DELETE", "/api/copies", nil)
	ask(200, &list, "GET", "/api/log?lines=2", nil)
	if len(list) != 2 {
		t.Errorf("%v", list)
	}
	ask(200, &list, "GET", "/api/doctor", nil)
	ask(200, &one, "POST", "/api/reload", nil)

	// Nothing that was not understood is taken for something else.
	for _, wrong := range []struct {
		code         int
		method, path string
		form         url.Values
	}{
		{404, "GET", "/api/nothing", nil}, {404, "GET", "/", nil}, {404, "GET", "/api/on", nil},
		{400, "POST", "/api/on", nil}, {400, "POST", "/api/on", url.Values{"name": {"finance/doc"}}}, {400, "POST", "/api/off?names=", nil},
		{400, "DELETE", "/api/accounts", url.Values{"address": {"contoso"}}}, {400, "DELETE", "/api/accounts?address=", nil},
		{400, "DELETE", "/api/copies?library=design", nil}, {400, "DELETE", "/api/copies", url.Values{"library": {"design"}}}, {400, "GET", "/api/status?x=1", nil},
		{400, "POST", "/api/on?names=finance&names=", nil}, {422, "POST", "/api/on?names=finance&names=doc", nil},
		{422, "POST", "/api/on?names=doc", nil}, {400, "POST", "/api/stop?force=1", nil}, {400, "POST", "/api/stop?now=perhaps", nil},
	} {
		one = nil
		ask(wrong.code, &one, wrong.method, wrong.path, wrong.form)
		if one["error"] == "" || one["kind"] == "" || one["try"] == "" {
			t.Errorf("%s %s: %v", wrong.method, wrong.path, one)
		}
	}
	if st := p.status(); len(st.Accounts) != 1 || len(st.Libraries) != 2 {
		t.Errorf("something changed: %+v", st)
	}

	p.fake.SignOut()
	ask(200, &one, "DELETE", "/api/accounts", nil)
	if !strings.Contains(asText(one), p.host) {
		t.Errorf("%v", one)
	}
	one = nil
	ask(401, &one, "GET", "/api/libraries", nil)
	if one["kind"] != "sign-in" {
		t.Errorf("%v", one)
	}
	ask(200, &one, "POST", "/api/stop", nil)
	p.soon("the service is gone", func() bool { return len(p.services()) == 0 })
}

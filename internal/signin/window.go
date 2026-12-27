// Package signin opens a browser window in which somebody signs in to SharePoint, and takes the
// cookies of that sign-in. The password is typed into the browser and never comes here.
package signin

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/kanggu12/spoondrive/internal/system"
)

// Window is a browser window that this process opened.
type Window struct {
	browser *os.Process
	// ended waits until the browser has saved its profile and is gone.
	ended func()
	// to carries questions to the browser, and from its answers in the order they are ready.
	to, from *os.File
	// gone is closed when the browser is.
	gone chan struct{}
	// hidden is whether nobody sees it, and left whether another process has it now.
	hidden, left bool
	// heard gets what the browser tells without being asked, where somebody listens.
	heard chan reply

	// mu guards the fields below.
	mu      sync.Mutex
	last    int
	waiting map[int]chan reply
	// final is the question after whose answer nothing more is read here, or 0.
	final int
}

// reply is an answer of the browser, or an event, which has a method and no number.
type reply struct {
	ID     int             `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	// Session is the page that an event comes from.
	Session string `json:"sessionId"`

	Result json.RawMessage `json:"result"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// ErrNoStart means that a browser ended or said nothing.
var ErrNoStart = errors.New("the browser did not start")

// NotStarted is ErrNoStart with the last line that the browser wrote, or "".
type NotStarted struct{ Said string }

func (e *NotStarted) Error() string { return ErrNoStart.Error() }
func (e *NotStarted) Unwrap() error { return ErrNoStart }

// ErrBarred means that a company has turned off what this needs in the browser.
var ErrBarred = errors.New("whoever runs this computer has turned off what the sign-in needs in the browser")

// barred is what a browser says then. It opens its window all the same, and never answers.
const barred = "disallowed by the system admin"

// ErrClosed means that the window was closed before the sign-in was done.
var ErrClosed = errors.New("the window was closed before the sign-in was done")

// ErrPerson means that a hidden window came to a page where somebody has to do something.
var ErrPerson = errors.New("the sign-in page waits for a person")

// still is how long a hidden window may stay on one page. All that a sign-in goes through by itself
// takes a moment each.
const still = 10 * time.Second

// Cookie is what the browser says about a cookie.
type Cookie struct {
	Name   string `json:"name"`
	Value  string `json:"value"`
	Domain string `json:"domain"`
}

// flags open the window as the first of a browser that knows nothing yet, without its welcome.
// The pipe is the only way in: no port is opened, which any program on this machine could use.
func flags(profile string, hidden bool) []string {
	all := []string{"--user-data-dir=" + profile, "--remote-debugging-pipe", "--no-first-run", "--no-default-browser-check",
		"--disable-sync", "--disable-background-mode", "--disable-features=msEdgeFirstRunExperience", "--new-window", "--window-size=560,760"}
	if hidden {
		all = append(all, "--headless=new")
	}
	return all
}

// Open opens a window with a page. The browser keeps a profile in the folder for the next time, so
// that Microsoft knows it again. Each browser has its own there, since they do not read each other's.
// A hidden one shows nothing on the screen, and can only go on with what Microsoft remembers.
func Open(ctx context.Context, b Browser, profiles, page string, hidden bool) (*Window, error) {
	open := openHere
	if b.Windows {
		open = openOnWindows
	}
	w, err := open(ctx, b, profiles, hidden)
	if err != nil {
		return nil, err
	}
	if err := w.visit(ctx, page); err != nil {
		w.Close()
		return nil, err
	}
	return w, nil
}

// nothing is the page that the browser starts with. The one that is wanted can have the email of the person in
// it, and everybody on this computer can read command lines.
const nothing = "about:blank"

// openHere opens the window with a browser of this Linux.
func openHere(ctx context.Context, b Browser, profiles string, hidden bool) (*Window, error) {
	profile := filepath.Join(profiles, filepath.Base(b.Path))
	if err := os.MkdirAll(profile, 0o700); err != nil {
		return nil, err
	}
	if err := mark(profiles); err != nil {
		return nil, err
	}
	// The browser reads questions from its file 3 and writes answers to its file 4.
	theirIn, ourOut, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	ourIn, theirOut, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	c := exec.Command(b.Path, append(append(flags(profile, hidden), extra()...), nothing)...)
	c.ExtraFiles = []*os.File{theirIn, theirOut}
	// Ctrl-C in the terminal reaches this process alone, which then closes the window in order.
	system.Apart(c)
	said := &tail{}
	c.Stderr = said
	// A helper of the browser can hold on to this output after the browser is gone.
	c.WaitDelay = 2 * time.Second
	err = c.Start()
	// These ends are the browser's now. Ours have to be the only others, or its end is not noticed.
	theirIn.Close()
	theirOut.Close()
	if err != nil {
		return nil, err
	}
	return run(ctx, c, ourOut, ourIn, said, hidden)
}

// run starts to listen to a browser and waits until it answers.
func run(within context.Context, c *exec.Cmd, to, from *os.File, said *tail, hidden bool) (*Window, error) {
	w := &Window{browser: c.Process, ended: func() { _ = c.Wait() }, to: to, from: from, hidden: hidden, waiting: map[int]chan reply{}, gone: make(chan struct{})}
	go w.listen()
	ctx, cancel := context.WithTimeout(within, 40*time.Second)
	defer cancel()
	go func() {
		for ctx.Err() == nil && !said.has(barred) {
			time.Sleep(100 * time.Millisecond)
		}
		cancel()
	}()
	if err := w.ask(ctx, "Browser.getVersion", nil, nil); err != nil {
		if said.has(barred) {
			// It does not hear that it should close.
			system.Stop(c.Process)
			w.Close()
			return nil, ErrBarred
		}
		if errors.Is(within.Err(), context.Canceled) {
			// Nobody wants it any more. It does not answer yet, but it sees the end of its pipe.
			w.to.Close()
			select {
			case <-w.gone:
			case <-time.After(3 * time.Second):
				_ = c.Process.Kill()
			}
			return nil, within.Err()
		}
		w.Close()
		// An old terminal can name a screen that is gone. The browser says so among much else.
		if said.has("Missing X server") || said.has("cannot open display") {
			return nil, ErrNoScreen
		}
		return nil, &NotStarted{said.last()}
	}
	return w, nil
}

// listen hands out the answers. Each ends with a zero byte.
func (w *Window) listen() {
	r := bufio.NewReader(w.from)
	for {
		line, err := r.ReadBytes(0)
		if err != nil {
			w.ended()
			close(w.gone)
			return
		}
		var a reply
		if json.Unmarshal(line[:len(line)-1], &a) != nil {
			continue
		}
		if a.ID == 0 {
			// Only these two are of use, and one too many is not waited for: an answer can be right behind it.
			if w.heard != nil && (a.Method == paused || a.Method == destroyed) {
				select {
				case w.heard <- a:
				default:
				}
			}
			continue
		}
		w.mu.Lock()
		if to := w.waiting[a.ID]; to != nil {
			to <- a
			delete(w.waiting, a.ID)
		}
		last := a.ID == w.final
		w.mu.Unlock()
		if last {
			return
		}
	}
}

// ask asks the browser something.
func (w *Window) ask(ctx context.Context, method string, params, into any) error {
	return w.askPage(ctx, "", method, params, into)
}

// askPage asks a page of the browser something, or the browser itself when session is "".
func (w *Window) askPage(ctx context.Context, session, method string, params, into any) error {
	answer := make(chan reply, 1)
	w.mu.Lock()
	w.last++
	id := w.last
	w.waiting[id] = answer
	question := map[string]any{"id": id, "method": method, "params": params}
	if session != "" {
		question["sessionId"] = session
	}
	data, err := json.Marshal(question)
	if err == nil {
		_, err = w.to.Write(append(data, 0))
	}
	w.mu.Unlock()
	if err != nil {
		return ErrClosed
	}
	select {
	case a := <-answer:
		if a.Error != nil {
			return errors.New(a.Error.Message)
		}
		if into == nil {
			return nil
		}
		return json.Unmarshal(a.Result, into)
	case <-w.gone:
		return ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	}
}

// page is a tab of the window.
type page struct {
	ID   string `json:"targetId"`
	Type string `json:"type"`
	URL  string `json:"url"`
}

// page returns the tab that is there, or ErrClosed. A person who closes the last window leaves the
// browser running for a while, without one.
func (w *Window) page(ctx context.Context) (page, error) {
	var all struct {
		TargetInfos []page `json:"targetInfos"`
	}
	if err := w.ask(ctx, "Target.getTargets", nil, &all); err != nil {
		return page{}, err
	}
	for _, t := range all.TargetInfos {
		if t.Type == "page" {
			return t, nil
		}
	}
	return page{}, ErrClosed
}

// attach begins to talk to the tab.
func (w *Window) attach(ctx context.Context) (session string, err error) {
	p, err := w.page(ctx)
	if err != nil {
		return "", err
	}
	var to struct {
		SessionID string `json:"sessionId"`
	}
	err = w.ask(ctx, "Target.attachToTarget", map[string]any{"targetId": p.ID, "flatten": true}, &to)
	return to.SessionID, err
}

// visit leads the window to a page.
func (w *Window) visit(ctx context.Context, page string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	session, err := w.attach(ctx)
	// The browser answers before its first tab is there.
	for errors.Is(err, ErrClosed) {
		select {
		case <-w.gone:
			return ErrClosed
		case <-ctx.Done():
			return ErrClosed
		case <-time.After(30 * time.Millisecond):
		}
		session, err = w.attach(ctx)
	}
	if err != nil {
		return err
	}
	go func() {
		// The answer comes when the page does, and nobody waits for it.
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		_ = w.askPage(ctx, session, "Page.navigate", map[string]any{"url": page}, nil)
	}()
	return nil
}

// Cookies returns all cookies of the window.
func (w *Window) Cookies(ctx context.Context) ([]Cookie, error) {
	if _, err := w.page(ctx); err != nil {
		return nil, err
	}
	var got struct {
		Cookies []Cookie `json:"cookies"`
	}
	err := w.ask(ctx, "Storage.getCookies", nil, &got)
	return got.Cookies, err
}

// Close closes the window and waits until the browser has saved its profile. One that was left to the person stays.
func (w *Window) Close() {
	if w.left {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = w.ask(ctx, "Browser.close", nil, nil)
	w.to.Close()
	select {
	case <-w.gone:
	case <-ctx.Done():
		// It hangs. This is the process that was started here, and no other.
		_ = w.browser.Kill()
	}
}

// SignIn waits until somebody has signed in, and returns the server and its cookies. host is the
// server that is wanted, or "" for the one that the sign-in leads to. works finds out whether the
// cookies of a server sign somebody in: a window can still have some from long ago. An error of it
// means that the server gave no answer, and then the same ones are tried again. A hidden window gives
// up with ErrPerson.
func (w *Window) SignIn(ctx context.Context, host string, works func(host, cookie string) (bool, error)) (string, string, error) {
	refused := map[string]bool{}
	// after is when a sign-in that got no answer is tried again.
	after := map[string]time.Time{}
	at, since := "", time.Now()
	for {
		if w.hidden {
			p, err := w.page(ctx)
			if err != nil {
				return "", "", err
			}
			// SharePoint itself asks nobody for anything. A page of it that stays is slow, and so is the empty
			// one at the beginning.
			if p.URL != at || !elsewhere(p.URL, host) {
				at, since = p.URL, time.Now()
			} else if time.Since(since) > still {
				return "", "", ErrPerson
			}
		}
		all, err := w.Cookies(ctx)
		if err != nil {
			return "", "", err
		}
		for at, cookie := range sessions(all, host) {
			one := at + cookie
			if refused[one] || time.Now().Before(after[one]) {
				continue
			}
			switch good, err := works(at, cookie); {
			case good:
				return at, cookie, nil
			case err != nil:
				after[one] = time.Now().Add(3 * time.Second)
			default:
				refused[one] = true
			}
		}
		select {
		case <-ctx.Done():
			return "", "", ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// elsewhere says whether a page is one of another server.
func elsewhere(page, host string) bool {
	u, err := url.Parse(page)
	h, herr := url.Parse(host)
	return err == nil && herr == nil && u.Host != "" && !strings.EqualFold(u.Host, h.Host)
}

// sessions picks the sign-ins to SharePoint out of all cookies, by server.
func sessions(all []Cookie, host string) map[string]string {
	want := ""
	if u, err := url.Parse(host); err == nil {
		want = u.Hostname()
	}
	found := map[string]string{}
	for _, c := range all {
		at := strings.TrimPrefix(c.Domain, ".")
		if c.Name != "FedAuth" || c.Value == "" {
			continue
		}
		server := "https://" + at
		switch {
		case want != "":
			if at != want {
				continue
			}
			server = host
		// Without a name, only the server with the sites counts. OneDrive and the administration
		// have servers of their own, with these endings.
		case !strings.HasSuffix(at, ".sharepoint.com") || strings.Contains(at, "-my.") || strings.Contains(at, "-admin."):
			continue
		}
		cookie := "FedAuth=" + c.Value
		// rtFa counts for all servers of the company, and stands one level up.
		for _, r := range all {
			if above := strings.TrimPrefix(r.Domain, "."); r.Name == "rtFa" && (above == at || strings.HasSuffix(at, "."+above)) {
				cookie += "; rtFa=" + r.Value
				break
			}
		}
		found[server] = cookie
	}
	return found
}

// Start is the page that a sign-in begins with. The email is that of the last time, or "". SharePoint
// hands it on to Microsoft, and nobody has to type it or to pick an account.
func Start(host, email string) string {
	if host == "" {
		// Leads to the SharePoint of whoever signs in, so that nobody has to know its address.
		return "https://www.office.com/launch/sharepoint"
	}
	at := host + "/_layouts/15/sharepoint.aspx"
	if email != "" {
		at += "?login_hint=" + url.QueryEscape(email)
	}
	return at
}

// marker is in a folder of profiles that was made here.
const marker = ".spoondrive"

func mark(profiles string) error {
	return os.WriteFile(filepath.Join(profiles, marker), nil, 0o600)
}

// Forget deletes a folder of profiles, with the sign-ins in them.
func Forget(profiles string) error {
	if _, err := os.Stat(profiles); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	// Only a folder that was made here is deleted, whatever the path says.
	if _, err := os.Stat(filepath.Join(profiles, marker)); err != nil {
		// There is no sign-in in an empty one, whoever made it.
		if entries, err := os.ReadDir(profiles); err == nil && len(entries) == 0 {
			return nil
		}
		return fmt.Errorf("%s was not made by spoondrive, so it stays", profiles)
	}
	entries, err := os.ReadDir(profiles)
	errs := []error{err}
	for _, e := range entries {
		if e.Name() != marker {
			errs = append(errs, remove(filepath.Join(profiles, e.Name())))
		}
	}
	// The marker goes last. While anything is left, as when a browser still has a file open, it says
	// that the rest can be deleted another time.
	if err := errors.Join(errs...); err != nil {
		return err
	}
	return os.RemoveAll(profiles)
}

// remove deletes a profile. On Windows, also as WSL sees it, the helpers of a browser have a file open for a while after
// it, and nobody can delete that one then.
func remove(profile string) error {
	for until := time.Now().Add(5 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if err := os.RemoveAll(profile); err == nil || time.Now().After(until) {
			return err
		}
	}
}

// tail keeps the end of what a program says, for when it fails.
type tail struct {
	mu   sync.Mutex
	text []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.text = append(t.text, p...)
	if extra := len(t.text) - 64<<10; extra > 0 {
		t.text = t.text[extra:]
	}
	return len(p), nil
}

// source is what Chromium writes in front: the process, the time and the line of its source.
var source = regexp.MustCompile(`^\[[0-9:/.]+:[A-Z]+:[^\]]*\] *`)

// last returns the last line, without what only its makers can read.
func (t *tail) last() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	lines := strings.Split(strings.TrimSpace(string(t.text)), "\n")
	last := source.ReplaceAllString(strings.TrimSpace(lines[len(lines)-1]), "")
	if r := []rune(last); len(r) > 300 {
		last = string(r[:300]) + "..."
	}
	return last
}

// has says whether a text is in it.
func (t *tail) has(text string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.Contains(string(t.text), text)
}

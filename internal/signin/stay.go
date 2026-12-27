package signin

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"net"
	"os"
	"os/exec"
	"strconv"
	"time"

	"github.com/kanggu12/spoondrive/internal/system"
)

// The browser closes with the pipe of whoever started it, and a command ends long before a person has read that the
// sign-in is done. So the window goes to a process of its own, which keeps it until the person closes it, or until the
// next sign-in needs its profile.

// Done is what the window says at the end. Each part can be "".
type Done struct {
	Name  string `json:"name"`
	Email string `json:"email"`
	// Next is what there is for the person now.
	Next string `json:"next"`
}

// left is what the process gets that keeps the window. It goes through a pipe, as everybody can read command lines.
type left struct {
	Done
	// Browser is the number of its process, and Socket where the window hears that it has to go.
	Browser int    `json:"browser"`
	Socket  string `json:"socket"`
}

// Holding is the command of this program that keeps a window. The numbers of its two pipes follow.
const Holding = "hold"

// ready is how long the process has until the person sees that the sign-in is done.
const ready = 10 * time.Second

// Leave shows that the sign-in is done, and leaves the window to the person. When that does not work, the window
// closes with Close as before.
func (w *Window) Leave(socket string, says Done) {
	if w.hidden {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), ready)
	defer cancel()
	// Two that read the answers of one browser would take them away from each other.
	w.mu.Lock()
	w.final = w.last + 1
	w.mu.Unlock()
	if w.ask(ctx, "Browser.getVersion", nil, nil) != nil {
		return
	}
	if !w.handOn(ctx, left{says, w.browser.Pid, socket}) {
		w.mu.Lock()
		w.final = 0
		w.mu.Unlock()
		go w.listen()
		return
	}
	w.left = true
	// The browser stays only as long as nobody closes these, and here they would close with this process.
	w.to.Close()
	w.from.Close()
	go func() {
		w.ended()
		close(w.gone)
	}()
}

// handOn starts the process, and waits until it has the window.
func (w *Window) handOn(ctx context.Context, what left) bool {
	self, err := os.Executable()
	if err != nil {
		return false
	}
	words, err := json.Marshal(what)
	if err != nil {
		return false
	}
	c := exec.Command(self, Holding)
	system.Outlive(c)
	if hand(c, w.to, w.from) != nil {
		return false
	}
	c.Stdin = bytes.NewReader(words)
	said, err := c.StdoutPipe()
	if err != nil || c.Start() != nil {
		return false
	}
	has := make(chan bool, 1)
	go func() {
		_, err := io.ReadFull(said, make([]byte, len(holds)))
		has <- err == nil
	}()
	good := false
	select {
	case good = <-has:
	case <-ctx.Done():
	}
	if !good {
		_ = c.Process.Kill()
		_ = c.Wait()
		return false
	}
	go func() { _ = c.Wait() }()
	return true
}

// holds is what the process says when it has the window.
const holds = "holds\n"

// Hold is the process that keeps a window. words are the numbers of the pipes of the browser, and in and out are those
// of whoever hands it on.
func Hold(ctx context.Context, words []string, in io.Reader, out io.WriteCloser) error {
	if len(words) != 2 {
		return errors.New("this is for a sign-in window only")
	}
	to, err := strconv.ParseUint(words[0], 10, 64)
	if err != nil {
		return err
	}
	from, err := strconv.ParseUint(words[1], 10, 64)
	if err != nil {
		return err
	}
	var what left
	if err := json.NewDecoder(in).Decode(&what); err != nil {
		return err
	}
	browser, err := os.FindProcess(what.Browser)
	if err != nil {
		return err
	}
	w := &Window{browser: browser, ended: func() { system.Ended(browser, 5*time.Second) },
		to: os.NewFile(uintptr(to), "to"), from: os.NewFile(uintptr(from), "from"),
		waiting: map[int]chan reply{}, gone: make(chan struct{}), heard: make(chan reply, 64),
		// A question of the process before this one can still get its answer.
		last: 1 << 20}
	go w.listen()
	// One that was there before died, or its window is gone.
	_ = system.Remove(what.Socket)
	l, err := net.Listen("unix", what.Socket)
	if err != nil {
		return err
	}
	defer l.Close()
	var page bytes.Buffer
	if err := goodbye.Execute(&page, what.Done); err != nil {
		return err
	}
	began, cancel := context.WithTimeout(ctx, ready)
	defer cancel()
	if err := w.show(began, page.Bytes()); err != nil {
		return err
	}
	if err := w.ask(began, "Target.setDiscoverTargets", map[string]any{"discover": true}, nil); err != nil {
		return err
	}
	if _, err := io.WriteString(out, holds); err != nil {
		return err
	}
	out.Close()
	return w.keep(ctx, l, page.Bytes())
}

// keep waits until the person closes the window, or until somebody else needs its profile.
func (w *Window) keep(ctx context.Context, l net.Listener, page []byte) error {
	wanted := make(chan net.Conn, 1)
	go func() {
		if c, err := l.Accept(); err == nil {
			wanted <- c
		}
	}()
	for {
		select {
		case <-w.gone:
			return nil
		case <-ctx.Done():
			w.Close()
			return nil
		case c := <-wanted:
			// Whoever asked waits until this connection ends.
			defer c.Close()
			w.Close()
			return nil
		case e := <-w.heard:
			if e.Method == paused {
				w.answer(ctx, e, page)
				continue
			}
			// Some browsers go on without a window, and this one is of no use any more.
			if _, err := w.page(ctx); errors.Is(err, ErrClosed) {
				w.Close()
				return nil
			}
		}
	}
}

// Dismiss closes the window that an earlier sign-in has left open, and waits until its browser is gone. Two cannot have
// the same profile.
func Dismiss(socket string) {
	c, err := net.DialTimeout("unix", socket, time.Second)
	if err != nil {
		return
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(ready))
	_, _ = c.Read(make([]byte, 1))
}

// address is that of the page. No request for it leaves the browser: the answer comes from this program. A name below
// localhost never means another computer, and Edge does not look it up anywhere first, which takes it 2 seconds with
// other names. A page inside its own address, which needs no answer, would have all of it in the address bar, and "Not
// secure" in front.
const address = "https://spoondrive.localhost/signed-in"

// The two events that are of use.
const (
	paused    = "Fetch.requestPaused"
	destroyed = "Target.targetDestroyed"
)

// show leads the window to the page that says that the sign-in is done.
func (w *Window) show(ctx context.Context, page []byte) error {
	session, err := w.attach(ctx)
	if err != nil {
		return err
	}
	// It stays on, for whoever loads the page again.
	if err := w.askPage(ctx, session, "Fetch.enable", map[string]any{"patterns": []any{map[string]any{"urlPattern": address + "*"}}}, nil); err != nil {
		return err
	}
	there := make(chan error, 1)
	go func() {
		var got struct {
			Error string `json:"errorText"`
		}
		err := w.askPage(ctx, session, "Page.navigate", map[string]any{"url": address}, &got)
		if err == nil && got.Error != "" {
			err = errors.New(got.Error)
		}
		there <- err
	}()
	for {
		select {
		case err := <-there:
			return err
		case e := <-w.heard:
			if e.Method == paused {
				w.answer(ctx, e, page)
			}
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// answer gives the browser the page that it asked for.
func (w *Window) answer(ctx context.Context, e reply, page []byte) {
	var asked struct {
		ID string `json:"requestId"`
	}
	if json.Unmarshal(e.Params, &asked) != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_ = w.askPage(ctx, e.Session, "Fetch.fulfillRequest", map[string]any{"requestId": asked.ID, "responseCode": 200,
		"responseHeaders": []any{map[string]any{"name": "Content-Type", "value": "text/html; charset=utf-8"}},
		"body":            base64.StdEncoding.EncodeToString(page)}, nil)
}

//go:embed goodbye.html
var goodbyePage string

// goodbye takes a Done.
var goodbye = template.Must(template.New("").Parse(goodbyePage))

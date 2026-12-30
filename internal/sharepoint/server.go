package sharepoint

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kanggu12/spoondrive/internal/drive"
)

const (
	// atOnce is how many requests run side by side. Microsoft asks for few of them, and a browser
	// opens about as many to one server.
	atOnce = 6
	// reading is how many of them may be for files. A person who looks into a folder then never
	// waits behind programs that read.
	reading = atOnce - 1
	// large is how many bytes of a file are much. One of the reading places is not for requests that bring more,
	// so that a small file does not wait until programs have the next part of theirs.
	large = 4 << 20
	// tries is how often a request that can be repeated goes out before it fails.
	tries = 4
	// longestWait is how long a program that reads a file is kept waiting when the server asks
	// for a pause. Beyond it the read fails, so that the program does not look frozen.
	longestWait = 30 * time.Second
	// silence is how long nothing may come before a request ends. A slow line is not silent: how long
	// a whole answer takes does not count.
	silence = 60 * time.Second
	// anew is how long a sign-in that was refused is not tried again. Some companies let people in
	// from their own network only, and then the same one works again there.
	anew = time.Minute
	// alone is how many times as long that is when nobody waits for the answer.
	alone = 5
	// spare is how long a server that has been away for longer than anybody waits is left alone after
	// each request. Otherwise every file of a folder would wait for it.
	spare = 5 * time.Second
	// largest is how long an answer may be that is not a file.
	largest = 128 << 20
)

// Patience is how long a read waits for somebody to sign in, or for the network to come back.
// Tests shorten it.
var Patience = 2 * time.Minute

// Server is one SharePoint server. All requests to it pass through here, those of every library on
// it too, because the server counts them for the person and not for the library. None of them changes
// anything outside the folders that somebody opened for that.
type Server struct {
	// Host is the scheme and the server, such as https://contoso.sharepoint.com.
	Host     string
	sessions *Sessions
	agent    string
	http     *http.Client
	// Help is called when a program wants something and the sign-in has ended. It gets a new one if it
	// can, and closes the channel when that is over. Without a channel there is nothing to wait for.
	Help func() <-chan struct{}
	// Alone says whether the person wants to be left alone when a sign-in ends. A program does not wait for one then.
	Alone func() bool
	// pace keeps all requests together below what Microsoft takes from one person.
	pace *pace
	// slots has room for atOnce requests, reads for those of them that are for files, and larges for those of
	// these that bring much.
	slots, reads, larges chan struct{}
	// writes has room for those that change something. The other places stay for people who read meanwhile.
	writes chan struct{}
	// hurried has room for one more of those, when somebody waits for it.
	hurried chan struct{}
	// lists has room for requests that ask for all names in a library. Each takes seconds, and with many libraries
	// they come together. Two places are left for files, and one for a folder.
	lists chan struct{}
	// asking lets one at a time find out whether the sign-in still works, and answer is what the last
	// one found: whoever was refused before that need not ask again.
	asking chan struct{}
	answer finding
	// silence and anew are the times above. Tests shorten them.
	silence, anew time.Duration

	// mu guards the fields below.
	mu sync.Mutex
	// quietUntil is the time before which the server wants no more requests.
	quietUntil time.Time
	// refused is the cookie that no longer works, or "" while the sign-in is good, and refusedAt is
	// when it was tried last.
	refused   string
	refusedAt time.Time
	// silent is whether the last request got no answer at all, and silentAt is when that was.
	silent   bool
	silentAt time.Time
	// away is since when nothing can be read, because of either of the two, or zero. failed is when that
	// showed last.
	away, failed time.Time
	// asked is whether any request came to a conclusion, so that the rest of this means something. A
	// refusal alone is none: it can be about a folder or about the sign-in.
	asked bool
	// last is when the last request went out.
	last time.Time
	// ahead is how far the clock of the server is ahead of the one here, and timed is whether that is known.
	ahead time.Duration
	timed bool
}

// finding is what a question about the sign-in brought.
type finding struct {
	cookie, web string
	in          bool
	err         error
	at          time.Time
}

// proxyFunc says for a request which proxy it takes, or nil for none.
type proxyFunc = func(*http.Request) (*url.URL, error)

// Proxy is the one that leads to a server, or nil.
func Proxy(host string) *url.URL {
	to, err := url.Parse(host)
	if err != nil {
		return nil
	}
	by, _ := newProxy(host)(&http.Request{URL: to})
	return by
}

// NewServer makes the way to a server. The version goes into the name it gives the server.
func NewServer(host string, s *Sessions, version string) *Server {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = newProxy(host)
	// By default two connections are kept, and every other request would open one of its own.
	transport.MaxIdleConnsPerHost = atOnce
	// A server that can be reached answers this in far less. The default waits half a minute.
	transport.DialContext = (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 15 * time.Second}).DialContext
	// A connection that died while the machine slept looks alive. A ping finds out within seconds,
	// where a request on it would wait for its whole time.
	transport.HTTP2 = &http.HTTP2Config{SendPingTimeout: 10 * time.Second, PingTimeout: 5 * time.Second}
	return &Server{
		Host:     host,
		sessions: s,
		// The form Microsoft asks for: traffic that says what it is comes before traffic that does not.
		agent:   "NONISV|spoondrive|spoondrive/" + version,
		pace:    newPace(),
		slots:   make(chan struct{}, atOnce),
		reads:   make(chan struct{}, reading),
		larges:  make(chan struct{}, reading-1),
		lists:   make(chan struct{}, reading-2),
		writes:  make(chan struct{}, reading-2),
		hurried: make(chan struct{}, 1),
		asking:  make(chan struct{}, 1),
		silence: silence,
		anew:    anew,
		http: &http.Client{
			Transport: transport,
			// An expired sign-in is sent on to the sign-in page. Following it would read that page
			// as if it were the file, and could carry the cookie to another server.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

// SignedOut says whether somebody has to sign in before the server answers again.
func (c *Server) SignedOut() bool {
	cookie, err := c.sessions.Cookie(c.Host)
	c.mu.Lock()
	defer c.mu.Unlock()
	return err != nil || c.refused == cookie
}

// Awake is told that the computer has slept. The network can be another one by now, and nothing that was noted of the one before counts any
// more. stood is for how long the clock of this program stood still meanwhile.
func (c *Server) Awake(stood time.Duration) {
	c.mu.Lock()
	c.silent, c.away, c.failed = false, time.Time{}, time.Time{}
	if !c.quietUntil.IsZero() {
		// The server counted that time too.
		c.quietUntil = c.quietUntil.Add(-stood)
		c.pace.slept(stood)
	}
	c.last = time.Now()
	c.mu.Unlock()
	// All of them are dead, and to find that out on each takes a while.
	c.http.CloseIdleConnections()
}

// SignedIn is told when somebody signed in. The server may have given out the same cookie again,
// and what was noted about it no longer counts.
func (c *Server) SignedIn() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.refused = ""
	// Whoever waits for this starts to wait anew.
	c.away = time.Time{}
}

// helped asks for help with a sign-in that has ended, and says whether there is a new one now.
func (c *Server) helped(ctx context.Context) bool {
	// Somebody signed in while the request was under way that was refused.
	if !c.SignedOut() {
		return true
	}
	if c.Help == nil || drive.IsUnattended(ctx) {
		// A window that stands open overnight is no reason to sign in.
		return false
	}
	over := c.Help()
	if over == nil {
		return false
	}
	t := time.NewTimer(Patience)
	defer t.Stop()
	select {
	case <-over:
	case <-t.C:
	case <-ctx.Done():
	}
	return !c.SignedOut()
}

// Offline says whether the last request got no answer.
func (c *Server) Offline() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.silent
}

// Asked says whether anything is known about the server yet.
func (c *Server) Asked() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.asked
}

// Resting says how long the server wants no more requests.
func (c *Server) Resting() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return max(0, time.Until(c.quietUntil))
}

// answer is a reply that has been read to its end.
type answer struct {
	status int
	header http.Header
	body   []byte
	// cookie is what the request went out with.
	cookie string
}

// span is the part of a file that is wanted.
type span struct{ off, n int64 }

// request is what goes to the server.
type request struct {
	method, target string
	header         map[string]string
	// body is what is sent with it, or nil. Each try reads it anew.
	body io.ReaderAt
	size int64
	// want is the part of a file that is wanted, for a request that reads one.
	want *span
	// may lets a request through that changes something. Only a library makes one, for a place in it that is
	// open for changes.
	may *permit
	// first is asked when nothing is left to wait for, right before this goes out, and only once: such a request does not go out a
	// second time by itself. It asks the server something, and may take a place of its own for that.
	first func() error
}

// permit is good for one method on one address that does what it was made for, for as long as open says nothing against it.
type permit struct {
	does           deed
	method, target string
	open           func() error
}

// errBusy means that the server did nothing, because it has too much to do.
var errBusy = errors.New("the server is busy")

// errDoubt comes with it when that is not sure: SharePoint says when to come back, and something on the way there may not.
var errDoubt = errors.New("nobody knows whether it was done")

// text is the body of a request that is short.
func text(s string) (io.ReaderAt, int64) { return strings.NewReader(s), int64(len(s)) }

// ask sends one request and repeats it while that can help.
func (c *Server) ask(ctx context.Context, r request) (*answer, error) {
	// The promise to change nothing but what somebody opened for it is kept here, where every request passes.
	if r.method != http.MethodGet && r.method != "PROPFIND" {
		// What it does is read from the request itself. One that is not on the list goes nowhere, whatever permit comes with it.
		does := deedOf(r.method, r.target)
		if does == 0 || r.may == nil || r.may.does != does || r.may.method != r.method || r.may.target != r.target {
			return nil, fmt.Errorf("%s is not a reading request", r.method)
		}
	}
	// First the narrower door, so that nobody holds a place in the wide one while waiting here.
	doors := []chan struct{}{c.slots}
	switch {
	case r.may != nil:
		doors = []chan struct{}{c.writes, c.reads, c.slots}
	case r.want != nil && r.want.n > large:
		doors = []chan struct{}{c.larges, c.reads, c.slots}
	case r.want != nil:
		doors = []chan struct{}{c.reads, c.slots}
	}
	for _, door := range doors {
		var other chan struct{}
		if door == c.writes && !drive.Yields(ctx) {
			// The usual places can all be taken by uploads that wait for their turn, and nobody waits for those.
			other = c.hurried
		}
		select {
		case other <- struct{}{}:
			defer func() { <-other }()
		case door <- struct{}{}:
			defer func() { <-door }()
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	got, err := c.repeat(ctx, r)
	if ctx.Err() == nil {
		c.note(got, err)
	}
	return got, err
}

// repeat is ask without the waiting for a place.
func (c *Server) repeat(ctx context.Context, r request) (*answer, error) {
	if err := c.mayAsk(ctx); err != nil {
		return nil, err
	}
	most := tries
	if c.lost() {
		// It has been away for long. One request finds out as well as four whether it is back.
		most = 1
	}
	if r.first != nil {
		most = 1
	}
	var last error
	var pause time.Duration
	for try := range most {
		if err := errors.Join(sleep(ctx, pause), c.turn(ctx, r.want != nil || r.may != nil)); err != nil {
			return nil, err
		}
		// The connection may be good again. Half a second, then a second, and so on.
		pause = time.Duration(try+1) * 500 * time.Millisecond
		if r.first != nil {
			if err := r.first(); err != nil {
				return nil, err
			}
		}
		if r.may != nil {
			// Somebody can have closed the folder during all this waiting.
			if err := r.may.open(); err != nil {
				return nil, err
			}
		}
		got, err := c.once(ctx, r)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, ErrNoSession) {
			// Nothing went out, and so this says nothing about the server.
			return nil, drive.ErrSignedOut
		}
		c.heard(errors.Is(err, errTooLong) || err == nil && got.status != http.StatusBadGateway && got.status != http.StatusGatewayTimeout)
		switch {
		case errors.Is(err, errTooLong):
			// It would be as long the next time.
			return nil, err
		case errors.Is(err, errSilent) || timedOut(err):
			// It has waited for long enough already.
			return nil, errors.Join(drive.ErrOffline, err)
		case err != nil:
			last = err
			continue
		case got.status == http.StatusTooManyRequests || got.status == http.StatusServiceUnavailable:
			if last = fmt.Errorf("%w (HTTP %d)", errBusy, got.status); got.status == http.StatusServiceUnavailable && got.header.Get("Retry-After") == "" {
				last = errors.Join(last, errDoubt)
			}
			c.beQuiet(got.header.Get("Retry-After"), try)
			pause = 0
			continue
		case refusal(got) && try < most-1 && c.replaced(got.cookie):
			// Somebody signed in while it was under way, and what was refused is the sign-in before.
			pause = 0
			continue
		case got.status == http.StatusInternalServerError && try == most-1:
			// This is about what was asked for, and waiting does not help.
			return got, nil
		case got.status == http.StatusInsufficientStorage || r.may != nil && lostUpload(got):
			// Neither does it for these.
			return got, nil
		case got.status >= 500 || got.status == http.StatusRequestTimeout:
			last = fmt.Errorf("the server answered HTTP %d", got.status)
			continue
		}
		return got, nil
	}
	return nil, errors.Join(drive.ErrOffline, last)
}

// clock notes what time it is on the server, from an answer to a request that went out at began.
func (c *Server) clock(date string, began time.Time) {
	// Of a slow answer nobody knows when it was written.
	took := time.Since(began)
	at, err := http.ParseTime(date)
	if err != nil || took > 2*time.Second {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	// It says only the second, which has begun half a second ago on average.
	c.ahead, c.timed = at.Add(time.Second/2).Sub(began.Add(took/2).Round(0)), true
}

// Ahead is how far the clock of the server is ahead of the one here, and whether that is known.
func (l *Files) Ahead() (by time.Duration, known bool) {
	l.server.mu.Lock()
	defer l.server.mu.Unlock()
	return l.server.ahead, l.server.timed
}

// timedOut says whether a request found nobody there in time: the network swallows what is sent, or
// the DNS does.
func timedOut(err error) bool {
	var slow net.Error
	return errors.As(err, &slow) && slow.Timeout()
}

// replaced says whether there is another sign-in by now than the one that a request went out with.
func (c *Server) replaced(cookie string) bool {
	now, err := c.sessions.Cookie(c.Host)
	return err == nil && now != cookie
}

// mayAsk says why a request has no use now, or nil.
func (c *Server) mayAsk(ctx context.Context) error {
	cookie, err := c.sessions.Cookie(c.Host)
	if err != nil {
		return drive.ErrSignedOut
	}
	now := time.Now()
	c.mu.Lock()
	refused := cookie == c.refused
	// Asking again with a cookie that was refused brings the same answer, and many refusals look
	// like an attack to the server.
	pause := c.anew
	if drive.IsUnattended(ctx) {
		// A window can stand open overnight.
		pause *= alone
	}
	again := refused && now.Sub(c.refusedAt) >= pause
	if again {
		c.refusedAt = now
	}
	gone := c.silent && c.gaveUp() && now.Sub(c.silentAt) < spare
	// The clock of the program stands still while the computer sleeps, and the one on the wall goes
	// on. All connections are dead after that, and finding it out on each takes a while.
	slept := !c.last.IsZero() && now.Round(0).Sub(c.last.Round(0))-now.Sub(c.last) > 10*time.Second
	c.last = now
	c.mu.Unlock()
	if slept {
		c.http.CloseIdleConnections()
	}
	switch {
	case gone:
		return drive.ErrOffline
	case !refused:
		return nil
	case again:
		if in, err := c.signedIn(ctx, ""); err != nil || in {
			return err
		}
	}
	return drive.ErrSignedOut
}

// note keeps since when nothing can be read.
func (c *Server) note(got *answer, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case errors.Is(err, drive.ErrSignedOut) || errors.Is(err, drive.ErrOffline):
		if c.away.IsZero() || c.stale() {
			c.away = time.Now()
		}
		c.failed, c.asked = time.Now(), true
	case err == nil && !refusal(got):
		c.away, c.refused, c.asked = time.Time{}, "", true
	}
}

// gaveUp says whether it was away for longer than anybody waits. mu is held.
func (c *Server) gaveUp() bool {
	return !c.away.IsZero() && time.Since(c.away) >= Patience && !c.stale()
}

// stale says whether nobody has asked for so long that the trouble before may be over. A sign-in
// that ran out stays so. mu is held.
func (c *Server) stale() bool { return c.refused == "" && time.Since(c.failed) >= Patience }

func (c *Server) lost() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.gaveUp()
}

// heard notes whether the server answered.
func (c *Server) heard(answered bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.silent, c.silentAt = !answered, time.Now()
}

// once sends a request a single time.
func (c *Server) once(ctx context.Context, r request) (_ *answer, err error) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	quiet := time.AfterFunc(c.silence, func() { cancel(errSilent) })
	defer quiet.Stop()
	defer func() {
		// The error itself says only that the request was ended.
		if err != nil && context.Cause(ctx) == errSilent {
			err = errSilent
		}
	}()
	req, err := http.NewRequestWithContext(ctx, r.method, c.Host+r.target, nil)
	if err != nil {
		return nil, err
	}
	if r.size > 0 {
		req.ContentLength = r.size
		// A connection can turn out to be dead before anything went over it, and then this is asked for again.
		req.GetBody = func() (io.ReadCloser, error) {
			// What goes out is a sign of life as well.
			return io.NopCloser(&noticed{io.NewSectionReader(r.body, 0, r.size), func() { quiet.Reset(c.silence) }}), nil
		}
		req.Body, _ = req.GetBody()
	}
	cookie, err := c.sessions.Cookie(c.Host)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Cookie", cookie)
	req.Header.Set("User-Agent", c.agent)
	// Asks for the file itself. Without it the server may run a page instead of sending it.
	req.Header.Set("Translate", "f")
	for k, v := range r.header {
		req.Header.Set(k, v)
	}
	began := time.Now()
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	c.clock(resp.Header.Get("Date"), began)
	data := io.Reader(&noticed{resp.Body, func() { quiet.Reset(c.silence) }})
	c.keepRenewed(cookie, resp)
	// Files have an ETag, and all else that is asked for here is no HTML. This is the sign-in page,
	// sent as if it were the answer, and it must never pass for what is in a file.
	if resp.StatusCode == http.StatusOK && resp.Header.Get("ETag") == "" && strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") {
		return &answer{http.StatusUnauthorized, resp.Header, nil, cookie}, nil
	}
	// Whoever asked for a part of a file gets that much. Of anything else, more than this is no
	// answer: a folder with 100,000 files in it takes about a third.
	most := int64(largest)
	if r.want != nil {
		most = r.want.n
		// A server may ignore the range and send the whole file. The part is cut out of it then,
		// and the rest is left unread.
		if resp.StatusCode == http.StatusOK {
			_, err := io.CopyN(io.Discard, data, r.want.off)
			if errors.Is(err, io.EOF) {
				// The file ends before the part. A server that knows ranges says it like this.
				return &answer{http.StatusRequestedRangeNotSatisfiable, resp.Header, nil, cookie}, nil
			}
			if err != nil {
				return nil, err
			}
		}
	}
	// Room for all of it at once. Growing on the way takes twice the memory, and keeps more than it needs.
	room := bytes.NewBuffer(make([]byte, 0, max(0, min(resp.ContentLength, most))+bytes.MinRead))
	if _, err := room.ReadFrom(io.LimitReader(data, most+1)); err != nil {
		return nil, err
	}
	all := room.Bytes()
	if int64(len(all)) > most {
		if r.want == nil {
			return nil, errTooLong
		}
		all = all[:most]
	}
	return &answer{resp.StatusCode, resp.Header, all, cookie}, nil
}

// noticed tells of everything that comes out of an answer.
type noticed struct {
	io.Reader
	tell func()
}

func (h *noticed) Read(p []byte) (int, error) {
	n, err := h.Reader.Read(p)
	if n > 0 {
		h.tell()
	}
	return n, err
}

// keepRenewed saves the sign-in cookies that came with an answer.
func (c *Server) keepRenewed(sent string, resp *http.Response) {
	// A refusal may clear the cookies, and clearing them here would hide a sign-in that still works.
	if resp.StatusCode >= 400 {
		return
	}
	fresh := map[string]string{}
	for _, k := range resp.Cookies() {
		if k.Name == "FedAuth" || k.Name == "rtFa" {
			fresh[k.Name] = k.Value
		}
	}
	if len(fresh) > 0 {
		// When it cannot be saved, the old cookie goes on working until it expires.
		_ = c.sessions.renew(c.Host, sent, fresh)
	}
}

// longestPause is after how long the server is asked again in any case. SharePoint itself names minutes. Something on the way can
// name years, and nobody would find out why the drive is silent.
const longestPause = time.Hour

// beQuiet notes how long the server wants no requests. It counts for all of them: requests sent
// during the pause are refused and still counted, which makes the pause longer.
func (c *Server) beQuiet(retryAfter string, try int) {
	wait := time.Duration(2<<try) * time.Second
	if s, err := strconv.Atoi(retryAfter); err == nil && s >= 0 {
		wait = time.Duration(min(s, int(longestPause/time.Second))) * time.Second
	} else if at, err := http.ParseTime(retryAfter); err == nil {
		// The standard allows a time of day as well, and what stands between may write one.
		wait = min(time.Until(at), longestPause)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if until := time.Now().Add(wait); until.After(c.quietUntil) {
		c.quietUntil = until
	}
	// Without a time it is trouble of the server's own, and has nothing to do with how many requests there were.
	if retryAfter != "" {
		c.pace.rest(c.quietUntil)
	}
}

// Pause means that the server is there and wants no requests for a while.
type Pause struct{ For time.Duration }

func (p *Pause) Error() string {
	return fmt.Sprintf("the server wants no requests for %s", p.For.Round(time.Second))
}

// turn waits until a request may go out. file is whether it is for what is in a file.
func (c *Server) turn(ctx context.Context, file bool) error {
	// In a long pause it fails at once, and takes nothing from those that come afterwards.
	if err := c.waitForQuiet(ctx); err != nil {
		return err
	}
	if err := c.pace.turn(ctx, file, func() bool { return drive.Yields(ctx) }); err != nil {
		return err
	}
	// The server can have asked for a pause while this one waited for its turn.
	return c.waitForQuiet(ctx)
}

// waitForQuiet waits until the server takes requests again, unless that is too long.
func (c *Server) waitForQuiet(ctx context.Context) error {
	// Another request can be told of a longer pause while this one waits.
	for {
		wait := c.Resting()
		if wait > longestWait {
			return errors.Join(drive.ErrOffline, &Pause{wait})
		}
		if err := sleep(ctx, wait); err != nil || wait == 0 {
			return err
		}
	}
}

// sleep waits, or ends early with the context.
func sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// failure turns a status that is not the wanted one into an error the drive knows. SharePoint
// answers 403 both to an expired sign-in and to a folder that is closed to this person, so a
// refusal is looked into with a question that every signed-in person gets an answer to.
func (c *Server) failure(ctx context.Context, got *answer, web string) error {
	switch status := got.status; {
	case status == http.StatusNotFound:
		return drive.ErrNotFound
	case refusal(got):
		in, err := c.stillIn(ctx, web)
		if now, no := c.sessions.Cookie(c.Host); err == nil && in && no == nil && now != got.cookie {
			// It went out with the sign-in before this one, and says nothing about the folder.
			return drive.ErrSignedOut
		}
		if err == nil && in {
			return drive.ErrDenied
		}
		if err == nil {
			err = drive.ErrSignedOut
		}
		c.note(nil, err)
		return err
	default:
		return fmt.Errorf("the server answered HTTP %d", status)
	}
}

// refusal says whether an answer is one that an expired sign-in gets. 3xx leads to the sign-in
// page, and that page can also come at once in place of what was asked for.
func refusal(got *answer) bool {
	return got.status == http.StatusUnauthorized || got.status == http.StatusForbidden || got.status >= 300 && got.status < 400
}

// stillIn is signedIn for a request that was refused. A program that goes through a closed folder
// brings many refusals at once, and one question answers all of them.
func (c *Server) stillIn(ctx context.Context, web string) (bool, error) {
	since := time.Now()
	for _, door := range []chan struct{}{c.asking, c.slots} {
		select {
		case door <- struct{}{}:
			defer func() { <-door }()
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}
	cookie, err := c.sessions.Cookie(c.Host)
	if err != nil {
		return false, nil
	}
	if a := c.answer; a.cookie == cookie && a.web == web && a.at.After(since) {
		return a.in, a.err
	}
	in, err := c.signedIn(ctx, web)
	// A failure counts for the others too. Each would find out the same, one after the other, and wait as
	// long for it. That this program is gone is no answer for them.
	if ctx.Err() == nil {
		c.answer = finding{cookie, web, in, err, time.Now()}
	}
	return in, err
}

// signedIn finds out whether the cookie works, and notes it. Without a clear answer it fails, and
// nobody is called signed out on a guess.
func (c *Server) signedIn(ctx context.Context, web string) (bool, error) {
	cookie, err := c.sessions.Cookie(c.Host)
	if err != nil {
		return false, nil
	}
	in := false
	// The site first. It may be closed to this person by now, and the search is open to everyone.
	for _, q := range []string{web + "/_api/web/currentuser?$select=Title", "/_api/search/query?querytext='a'&rowlimit=1"} {
		if err := c.turn(ctx, false); err != nil {
			return false, err
		}
		got, err := c.once(ctx, request{method: http.MethodGet, target: q, header: map[string]string{"Accept": asJSON}})
		if err != nil {
			return false, errors.Join(drive.ErrOffline, err)
		}
		if got.status == http.StatusTooManyRequests || got.status == http.StatusServiceUnavailable {
			c.beQuiet(got.header.Get("Retry-After"), 0)
		}
		if got.status >= 500 || got.status == http.StatusTooManyRequests || got.status == http.StatusRequestTimeout {
			return false, errors.Join(drive.ErrOffline, fmt.Errorf("the server answered HTTP %d", got.status))
		}
		if in = !refusal(got); in {
			break
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.asked = true
	if !in {
		c.refused, c.refusedAt = cookie, time.Now()
	} else if c.refused == cookie {
		c.refused = ""
	}
	return in, nil
}

// Files is one library on a server, as the drive wants it.
type Files struct {
	server *Server
	// root is the decoded path of the library on the server.
	root string
	// web is the address of its site on the server, already escaped.
	web string
	// stuck are the files with a read that failed and is tried again, and why.
	mu    sync.Mutex
	stuck map[string]*stuck
	// open are the folders in which something may be changed, and deleting those in which something may be deleted and moved too.
	// thrown are the numbers in the recycle bin of what went there from here, with the paths. mu guards them too.
	open, deleting []string
	thrown         map[string]string
	// digest is the token of the REST interface, and digestAt is when it was made. Whoever has put something into tokens has both.
	tokens   chan struct{}
	digest   string
	digestAt time.Time
}

// stuck is a file that waits for the server. of is how many reads do.
type stuck struct {
	of  int
	why error
}

// Trouble says why a read of a file waits for the server to come back or for a sign-in, or nil if none does.
func (l *Files) Trouble(file string) error {
	// It asked for a pause, and that has an end.
	if l.server.Resting() > 0 {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if s := l.stuck[file]; s != nil {
		return s.why
	}
	return nil
}

// Files returns a library for reading. web is the path of the site that it is in.
func (c *Server) Files(root, web string) *Files {
	return &Files{server: c, root: root, web: escape(strings.TrimRight(web, "/")), stuck: map[string]*stuck{}, tokens: make(chan struct{}, 1)}
}

var (
	errTooLong = errors.New("the server sent more than an answer can have")
	errSilent  = errors.New("the server took the request and sent nothing")
	// errOdd means that something on the way seems to have answered, such as a proxy that inspects what goes out.
	errOdd = errors.New("the answer does not seem to come from SharePoint")
)

// question asks for the four things a file manager shows, and for what Windows would hide.
const question = `<?xml version="1.0" encoding="utf-8"?><propfind xmlns="DAV:"><prop>` +
	`<resourcetype/><getcontentlength/><getlastmodified/><getetag/>` +
	`<Win32FileAttributes xmlns="urn:schemas-microsoft-com:"/></prop></propfind>`

// largestFile is four times what SharePoint takes. A size beyond it is a mistake.
const largestFile = 1 << 40

// hidden is the bit of the attributes of Windows for what is not shown.
const hidden = 0x2

// multistatus is the part of a WebDAV listing that is used.
type multistatus struct {
	Responses []described `xml:"DAV: response"`
}

// described is a file or a folder in one.
type described struct {
	Href  string `xml:"DAV: href"`
	Props []struct {
		Folder   *struct{} `xml:"DAV: prop>resourcetype>collection"`
		Size     int64     `xml:"DAV: prop>getcontentlength"`
		Modified string    `xml:"DAV: prop>getlastmodified"`
		ETag     string    `xml:"DAV: prop>getetag"`
		// Attributes is a number in hexadecimal digits. It has a namespace of its own, which a
		// path like this one cannot say, so none is asked for.
		Attributes string `xml:"prop>Win32FileAttributes"`
	} `xml:"DAV: propstat"`
}

// entry returns what is said about it, and its attributes.
func (r described) entry(p string) (e drive.Entry, attributes uint64) {
	e.Name = path.Base(p)
	// Found and missing properties come in blocks of their own, and the missing ones are empty.
	for _, props := range r.Props {
		e.Folder = e.Folder || props.Folder != nil
		e.Size = max(e.Size, props.Size)
		if t, err := http.ParseTime(props.Modified); err == nil {
			e.Modified = t
		}
		if props.ETag != "" {
			e.ETag = props.ETag
		}
		if n, err := strconv.ParseUint(props.Attributes, 16, 32); err == nil {
			attributes |= n
		}
	}
	return e, attributes
}

// List returns what is in a folder. The path is from the library's root, and "" is the root.
func (l *Files) List(ctx context.Context, folder string) ([]drive.Entry, error) {
	all, err := l.list(ctx, folder)
	if errors.Is(err, drive.ErrSignedOut) && l.server.helped(ctx) {
		return l.list(ctx, folder)
	}
	return all, err
}

// propfind asks for what a path leads to, and with depth 1 for what is in that folder.
func (l *Files) propfind(ctx context.Context, at, depth string) (list multistatus, err error) {
	r := request{method: "PROPFIND", target: escape(at), header: map[string]string{"Depth": depth, "Content-Type": "text/xml; charset=utf-8"}}
	r.body, r.size = text(question)
	got, err := l.server.ask(ctx, r)
	if err != nil {
		return list, err
	}
	if got.status != http.StatusMultiStatus {
		return list, l.server.failure(ctx, got, l.web)
	}
	if err := xml.NewDecoder(bytes.NewReader(got.body)).Decode(&list); err != nil {
		return list, fmt.Errorf("the listing cannot be read: %w", err)
	}
	return list, nil
}

func (l *Files) list(ctx context.Context, folder string) ([]drive.Entry, error) {
	at := path.Join(l.root, folder)
	list, err := l.propfind(ctx, at, "1")
	if err != nil {
		return nil, err
	}
	entries, about := make([]drive.Entry, 0, len(list.Responses)), false
	for _, r := range list.Responses {
		p := hrefPath(r.Href)
		about = about || strings.EqualFold(p, at) || strings.EqualFold(path.Dir(p), at)
		// The folder itself is in its own listing. SharePoint takes names without regard to case
		// and answers in the case it stores, so the address given by hand may differ in it.
		if !strings.EqualFold(path.Dir(p), at) {
			// A file is alone in its own listing, and is no folder.
			if strings.EqualFold(p, at) {
				self, _ := r.entry(p)
				if !self.Folder && len(list.Responses) == 1 {
					return nil, drive.ErrNotFolder
				}
				if self.Folder && self.ETag != "" {
					entries = append(entries, drive.Entry{Name: ".", Folder: true, ETag: self.ETag})
				}
			}
			continue
		}
		e, attributes := r.entry(p)
		// Every library has a folder "Forms" with its own pages, marked like this. The web does not
		// show it, and most of what is in it cannot be read.
		if e.Folder && attributes&hidden != 0 || e.Size > largestFile {
			continue
		}
		entries = append(entries, e)
	}
	if !about {
		// The folder itself is always there. Without it this is no empty folder, and all files in it would seem to be gone.
		return nil, errOdd
	}
	return entries, nil
}

// hrefPath returns the decoded path of an address in a listing. SharePoint leaves '[', ']' and
// letters outside ASCII as they are, which the standard does not allow and which strict readers
// drop without a word. So it is taken apart as text and not as a URL.
func hrefPath(href string) string {
	if _, rest, found := strings.Cut(href, "://"); found {
		_, p, _ := strings.Cut(rest, "/")
		href = "/" + p
	}
	if p, err := url.PathUnescape(href); err == nil {
		href = p
	}
	return path.Clean(href)
}

// Read returns n bytes of a file from off on, and which version of the file they are from. While
// nobody is signed in, or the network is gone, it waits for a while: a program in the middle of a
// file then goes on after that, where an error would have ended it.
func (l *Files) Read(ctx context.Context, file string, off, n int64) ([]byte, drive.Version, error) {
	helps, noted := 0, false
	// waits notes that this one does not go on, and why.
	waits := func(why error) {
		if !noted && why == nil {
			return
		}
		l.mu.Lock()
		defer l.mu.Unlock()
		s := l.stuck[file]
		if s == nil {
			s = &stuck{}
			l.stuck[file] = s
		}
		switch {
		case why == nil:
			if s.of--; s.of == 0 {
				delete(l.stuck, file)
			}
		case noted:
			s.why = why
		default:
			s.of, s.why, noted = s.of+1, why, true
		}
	}
	defer waits(nil)
	for until := time.Now().Add(Patience); ; {
		data, v, err := l.read(ctx, file, off, n)
		if errors.Is(err, drive.ErrSignedOut) {
			waits(drive.ErrSignedOut)
		} else if errors.Is(err, drive.ErrOffline) {
			waits(drive.ErrOffline)
		}
		// Not for ever: a server can take a sign-in and still refuse this.
		if errors.Is(err, drive.ErrSignedOut) && helps < 3 && l.server.helped(ctx) {
			helps++
			continue
		}
		if errors.Is(err, drive.ErrSignedOut) && l.server.Alone != nil && l.server.Alone() {
			return data, v, err
		}
		// How long the server has been away counts, and not how long this program waits: the next
		// one, and the next file, would each wait as long again.
		if !errors.Is(err, drive.ErrSignedOut) && !errors.Is(err, drive.ErrOffline) || time.Now().After(until) || l.server.lost() {
			return data, v, err
		}
		if err := sleep(ctx, time.Second); err != nil {
			return nil, v, err
		}
	}
}

func (l *Files) read(ctx context.Context, file string, off, n int64) ([]byte, drive.Version, error) {
	got, err := l.server.ask(ctx, request{method: http.MethodGet, target: escape(path.Join(l.root, file)),
		header: map[string]string{"Range": fmt.Sprintf("bytes=%d-%d", off, off+n-1)}, want: &span{off, n}})
	if err != nil {
		return nil, drive.Version{}, err
	}
	v := drive.Version{ETag: got.header.Get("ETag"), Size: -1}
	switch got.status {
	case http.StatusPartialContent:
		// "bytes 0-99/1234" ends with the size of the whole file.
		part, size, _ := strings.Cut(got.header.Get("Content-Range"), "/")
		// Another part than the one that was asked for would end up in the wrong place.
		if from, _, _ := strings.Cut(strings.TrimPrefix(part, "bytes "), "-"); from != strconv.FormatInt(off, 10) {
			return nil, v, fmt.Errorf("the server sent another part of the file (%s)", got.header.Get("Content-Range"))
		}
		if s, err := strconv.ParseInt(size, 10, 64); err == nil {
			v.Size = s
		}
	case http.StatusOK:
		if s, err := strconv.ParseInt(got.header.Get("Content-Length"), 10, 64); err == nil {
			v.Size = s
		}
	case http.StatusRequestedRangeNotSatisfiable:
		// The file is shorter now than its listing said.
		return nil, v, drive.ErrChanged
	default:
		return nil, v, l.server.failure(ctx, got, l.web)
	}
	return got.body, v, nil
}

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
	// tries is how often a request that can be repeated goes out before it fails.
	tries = 4
	// longestWait is how long a program that reads a file is kept waiting when the server asks
	// for a pause. Beyond it the read fails, so that the program does not look frozen.
	longestWait = 30 * time.Second
	// perTry ends a try whose connection went silent, as it does after the machine slept.
	perTry = 60 * time.Second
	// largest is how long an answer may be that is not a file.
	largest = 128 << 20
)

// Patience is how long a read waits for somebody to sign in, or for the network to come back.
// Tests shorten it.
var Patience = 2 * time.Minute

// Server is one SharePoint server. All requests to it pass through here, those of every library on
// it too, because the server counts them for the person and not for the library. It knows no
// request that changes anything.
type Server struct {
	// Host is the scheme and the server, such as https://contoso.sharepoint.com.
	Host     string
	sessions *Sessions
	agent    string
	http     *http.Client
	// slots has room for atOnce requests.
	slots chan struct{}

	// mu guards the fields below.
	mu sync.Mutex
	// quietUntil is the time before which the server wants no more requests.
	quietUntil time.Time
	// refused is the cookie that no longer works, or "" while the sign-in is good.
	refused string
	// silent is whether the last request got no answer at all.
	silent bool
}

// NewServer makes the way to a server. The version goes into the name it gives the server.
func NewServer(host string, s *Sessions, version string) *Server {
	transport := http.DefaultTransport.(*http.Transport).Clone()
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
		agent: "NONISV|spoondrive|spoondrive/" + version,
		slots: make(chan struct{}, atOnce),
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

// SignedIn is told when somebody signed in. The server may have given out the same cookie again,
// and what was noted about it no longer counts.
func (c *Server) SignedIn() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.refused = ""
}

// Offline says whether the last request got no answer.
func (c *Server) Offline() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.silent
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
}

// span is the part of a file that is wanted.
type span struct{ off, n int64 }

// ask sends one request and repeats it while that can help.
func (c *Server) ask(ctx context.Context, method, target string, header map[string]string, body string, want *span) (*answer, error) {
	// The promise to change nothing is kept here, where every request passes.
	if method != http.MethodGet && method != "PROPFIND" {
		return nil, fmt.Errorf("%s is not a reading request", method)
	}
	select {
	case c.slots <- struct{}{}:
		defer func() { <-c.slots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	c.mu.Lock()
	refused := c.refused
	c.mu.Unlock()
	// Asking again with a cookie that was refused brings the same answer, and many refusals look
	// like an attack to the server.
	if cookie, err := c.sessions.Cookie(c.Host); err != nil || cookie == refused {
		return nil, drive.ErrSignedOut
	}
	var last error
	for try := range tries {
		if err := c.waitForQuiet(ctx); err != nil {
			return nil, err
		}
		got, err := c.once(ctx, method, target, header, body, want)
		c.heard(err == nil || ctx.Err() != nil)
		switch {
		case ctx.Err() != nil:
			return nil, ctx.Err()
		case errors.Is(err, ErrNoSession):
			return nil, drive.ErrSignedOut
		case errors.Is(err, errTooLong):
			// It would be as long the next time.
			return nil, err
		case err != nil:
			// The connection broke. Half a second, then a second, and so on.
			last = err
			if err := sleep(ctx, time.Duration(try+1)*500*time.Millisecond); err != nil {
				return nil, err
			}
			continue
		case got.status == http.StatusTooManyRequests || got.status == http.StatusServiceUnavailable:
			last = fmt.Errorf("the server is busy (HTTP %d)", got.status)
			c.beQuiet(got.header.Get("Retry-After"), try)
			continue
		}
		return got, nil
	}
	return nil, errors.Join(drive.ErrOffline, last)
}

// heard notes whether the server answered.
func (c *Server) heard(answered bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.silent = !answered
}

// once sends a request a single time.
func (c *Server) once(ctx context.Context, method, target string, header map[string]string, body string, want *span) (*answer, error) {
	ctx, cancel := context.WithTimeout(ctx, perTry)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, c.Host+target, strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	cookie, err := c.sessions.Cookie(c.Host)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Cookie", cookie)
	req.Header.Set("User-Agent", c.agent)
	// Asks for the file itself. Without it the server may run a page instead of sending it.
	req.Header.Set("Translate", "f")
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	c.keepRenewed(cookie, resp)
	// Files have an ETag, and all else that is asked for here is no HTML. This is the sign-in page,
	// sent as if it were the answer, and it must never pass for what is in a file.
	if resp.StatusCode == http.StatusOK && resp.Header.Get("ETag") == "" && strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") {
		return &answer{http.StatusUnauthorized, resp.Header, nil}, nil
	}
	// Whoever asked for a part of a file gets that much. Of anything else, more than this is no
	// answer: a folder with 100,000 files in it takes about a third.
	most := int64(largest)
	if want != nil {
		most = want.n
		// A server may ignore the range and send the whole file. The part is cut out of it then,
		// and the rest is left unread.
		if resp.StatusCode == http.StatusOK {
			if _, err := io.CopyN(io.Discard, resp.Body, want.off); err != nil {
				return nil, err
			}
		}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, most+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > most {
		if want == nil {
			return nil, errTooLong
		}
		data = data[:most]
	}
	return &answer{resp.StatusCode, resp.Header, data}, nil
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

// beQuiet notes how long the server wants no requests. It counts for all of them: requests sent
// during the pause are refused and still counted, which makes the pause longer.
func (c *Server) beQuiet(retryAfter string, try int) {
	wait := time.Duration(2<<try) * time.Second
	if s, err := strconv.Atoi(retryAfter); err == nil && s >= 0 {
		wait = time.Duration(s) * time.Second
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if until := time.Now().Add(wait); until.After(c.quietUntil) {
		c.quietUntil = until
	}
}

// waitForQuiet waits until the server takes requests again, unless that is too long.
func (c *Server) waitForQuiet(ctx context.Context) error {
	c.mu.Lock()
	wait := time.Until(c.quietUntil)
	c.mu.Unlock()
	if wait > longestWait {
		return errors.Join(drive.ErrOffline, fmt.Errorf("the server wants no requests for %s", wait.Round(time.Second)))
	}
	return sleep(ctx, wait)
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
		if c.stillSignedIn(ctx, web) {
			return drive.ErrDenied
		}
		return drive.ErrSignedOut
	default:
		return fmt.Errorf("the server answered HTTP %d", status)
	}
}

// refusal says whether an answer is one that an expired sign-in gets. 3xx leads to the sign-in
// page, and that page can also come at once in place of what was asked for.
func refusal(got *answer) bool {
	return got.status == http.StatusUnauthorized || got.status == http.StatusForbidden || got.status >= 300 && got.status < 400
}

// stillSignedIn finds out whether the cookie works, and notes it when it does not.
func (c *Server) stillSignedIn(ctx context.Context, web string) bool {
	cookie, err := c.sessions.Cookie(c.Host)
	if err != nil {
		return false
	}
	// The site first. It may be closed to this person by now, and the search is open to everyone.
	for _, q := range []string{web + "/_api/web/currentuser?$select=Title", "/_api/search/query?querytext='a'&rowlimit=1"} {
		got, err := c.once(ctx, http.MethodGet, q, map[string]string{"Accept": asJSON}, "", nil)
		// Without an answer nothing is known, and a sign-in is not called expired on a guess.
		if err != nil || !refusal(got) {
			return true
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.refused = cookie
	return false
}

// Files is one library on a server, as the drive wants it.
type Files struct {
	server *Server
	// root is the decoded path of the library on the server.
	root string
	// web is the address of its site on the server, already escaped.
	web string
}

// Files returns a library for reading. web is the path of the site that it is in.
func (c *Server) Files(root, web string) *Files {
	return &Files{server: c, root: root, web: escape(strings.TrimRight(web, "/"))}
}

var errTooLong = errors.New("the server sent more than an answer can have")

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
	Responses []struct {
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
	} `xml:"DAV: response"`
}

// List returns what is in a folder. The path is from the library's root, and "" is the root.
func (l *Files) List(ctx context.Context, folder string) ([]drive.Entry, error) {
	at := path.Join(l.root, folder)
	got, err := l.server.ask(ctx, "PROPFIND", escape(at), map[string]string{"Depth": "1", "Content-Type": "text/xml; charset=utf-8"}, question, nil)
	if err != nil {
		return nil, err
	}
	if got.status != http.StatusMultiStatus {
		return nil, l.server.failure(ctx, got, l.web)
	}
	var list multistatus
	if err := xml.NewDecoder(bytes.NewReader(got.body)).Decode(&list); err != nil {
		return nil, fmt.Errorf("the listing cannot be read: %w", err)
	}
	entries := make([]drive.Entry, 0, len(list.Responses))
	for _, r := range list.Responses {
		p := hrefPath(r.Href)
		// The folder itself is in its own listing. SharePoint takes names without regard to case
		// and answers in the case it stores, so the address given by hand may differ in it.
		if !strings.EqualFold(path.Dir(p), at) {
			continue
		}
		e, attributes := drive.Entry{Name: path.Base(p)}, uint64(0)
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
		// Every library has a folder "Forms" with its own pages, marked like this. The web does not
		// show it, and most of what is in it cannot be read.
		if e.Folder && attributes&hidden != 0 || e.Size > largestFile {
			continue
		}
		entries = append(entries, e)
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
	for until := time.Now().Add(Patience); ; {
		data, v, err := l.read(ctx, file, off, n)
		if !errors.Is(err, drive.ErrSignedOut) && !errors.Is(err, drive.ErrOffline) || time.Now().After(until) {
			return data, v, err
		}
		if err := sleep(ctx, time.Second); err != nil {
			return nil, v, err
		}
	}
}

func (l *Files) read(ctx context.Context, file string, off, n int64) ([]byte, drive.Version, error) {
	got, err := l.server.ask(ctx, http.MethodGet, escape(path.Join(l.root, file)),
		map[string]string{"Range": fmt.Sprintf("bytes=%d-%d", off, off+n-1)}, "", &span{off, n})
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

package sharepoint

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"regexp"
	"strings"
	"sync"
	"unicode/utf16"

	"github.com/kanggu12/spoondrive/internal/place"
)

// ErrNoSession means that nobody has signed in to the server yet.
var ErrNoSession = errors.New("not signed in")

// Sessions keeps the sign-in cookies, one line of them per server, in a file only its owner reads.
type Sessions struct {
	// Path is the file. Without one the cookies stay in this process, as while a sign-in is tried.
	Path string
	// mu keeps two requests of this process from writing at once.
	mu   sync.Mutex
	held map[string]string
}

// read returns what the file holds. A file that is not there holds nothing.
func (s *Sessions) read() (map[string]string, error) {
	all := map[string]string{}
	if s.Path == "" {
		maps.Copy(all, s.held)
		return all, nil
	}
	data, err := os.ReadFile(s.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return all, nil
	}
	if err != nil {
		return nil, err
	}
	if json.Unmarshal(data, &all) != nil {
		return nil, errDamaged
	}
	return all, nil
}

// errDamaged means that the file says nothing that can be read. The next sign-in makes a new one.
var errDamaged = errors.New("the file with the sign-ins is damaged")

// change reads the sign-ins, lets f change them, and writes them when f says so. A command and
// the service may do this at the same time, and neither may undo what the other wrote.
func (s *Sessions) change(f func(all map[string]string) bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	do := func() error {
		all, err := s.read()
		if errors.Is(err, errDamaged) {
			all, err = map[string]string{}, nil
		}
		if err != nil || !f(all) {
			return err
		}
		return s.write(all)
	}
	if s.Path == "" {
		return do()
	}
	return place.Locked(s.Path+".lock", do)
}

// write keeps all cookies in place of those before. mu is held.
func (s *Sessions) write(all map[string]string) error {
	if s.Path == "" {
		s.held = all
		return nil
	}
	data, err := json.Marshal(all)
	if err != nil {
		return err
	}
	return place.Write(s.Path, data)
}

// Cookie returns the cookies for a server. It reads the file each time: a sign-in made while a
// library is mounted then counts from the next request, without mounting again.
func (s *Sessions) Cookie(host string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.read()
	if err != nil {
		return "", err
	}
	if all[host] == "" {
		return "", ErrNoSession
	}
	return all[host], nil
}

// Save keeps the cookies for a server. An empty text forgets them.
func (s *Sessions) Save(host, cookie string) error {
	return s.change(func(all map[string]string) bool {
		if cookie == "" {
			delete(all, host)
		} else {
			all[host] = cookie
		}
		return true
	})
}

// Replace puts a new sign-in in the place of one that has ended, and says whether it did. Somebody can have
// signed in or out meanwhile, and that counts more.
func (s *Sessions) Replace(host, ended, cookie string) (bool, error) {
	done := false
	err := s.change(func(all map[string]string) bool {
		if done = all[host] == ended; done {
			all[host] = cookie
		}
		return done
	})
	return done && err == nil, err
}

// Clear forgets all sign-ins.
func (s *Sessions) Clear() error {
	return s.change(func(all map[string]string) bool {
		clear(all)
		return true
	})
}

// renew puts in the cookies that the server sent in place of old ones, as a browser does.
func (s *Sessions) renew(host, sent string, fresh map[string]string) error {
	parts := strings.Split(sent, "; ")
	for i, part := range parts {
		name, _, _ := strings.Cut(part, "=")
		if value := fresh[name]; value != "" {
			parts[i] = name + "=" + value
		}
	}
	now := strings.Join(parts, "; ")
	// Most answers repeat the cookie they were sent, and then the file stays as it is.
	if now == sent {
		return nil
	}
	return s.change(func(all map[string]string) bool {
		// Someone signed in again while this request was under way, and that sign-in is newer.
		if all[host] != sent {
			return false
		}
		all[host] = now
		return true
	})
}

var (
	// named finds the two sign-in cookies in a header or a copied request. The second form is that of
	// a request copied for PowerShell.
	named = regexp.MustCompile(`\b(FedAuth|rtFa)(?:=|"\s*,\s*")([A-Za-z0-9+/=%_.\-]+)`)
	// to finds the server that a copied request went to. Further addresses follow in its headers.
	to = regexp.MustCompile(`(?s)^\s*(?:curl\s[^:]*?|.*?-Uri\s+)?['"]?(https?://[^\s'"/?#]+)`)
	// before finds the server in what Written made, when something else is in front of it.
	before = regexp.MustCompile(`(https?://[^\s'"/?#]+) FedAuth=`)
	// bare is the value of FedAuth copied on its own. It is Base64 of a text that starts with a
	// byte order mark, hence the same four letters each time.
	bare = regexp.MustCompile(`^77u/[A-Za-z0-9+/=%]{100,}$`)
)

// CookieFrom finds the sign-in cookies in a text, and the server that they are for when the text says
// so. It is a request that was copied from a browser, a Cookie header, the value of FedAuth alone,
// or what Written made.
func CookieFrom(text string) (cookie, host string, err error) {
	text = decoded(text)
	// A request copied for the command line of Windows has these in front of every sign, and none of
	// what is looked for here has one of its own.
	text = strings.ReplaceAll(text, "^", "")
	found := map[string]string{}
	for _, m := range named.FindAllStringSubmatch(text, -1) {
		found[m[1]] = m[2]
	}
	// Copying a long value can put line breaks and quotes into it.
	value := strings.Trim(strings.Join(strings.Fields(text), ""), `'"`)
	if len(found) == 0 && bare.MatchString(value) {
		found["FedAuth"] = value
	}
	if found["FedAuth"] == "" {
		return "", "", ErrNotInIt
	}
	m := before.FindStringSubmatch(text)
	if m == nil {
		m = to.FindStringSubmatch(text)
	}
	if m != nil {
		// What is no server is no reason to refuse the cookies.
		host, _ = ParseHost(m[1])
	}
	cookie = "FedAuth=" + found["FedAuth"]
	if found["rtFa"] != "" {
		cookie += "; rtFa=" + found["rtFa"]
	}
	return cookie, host, nil
}

// decoded undoes what the PowerShell of Windows does to a text that it writes to a file: two bytes
// for every letter, and a mark in front.
func decoded(text string) string {
	var order binary.ByteOrder
	switch {
	case strings.HasPrefix(text, "\xff\xfe"):
		order = binary.LittleEndian
	case strings.HasPrefix(text, "\xfe\xff"):
		order = binary.BigEndian
	default:
		return strings.TrimPrefix(text, "\ufeff")
	}
	var units []uint16
	for b := []byte(text[2:]); len(b) > 1; b = b[2:] {
		units = append(units, order.Uint16(b))
	}
	return string(utf16.Decode(units))
}

// ErrNotInIt means that a text has no sign-in.
var ErrNotInIt = errors.New("there is no sign-in to SharePoint in this text")

// Written puts a sign-in into one line for CookieFrom on another computer.
func Written(host, cookie string) string { return host + " " + cookie + "\n" }

package sharepoint

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/kanggu12/spoondrive/internal/place"
	"github.com/kanggu12/spoondrive/internal/system"
)

// ErrNoSession means that nobody has signed in to the server yet.
var ErrNoSession = errors.New("not signed in")

// Sessions keeps the sign-in cookies, one line of them per server, in a file only its owner reads. On Windows they are locked in it.
type Sessions struct {
	// Path is the file. Without one the cookies stay in this process, as while a sign-in is tried.
	Path string
	// mu keeps two requests of this process from writing at once.
	mu   sync.Mutex
	held map[string]string
	// was is what the file had in it the last time, and had what that means. open says that something in it was not locked.
	was  []byte
	had  map[string]string
	open bool
	// stuck is what the file had in it when Windows did not unlock it, and nil when it did.
	stuck []byte
}

// locked is the name under which the file of Windows has all sign-ins together, as nobody but the person can read them. No server is
// called that. A spoondrive from before 0.12 finds no server that it knows in such a file, and asks for a sign-in.
const locked = "locked"

// Tests on other systems put something in the place of these.
var (
	locks  = system.Locks
	lockup = system.Lockup
	unlock = system.Unlock
)

// read returns what the file holds. A file that is not there holds nothing.
func (s *Sessions) read() (map[string]string, error) {
	all := map[string]string{}
	if s.Path == "" {
		maps.Copy(all, s.held)
		return all, nil
	}
	data, err := system.ReadFile(s.Path)
	if errors.Is(err, fs.ErrNotExist) {
		s.was, s.had, s.open, s.stuck = nil, nil, false, nil
		return all, nil
	}
	if err != nil {
		return nil, err
	}
	// Each request asks, and to unlock takes a moment. The same bytes still mean the same.
	if s.had != nil && bytes.Equal(data, s.was) {
		s.stuck = nil
		maps.Copy(all, s.had)
		return all, nil
	}
	if json.Unmarshal(data, &all) != nil {
		s.stuck = nil
		return nil, errDamaged
	}
	inside, isLocked := all[locked]
	delete(all, locked)
	open := len(all) > 0
	if isLocked {
		before, err := inLock(inside)
		// Right after the start of the computer, Windows can need a moment for its keys. The first time that is worth waiting for.
		for until := time.Now().Add(unlocking); err != nil && !bytes.Equal(data, s.stuck) && time.Now().Before(until); {
			time.Sleep(unlocking / 20)
			before, err = inLock(inside)
		}
		if s.stuck = nil; err != nil {
			// It can still work the next time, and so nobody keeps this for the answer. What stands beside it counts meanwhile.
			s.was, s.had, s.open, s.stuck = nil, nil, open, data
			if !open {
				return nil, err
			}
			return all, nil
		}
		// An older spoondrive has put in what stands beside it, after that.
		maps.Copy(before, all)
		all = before
	}
	s.was, s.had, s.open = data, maps.Clone(all), open
	return all, nil
}

// unlocking is how long that may take.
const unlocking = time.Second

// inLock returns the sign-ins that lockup has locked.
func inLock(text string) (map[string]string, error) {
	all := map[string]string{}
	data, err := base64.StdEncoding.DecodeString(text)
	if err == nil {
		data, err = unlock(data)
	}
	if err != nil || json.Unmarshal(data, &all) != nil {
		return map[string]string{}, ErrLocked
	}
	return all, nil
}

// errDamaged means that the file says nothing that can be read. The next sign-in makes a new one.
var errDamaged = errors.New("the file with the sign-ins is damaged")

// ErrLocked means that Windows does not unlock the file: it is from another computer or another person, or an administrator has given this
// one a new password. The next sign-in makes a new one here too. Nobody has signed out on purpose.
var ErrLocked = fmt.Errorf("%w, because Windows does not unlock the sign-in from before", ErrNoSession)

// LockUp locks the sign-ins that a spoondrive from before 0.12 has written, where the system can do that.
func (s *Sessions) LockUp() error {
	if err := s.change(false, func(map[string]string) bool { return locks && s.open }); err != nil || !locks {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.read(); err == nil && s.open {
		return errors.New("only the permissions of their file keep the sign-ins from others, because Windows does not lock them")
	}
	return nil
}

// change reads the sign-ins, lets f change them, and writes them when f says so. A command and
// the service may do this at the same time, and neither may undo what the other wrote. What Windows does not unlock is lost with the next
// write, and anew is whether that is meant.
func (s *Sessions) change(anew bool, f func(all map[string]string) bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	do := func() error {
		all, err := s.read()
		if s.stuck != nil && !anew {
			return ErrLocked
		}
		if errors.Is(err, errDamaged) || errors.Is(err, ErrLocked) {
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
	if locks && len(all) > 0 {
		// Where Windows cannot do it, as for some people without a profile, the permissions of the file have to be enough.
		if inside, err := lockup(data); err == nil {
			if data, err = json.Marshal(map[string]string{locked: base64.StdEncoding.EncodeToString(inside)}); err != nil {
				return err
			}
		}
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
		if s.stuck != nil {
			// It can be among those that Windows does not unlock.
			return "", ErrLocked
		}
		return "", ErrNoSession
	}
	return all[host], nil
}

// Save keeps the cookies for a server. An empty text forgets them.
func (s *Sessions) Save(host, cookie string) error {
	return s.change(true, func(all map[string]string) bool {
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
	err := s.change(false, func(all map[string]string) bool {
		if done = all[host] == ended; done {
			all[host] = cookie
		}
		return done
	})
	return done && err == nil, err
}

// Clear forgets all sign-ins.
func (s *Sessions) Clear() error {
	return s.change(true, func(all map[string]string) bool {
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
	return s.change(false, func(all map[string]string) bool {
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

// oneLine is a line of Written, also with the end that Windows gives it.
var oneLine = regexp.MustCompile(`^\x{FEFF}?https?://[^\s/]+ FedAuth=[^\s;]+(; rtFa=\S+)?\r?\n$`)

// IsWritten says whether a line is all of a sign-in, and nothing has to follow it.
func IsWritten(line string) bool { return oneLine.MatchString(line) }

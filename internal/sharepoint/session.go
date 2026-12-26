package sharepoint

import (
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"regexp"
	"strings"
	"sync"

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
	return all, json.Unmarshal(data, &all)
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
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.read()
	if err != nil {
		return err
	}
	if cookie == "" {
		delete(all, host)
	} else {
		all[host] = cookie
	}
	return s.write(all)
}

// renew puts in the cookies that the server sent in place of old ones, as a browser does.
func (s *Sessions) renew(host, sent string, fresh map[string]string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.read()
	if err != nil {
		return err
	}
	// Someone signed in again while this request was under way, and that sign-in is newer.
	if all[host] != sent {
		return nil
	}
	parts := strings.Split(sent, "; ")
	for i, part := range parts {
		name, _, _ := strings.Cut(part, "=")
		if value := fresh[name]; value != "" {
			parts[i] = name + "=" + value
		}
	}
	all[host] = strings.Join(parts, "; ")
	// Most answers repeat the cookie they were sent, and then the file stays as it is.
	if all[host] == sent {
		return nil
	}
	return s.write(all)
}

var (
	// named finds the two sign-in cookies in a header or a copied request.
	named = regexp.MustCompile(`\b(FedAuth|rtFa)=([A-Za-z0-9+/=%_.\-]+)`)
	// bare is the value of FedAuth copied on its own. It is Base64 of a text that starts with a
	// byte order mark, hence the same four letters each time.
	bare = regexp.MustCompile(`^77u/[A-Za-z0-9+/=%]{100,}$`)
)

// CookieFrom finds the sign-in cookies in a text: a Cookie header, or the value of FedAuth alone.
func CookieFrom(text string) (string, error) {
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
		return "", errors.New("there is no FedAuth cookie in the text")
	}
	cookie := "FedAuth=" + found["FedAuth"]
	if found["rtFa"] != "" {
		cookie += "; rtFa=" + found["rtFa"]
	}
	return cookie, nil
}

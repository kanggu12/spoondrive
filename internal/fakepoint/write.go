package fakepoint

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// longest is how long the path of an address may be, as one reads it. What is behind the question mark does not count.
const longest = 401

// upload is a file that comes in pieces.
type upload struct {
	path string
	data []byte
}

// aStep is a request of the REST interface for one piece of a file.
var aStep = regexp.MustCompile(`^web/GetFileByServerRelativePath\(decodedurl='(.*)'\)/(StartUpload|ContinueUpload|FinishUpload)\(uploadId=guid'([0-9a-f-]{36})'(?:,fileOffset=(\d+))?\)$`)

// inline puts paths that stand behind the question mark of an address to where they belong.
func inline(r *http.Request, q string) string {
	before, after, is := strings.Cut(q, "(decodedurl=@f)")
	if !is {
		return q
	}
	after = strings.Replace(after, "(DecodedUrl=@t", "(DecodedUrl="+r.URL.Query().Get("@t"), 1)
	return before + "(decodedurl=" + r.URL.Query().Get("@f") + ")" + after
}

// Folder makes a folder with nothing in it.
func (s *Server) Folder(p string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.folder(p)
}

// folder makes a folder. The lock is held.
func (s *Server) folder(p string) {
	s.last++
	s.ids[p], s.made[p] = s.last, true
	s.changed[s.library(p)] = time.Now()
}

// Lock keeps a file from being changed, as when somebody has it open, or lets it go.
func (s *Server) Lock(p string, locked bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.locked[p] = locked
}

// Holder says who it is that has files open: the person who is signed in, somewhere else, or somebody with this name.
func (s *Server) Holder(name string, me bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.holder = (holder{11, name}); me {
		s.holder = holder{7, s.name}
	}
}

// holder is a person as the REST interface has it.
type holder struct {
	id   int
	name string
}

// Open has somebody open a file, or close it. One can see that, and the server lets go of the file all the same: the real one does
// when it is the same person.
func (s *Server) Open(p string, open bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.open[p] = open
}

// EndTokens makes that no token for the REST interface works any more.
func (s *Server) EndTokens() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.token++
}

// ForgetUploads lets go of all files that have not come whole.
func (s *Server) ForgetUploads() {
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.uploads)
}

// Changed returns the paths that somebody changed over the network, in their order.
func (s *Server) Changed() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.touched)
}

// Has returns what is in a file, and whether there is one.
func (s *Server) Has(p string) ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.files[p]
	if f == nil {
		return nil, false
	}
	return f.bytes(0, f.Size), true
}

// Names returns the paths of all files and folders below a path.
func (s *Server) Names(below string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var all []string
	for p := range s.files {
		if strings.HasPrefix(p, below+"/") {
			all = append(all, p)
		}
	}
	for p := range s.made {
		if strings.HasPrefix(p, below+"/") {
			all = append(all, p+"/")
		}
	}
	slices.Sort(all)
	return all
}

// isFolder says whether there is a folder. The lock is held.
func (s *Server) isFolder(p string) bool {
	if _, is := s.libs[p]; is || s.made[p] {
		return true
	}
	for f := range s.files {
		if strings.HasPrefix(f, p+"/") {
			return true
		}
	}
	return false
}

// taken returns the path of a file that differs from this one in its letters at most, or "". The lock is held.
func (s *Server) taken(p string) string {
	if s.files[p] != nil {
		return p
	}
	for f := range s.files {
		if strings.EqualFold(f, p) {
			return f
		}
	}
	return ""
}

// change answers what changes something: a file, a folder, or a piece of a file.
func (s *Server) change(w http.ResponseWriter, r *http.Request, p string, f Faults) {
	var data []byte
	for part := make([]byte, 256<<10); ; {
		n, err := io.ReadFull(r.Body, part)
		data = append(data, part[:n]...)
		if err != nil {
			if n > 0 || err == io.EOF || err == io.ErrUnexpectedEOF {
				break
			}
			panic(http.ErrAbortHandler)
		}
		time.Sleep(f.Crawl)
	}
	if r.ContentLength >= 0 && int64(len(data)) != r.ContentLength {
		// The connection broke before all of it was here.
		panic(http.ErrAbortHandler)
	}
	s.mu.Lock()
	if !strings.HasSuffix(p, "/_api/contextinfo") {
		switch {
		case s.faults.Unheard > 0:
			s.faults.Unheard--
			s.mu.Unlock()
			panic(http.ErrAbortHandler)
		case s.faults.Late > 0:
			s.faults.Late--
			s.mu.Unlock()
			time.AfterFunc(f.LateBy, func() {
				s.mu.Lock()
				defer s.mu.Unlock()
				s.apply(nobody{}, r, p, data, f)
			})
			panic(http.ErrAbortHandler)
		}
	}
	lost := s.faults.Lost > 0
	if lost {
		s.faults.Lost--
	}
	status, answer := s.apply(w, r, p, data, f)
	s.mu.Unlock()
	if lost {
		// It is done, and nobody hears of it.
		panic(http.ErrAbortHandler)
	}
	if answer != nil {
		w.Header().Set("Content-Type", "application/json;odata=nometadata")
	}
	w.WriteHeader(status)
	if answer != nil {
		json.NewEncoder(w).Encode(answer)
	}
}

// apply does what change is asked for. The lock is held.
func (s *Server) apply(w http.ResponseWriter, r *http.Request, p string, data []byte, f Faults) (int, any) {
	if _, q, api := strings.Cut(p, "/_api/"); api && r.Method == http.MethodPost {
		return s.step(r, q, data, f)
	}
	switch r.Method {
	case http.MethodPut:
		s.counts["put"]++
		return s.put(w, r, p, data, f)
	case "MKCOL":
		s.counts["folder"]++
		switch {
		case s.isFolder(p) || s.taken(p) != "":
			return http.StatusMethodNotAllowed, nil
		case !s.isFolder(path.Dir(p)):
			return http.StatusConflict, nil
		}
		s.folder(p)
		s.touched = append(s.touched, p)
		return http.StatusCreated, nil
	}
	s.odd(r)
	return http.StatusInternalServerError, nil
}

// put stores a file, if what is there is what the request says.
func (s *Server) put(w http.ResponseWriter, r *http.Request, p string, data []byte, f Faults) (int, any) {
	at := s.taken(p)
	is, not := r.Header.Get("If-Match"), r.Header.Get("If-None-Match")
	switch {
	case is == "" && not != "*":
		// The real one overwrites whatever is there. Nothing here may ask for that.
		s.odd(r)
		return http.StatusTeapot, nil
	case s.library(p) == "" || !s.isFolder(path.Dir(p)) || s.isFolder(p):
		return http.StatusPreconditionFailed, nil
	case not == "*" && at != "", is != "" && at == "":
		return http.StatusPreconditionFailed, nil
	case at != "" && s.locked[at]:
		return http.StatusLocked, nil
	case is != "":
		old, now := strings.LastIndexByte(is, ','), s.files[at].etag()
		if old < 0 || !strings.HasPrefix(now, is[:old]) {
			// Of another file.
			return http.StatusInternalServerError, nil
		}
		if is != now {
			return http.StatusPreconditionFailed, nil
		}
	}
	if f.Full {
		return http.StatusInsufficientStorage, nil
	}
	if at == "" {
		at = p
	}
	made := s.files[at] == nil
	s.store(at, data)
	w.Header().Set("ETag", s.files[at].etag())
	if made {
		return http.StatusCreated, nil
	}
	return http.StatusOK, nil
}

// store takes a new version of a file.
func (s *Server) store(p string, data []byte) {
	s.touched = append(s.touched, p)
	s.place(p, File{Data: propertied(p, data), Mine: true, Modified: time.Now().UTC().Truncate(time.Second)})
}

// propertied is a document with what the real server writes into each that it gets.
func propertied(p string, data []byte) []byte {
	if data == nil {
		data = []byte{}
	}
	if !slices.Contains([]string{".docx", ".xlsx", ".pptx"}, strings.ToLower(path.Ext(p))) {
		return data
	}
	old, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return data
	}
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	for _, f := range old.File {
		if z.Copy(f) != nil {
			return data
		}
	}
	for _, name := range []string{"customXml/item100.xml", "customXml/_rels/item100.xml.rels", "docProps/custom.xml"} {
		if slices.ContainsFunc(old.File, func(f *zip.File) bool { return f.Name == name }) {
			continue
		}
		f, err := z.Create(name)
		if err != nil {
			return data
		}
		fmt.Fprintf(f, `<p:properties xmlns:p="http://schemas.microsoft.com/office/2006/metadata/properties">%s</p:properties>`, strings.Repeat(name, 40))
	}
	if z.Close() != nil {
		return data
	}
	return out.Bytes()
}

// step answers the REST interface about a piece of a file.
func (s *Server) step(r *http.Request, q string, data []byte, f Faults) (int, any) {
	token := fmt.Sprintf("0xFA%d,28 Dec 2026 07:00:00 -0000", s.token)
	if q == "contextinfo" {
		s.counts["token"]++
		return http.StatusOK, map[string]any{"FormDigestTimeoutSeconds": 1800, "FormDigestValue": token}
	}
	good := r.Header.Get("X-RequestDigest") == token
	q = inline(r, q)
	is := aStep.FindStringSubmatch(q)
	switch {
	case is == nil:
		return s.call(r, q, data, f, good)
	case !good:
		return noToken()
	}
	s.counts["piece"]++
	p, id := strings.ReplaceAll(is[1], "''", "'"), is[3]
	off, _ := strconv.ParseInt(is[4], 10, 64)
	if s.files[p] == nil {
		return http.StatusNotFound, refusal("-2130575338, Microsoft.SharePoint.SPException", "File Not Found.")
	}
	if s.locked[p] {
		return http.StatusLocked, refusal("-2147018894, Microsoft.SharePoint.SPFileLockException", "The file is locked for shared use.")
	}
	if f.Full {
		return http.StatusInsufficientStorage, nil
	}
	one := s.uploads[id]
	if is[2] == "StartUpload" {
		s.uploads[id] = &upload{p, data}
		return http.StatusOK, map[string]any{"value": strconv.Itoa(len(data))}
	}
	if one == nil || one.path != p {
		return http.StatusInternalServerError, refusal("-1, Microsoft.SharePoint.SoapServer.SPBITSSessionNotFoundException", "The upload session was not found.")
	}
	if off > int64(len(one.data)) {
		return http.StatusInternalServerError, refusal("-1, System.ArgumentException", "The offset does not match.")
	}
	// The same piece once more changes nothing.
	one.data = append(one.data[:off:off], data...)
	if is[2] == "ContinueUpload" {
		return http.StatusOK, map[string]any{"value": strconv.Itoa(len(one.data))}
	}
	delete(s.uploads, id)
	s.store(p, one.data)
	return http.StatusOK, map[string]any{"ETag": s.files[p].etag()}
}

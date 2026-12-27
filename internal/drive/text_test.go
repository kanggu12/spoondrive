package drive

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"golang.org/x/text/unicode/norm"
)

// room is a remote with files that have something in them.
type room struct {
	*town
	data  map[string][]byte
	asked int
}

func newRoom() *room { return &room{town: newTown(), data: map[string][]byte{}} }

func (r *room) put(p string, data []byte) {
	r.town.put(p, int64(len(data)))
	r.mu.Lock()
	defer r.mu.Unlock()
	r.data[p] = data
}

// List and Read answer at once. A town takes its time.
func (r *room) List(_ context.Context, folder string) ([]Entry, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.in(folder)
}

func (r *room) Read(_ context.Context, p string, off, n int64) ([]byte, Version, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.asked++
	i, there := r.items[p]
	if !there {
		return nil, Version{}, ErrNotFound
	}
	data := r.data[p]
	return bytes.Clone(data[min(off, i.Size):min(off+n, i.Size)]), Version{ETag: r.tag(i), Size: i.Size}, nil
}

// reads returns the requests for parts of files since the last call.
func (r *room) reads() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := r.asked
	r.asked = 0
	return n
}

// deck makes a presentation: a few words, and then pictures of so many bytes.
func deck(t *testing.T, words string, pictures int) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	put := func(name string, data []byte) {
		w, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		w.Write(data)
	}
	put("ppt/_rels/presentation.xml.rels", []byte(`<Relationships><Relationship Id="r1" Type="x/slide" Target="slides/slide1.xml"/></Relationships>`))
	put("ppt/presentation.xml", []byte(`<p:sldId id="1" r:id="r1"/>`))
	put("ppt/slides/slide1.xml", []byte(`<a:p><a:t>`+words+`</a:t></a:p>`))
	noise := make([]byte, pictures)
	r := rand.New(rand.NewPCG(1, 2))
	for i := range noise {
		noise[i] = byte(r.Uint32())
	}
	put("ppt/media/image1.png", noise)
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// TestTextTakesLittle reads the words of a large file with a small part of it, and the second time with nothing.
func TestTextTakesLittle(t *testing.T) {
	s := newRoom()
	s.put("a/deck.pptx", deck(t, "Hello 여러분", 40<<20))
	copies, err := OpenCopies(t.TempDir(), 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	// The copies are written after the reader has its data, and the folder is deleted at the end.
	t.Cleanup(func() {
		copies.writing.Lock()
		//lint:ignore SA2001 It only waits for those who write.
		copies.writing.Unlock()
	})
	read := func(d *Drive) {
		t.Helper()
		t.Cleanup(d.Close)
		e, words, more, err := d.Text(t.Context(), "a/deck.pptx")
		if err != nil || more || words != "--- Slide 1 ---\nHello 여러분\n" || e.Size < 40<<20 {
			t.Fatalf("%q %v %v", words, more, err)
		}
	}
	d := New(s, NewMemory(64<<20), copies, "x")
	read(d)
	// The end, which says where everything is, and the beginning. The end can lie across two parts.
	if n := s.reads(); n > 3 {
		t.Errorf("%d requests for a few words", n)
	}
	for _, d := range []*Drive{d, New(s, NewMemory(64<<20), copies, "x")} {
		read(d)
		if n := s.reads(); n != 0 {
			t.Errorf("%d requests the second time", n)
		}
	}
	// A new version is read anew, and nobody has to say so.
	s.put("a/deck.pptx", deck(t, "Changed", 10<<20))
	d.age("a", time.Minute)
	if _, words, _, err := d.Text(t.Context(), "a/deck.pptx"); err != nil || !strings.Contains(words, "Changed") {
		t.Errorf("%q %v", words, err)
	}
}

// TestTextOfAFileThatChanged has the listing of a version that is gone.
func TestTextOfAFileThatChanged(t *testing.T) {
	s := newRoom()
	s.put("a.txt", []byte("first"))
	d := New(s, NewMemory(64<<20), nil, "x")
	if _, err := d.List(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
	s.put("a.txt", []byte("the second one"))
	if _, words, _, err := d.Text(t.Context(), "a.txt"); err != nil || words != "the second one" {
		t.Errorf("%q %v", words, err)
	}
}

func TestNamed(t *testing.T) {
	s := newRoom()
	apart := norm.NFD.String("회의록/café.txt")
	s.put(apart, []byte("x"))
	s.put("Same/a.txt", []byte("x"))
	s.put("Same/A.txt", []byte("x"))
	d := New(s, NewMemory(64<<20), nil, "x")
	for given, want := range map[string]string{"회의록/CAFÉ.txt": apart, apart: apart, "same/a.txt": "Same/a.txt", "": "", "SAME": "Same"} {
		if got, _, err := d.Named(t.Context(), given); err != nil || got != want {
			t.Errorf("%s: %q %v", given, got, err)
		}
	}
	for _, given := range []string{"회의록/tea.txt", "elsewhere", "same/a.TXT", "Same/a.txt/b"} {
		if got, _, err := d.Named(t.Context(), given); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: %q %v", given, got, err)
		}
	}
}

// TestTextFollowsNobody reads the words of one file after the other, as an agent does. The files beside them
// are not fetched for it, which they are for a program that copies the folder.
func TestTextFollowsNobody(t *testing.T) {
	s := newRoom()
	for i := range 40 {
		s.put(fmt.Sprintf("%02d.txt", i), []byte("words"))
	}
	d := New(s, NewMemory(64<<20), nil, "x")
	for i := range 6 {
		if _, _, _, err := d.Text(t.Context(), fmt.Sprintf("%02d.txt", i)); err != nil {
			t.Fatal(err)
		}
	}
	if n := s.reads(); n != 6 {
		t.Errorf("%d requests for 6 files", n)
	}
}

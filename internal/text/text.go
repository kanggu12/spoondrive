// Package text takes the words out of a document, without its pictures and its looks. It reads only the parts
// of the file that have words in them: of a presentation full of photographs, that is a small one.
package text

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/korean"
)

const (
	// Most is how many bytes of words are taken out of a document. A longer one is cut there.
	Most = 8 << 20
	// unpacked is how much may come out of a packed file. More is a trick or a mistake, or takes longer than anybody
	// waits.
	unpacked = 256 << 20
)

var (
	// ErrNone means that a kind of file has no words that can be taken out here.
	ErrNone = errors.New("its text cannot be taken out")
	// ErrLocked means that a document opens with a password or a label only.
	ErrLocked = errors.New("it is protected with a password or a label")
	// ErrDamaged means that a file is not what its name says.
	ErrDamaged = errors.New("the file is damaged")
	// errFull ends the reading of a document that is longer than Most.
	errFull = errors.New("enough")
)

// packed are the kinds of files that are packed, with how each is read.
var packed = map[string]func(*archive, *writer) error{
	"docx": word, "docm": word, "dotx": word,
	"pptx": slides, "pptm": slides, "ppsx": slides, "potx": slides,
	"xlsx": sheets, "xlsm": sheets, "xltx": sheets,
}

// without are kinds with no text of their own or none that is read here. Everything else is looked into.
var without = map[string]bool{
	"doc": true, "xls": true, "ppt": true, "msg": true, "one": true, "vsd": true, "vsdx": true, "hwp": true, "hwpx": true, "xlsb": true,
	"png": true, "jpg": true, "jpeg": true, "gif": true, "bmp": true, "tif": true, "tiff": true, "webp": true, "heic": true, "ico": true, "psd": true, "ai": true,
	"mp4": true, "mov": true, "avi": true, "mkv": true, "wmv": true, "webm": true, "mp3": true, "wav": true, "m4a": true, "flac": true,
	"zip": true, "7z": true, "rar": true, "gz": true, "tgz": true, "tar": true, "xz": true, "zst": true, "iso": true, "img": true, "vmdk": true, "qcow2": true,
	"exe": true, "dll": true, "msi": true, "so": true, "bin": true, "jar": true, "deb": true, "rpm": true, "whl": true, "pyc": true, "parquet": true, "db": true, "sqlite": true,
}

// Can says whether there may be words in a kind of file, before anything of it is read.
func Can(kind string) bool { return !without[strings.ToLower(kind)] }

// Of returns the words of a document, and whether there are more than fit. name says what kind it is.
func Of(name string, r io.ReaderAt, size int64) (text string, cut bool, err error) {
	file := &watched{ReaderAt: r}
	defer func() {
		// Documents come from other people. One that is built like no other is damaged, and ends nothing else.
		if recover() != nil {
			text, cut, err = "", false, ErrDamaged
		}
		if file.went != nil {
			text, cut, err = "", false, file.went
		}
	}()
	return words(name, file, size)
}

// watched is a file that remembers an error of its own, such as a line that is gone. Whoever reads a damaged
// document would take it for damage, and the other way round.
type watched struct {
	io.ReaderAt
	went error
}

func (w *watched) ReadAt(b []byte, off int64) (int, error) {
	if off < 0 {
		// Only a damaged document asks for this.
		return 0, ErrDamaged
	}
	if w.went != nil {
		// There will be no answer, and nobody waits for the next one.
		return 0, w.went
	}
	n, err := w.ReaderAt.ReadAt(b, off)
	// Compared as it is: a line that was cut is an io.EOF too, with something around it, and no end of the file.
	if err != nil && err != io.EOF {
		w.went = err
	}
	return n, err
}

func words(name string, r *watched, size int64) (text string, cut bool, err error) {
	kind := strings.ToLower(strings.TrimPrefix(path.Ext(name), "."))
	if without[kind] {
		return "", false, ErrNone
	}
	if kind == "pdf" {
		return ofPDF(r, size)
	}
	read := packed[kind]
	if read == nil {
		return ofPlain(r, size)
	}
	z, err := zip.NewReader(r, size)
	if err != nil {
		if errors.Is(err, zip.ErrFormat) {
			return "", false, locked(r, size)
		}
		return "", false, ErrDamaged
	}
	if len(z.File) == 0 {
		return "", false, ErrDamaged
	}
	a := &archive{files: make(map[string]*zip.File, len(z.File)), read: map[string]bool{}, left: unpacked}
	for _, f := range z.File {
		// Some programs write the names with other letters than Office does.
		if n := strings.ToLower(f.Name); a.files[n] == nil {
			a.files[n] = f
		}
	}
	w := &writer{}
	switch err = read(a, w); {
	case errors.Is(err, errFull):
		return w.String(), true, nil
	case err != nil:
		return "", false, ErrDamaged
	}
	return w.String(), false, nil
}

// locked says why a file that should be packed is not.
func locked(r io.ReaderAt, size int64) error {
	head := make([]byte, 8)
	if size >= 8 {
		if _, err := r.ReadAt(head, 0); err != nil && err != io.EOF {
			return err
		}
	}
	// The old container of Office. The new formats are in one only when they are encrypted.
	if bytes.Equal(head, []byte{0xd0, 0xcf, 0x11, 0xe0, 0xa1, 0xb1, 0x1a, 0xe1}) {
		return ErrLocked
	}
	return ErrDamaged
}

// ofPlain reads a file that is text already.
func ofPlain(r io.ReaderAt, size int64) (string, bool, error) {
	// The first part shows what it is, before the rest is asked for.
	head, err := part(r, 0, min(size, 8<<10))
	if err != nil {
		return "", false, err
	}
	wide := bytes.HasPrefix(head, []byte{0xff, 0xfe}) || bytes.HasPrefix(head, []byte{0xfe, 0xff})
	if !wide && bytes.IndexByte(head, 0) >= 0 {
		return "", false, ErrNone
	}
	most := int64(Most)
	if wide {
		most *= 2
	}
	data, err := part(r, 0, min(size, most))
	if err != nil {
		return "", false, err
	}
	cut := size > most
	if wide {
		var order binary.ByteOrder = binary.LittleEndian
		if data[0] == 0xfe {
			order = binary.BigEndian
		}
		units := make([]uint16, 0, len(data)/2)
		for i := 2; i+1 < len(data); i += 2 {
			units = append(units, order.Uint16(data[i:]))
		}
		// Korean takes three bytes here for two there.
		w := &writer{}
		full := w.add(string(utf16.Decode(units))) != nil
		return w.String(), cut || full, nil
	}
	s, full := decoded(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")), cut)
	w := &writer{}
	full = w.add(s) != nil || full
	return w.String(), full, nil
}

// decoded reads bytes as letters. Text files from before Unicode do not say what they are. cut is whether the last
// letter may not be whole.
func decoded(data []byte, cut bool) (string, bool) {
	good, bad, last := 0, 0, len(data)
	for i := 0; i < len(data); {
		if data[i] < utf8.RuneSelf {
			i++
			continue
		}
		r, n := utf8.DecodeRune(data[i:])
		switch {
		case r != utf8.RuneError || n > 1:
			good++
		case cut && len(data)-i < utf8.UTFMax && !utf8.FullRune(data[i:]):
			last = i
			n = len(data) - i
		default:
			bad++
		}
		i += n
	}
	// A log with a few bytes of something else in it is Unicode still. In a file of another kind such letters come
	// about by chance only.
	if bad == 0 || good >= 2*bad {
		return strings.ToValidUTF8(string(data[:last]), "\ufffd"), cut
	}
	// Korean ones can be told: the letters come in pairs that nothing else has throughout. Nearly all of them have
	// a second byte that is high too, where "20 °C" has a letter after the only one.
	pairs, high := 0, 0
	last = len(data)
	for i := 0; i < len(data); i++ {
		if data[i] < utf8.RuneSelf {
			continue
		}
		if i++; i == len(data) {
			if cut {
				last--
			}
			break
		}
		if pairs++; data[i-1] >= 0xa1 && data[i] >= 0xa1 {
			high++
		}
	}
	if high*4 >= pairs*3 && pairs > 0 {
		// A letter that is damaged here and there does not make it another kind.
		if s, err := korean.EUCKR.NewDecoder().Bytes(data[:last]); err == nil && bytes.Count(s, []byte("\ufffd"))*20 <= pairs {
			return string(s), cut
		}
	}
	// Anything else is read as Western, where every byte is a letter.
	s, err := charmap.Windows1252.NewDecoder().Bytes(data)
	if err != nil {
		return strings.ToValidUTF8(string(data), "\ufffd"), cut
	}
	return string(s), cut
}

func part(r io.ReaderAt, off, n int64) ([]byte, error) {
	data := make([]byte, n)
	got, err := r.ReadAt(data, off)
	if err == io.EOF {
		err = nil
	}
	return data[:got], err
}

// writer takes words, and says when there are enough of them.
type writer struct{ strings.Builder }

func (w *writer) add(s string) error {
	if left := Most - w.Len(); len(s) > left {
		w.WriteString(s[:whole(s, left)])
		return errFull
	}
	w.WriteString(s)
	return nil
}

// whole is how much of a text fits into so many bytes without a part of a letter at its end.
func whole(s string, most int) int {
	if most >= len(s) {
		return len(s)
	}
	for most > 0 && !utf8.RuneStart(s[most]) {
		most--
	}
	return most
}

// title begins a part of a document that has a name.
func (w *writer) title(format string, args ...any) error {
	gap := ""
	if w.Len() > 0 {
		gap = "\n"
	}
	return w.add(gap + "--- " + fmt.Sprintf(format, args...) + " ---\n")
}

// archive is a packed file.
type archive struct {
	// files are its parts by their names in small letters.
	files map[string]*zip.File
	// read are the parts whose words were taken. Many of the places that lead to one do not make it more.
	read map[string]bool
	// left is how many bytes may still come out of all parts together.
	left int64
}

func (a *archive) part(name string) string {
	return strings.ToLower(strings.TrimPrefix(path.Clean("/"+name), "/"))
}

func (a *archive) has(name string) bool { return a.files[a.part(name)] != nil }

// once says whether a part is read for the first time.
func (a *archive) once(name string) bool {
	name = a.part(name)
	was := a.read[name]
	a.read[name] = true
	return !was
}

// open opens a part. One that is not there has nothing in it.
func (a *archive) open(name string) (io.ReadCloser, error) {
	f := a.files[a.part(name)]
	if f == nil {
		return io.NopCloser(strings.NewReader("")), nil
	}
	r, err := f.Open()
	if err != nil {
		return nil, err
	}
	return &unpacking{ReadCloser: r, from: a}, nil
}

// unpacking is a part of a packed file that is being read. It ends when more comes out than can be meant.
type unpacking struct {
	io.ReadCloser
	from *archive
	// run is how much came since the last mark of XML began, and inside whether the mark has not ended. It all
	// stays in memory until the next one, and a mark takes far more room there.
	run    int
	inside bool
}

func (u *unpacking) Read(b []byte) (int, error) {
	if u.from.left <= 0 || u.run > Most || u.inside && u.run > 4<<20 {
		return 0, errFull
	}
	n, err := u.ReadCloser.Read(b[:min(int64(len(b)), u.from.left)])
	u.from.left -= int64(n)
	i, j := bytes.LastIndexByte(b[:n], '<'), bytes.LastIndexByte(b[:n], '>')
	if i >= 0 {
		u.run = n - i
	} else {
		u.run += n
	}
	if i >= 0 || j >= 0 {
		u.inside = i > j
	}
	return n, err
}

// Package text takes the words out of a document, without its pictures and its looks. It reads only the parts
// of the file that have words in them: of a presentation full of photographs, that is a small one.
package text

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/encoding/korean"
)

const (
	// Most is how many bytes of words are taken out of a document. A longer one is cut there.
	Most = 8 << 20
	// unpacked is how much may come out of one part of a packed file. More is a trick or a mistake.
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
var packed = map[string]func(*zip.Reader, *writer) error{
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
	w := &writer{}
	z, err := zip.NewReader(r, size)
	if err != nil {
		if errors.Is(err, zip.ErrFormat) {
			return "", false, locked(r, size)
		}
		return "", false, err
	}
	err = read(z, w)
	if errors.Is(err, errFull) {
		err, cut = nil, true
	}
	var bad flate.CorruptInputError
	if errors.Is(err, zip.ErrChecksum) || errors.Is(err, zip.ErrFormat) || errors.Is(err, zip.ErrAlgorithm) || errors.As(err, &bad) {
		return "", false, ErrDamaged
	}
	if err != nil {
		return "", false, err
	}
	return w.String(), cut, nil
}

// locked says why a file that should be packed is not.
func locked(r io.ReaderAt, size int64) error {
	head := make([]byte, 8)
	if size >= 8 {
		if _, err := r.ReadAt(head, 0); err != nil && !errors.Is(err, io.EOF) {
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
		return string(utf16.Decode(units)), cut, nil
	}
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	if cut {
		// The end can be in the middle of a letter.
		for i := 0; i < utf8.UTFMax && len(data) > 0 && !utf8.RuneStart(data[len(data)-1]); i++ {
			data = data[:len(data)-1]
		}
		if n := len(data); n > 0 && data[n-1] >= utf8.RuneSelf {
			data = data[:n-1]
		}
	}
	if utf8.Valid(data) {
		return string(data), cut, nil
	}
	// Text files from before Unicode do not say what they are. Korean ones can be told: the letters come in
	// pairs that nothing else has throughout. Anything else is read as Western, where every byte is a letter.
	if s, err := korean.EUCKR.NewDecoder().Bytes(data); err == nil && !bytes.ContainsRune(s, utf8.RuneError) {
		return string(s), cut, nil
	}
	runes := make([]rune, len(data))
	for i, b := range data {
		runes[i] = rune(b)
	}
	return string(runes), cut, nil
}

func part(r io.ReaderAt, off, n int64) ([]byte, error) {
	data := make([]byte, n)
	got, err := r.ReadAt(data, off)
	if errors.Is(err, io.EOF) {
		err = nil
	}
	return data[:got], err
}

// writer takes words, and says when there are enough of them.
type writer struct{ strings.Builder }

func (w *writer) add(s string) error {
	w.WriteString(s)
	if w.Len() > Most {
		return errFull
	}
	return nil
}

// title begins a part of a document that has a name.
func (w *writer) title(format string, args ...any) error {
	gap := ""
	if w.Len() > 0 {
		gap = "\n"
	}
	return w.add(gap + "--- " + fmt.Sprintf(format, args...) + " ---\n")
}

// open opens a part of a packed file. A part that is not there has nothing in it.
func open(z *zip.Reader, name string) (io.ReadCloser, error) {
	name = strings.TrimPrefix(path.Clean("/"+name), "/")
	for _, f := range z.File {
		// Some programs write the names with other letters than Office does.
		if strings.EqualFold(f.Name, name) {
			r, err := f.Open()
			if err != nil {
				return nil, err
			}
			return struct {
				io.Reader
				io.Closer
			}{io.LimitReader(r, unpacked), r}, nil
		}
	}
	return io.NopCloser(strings.NewReader("")), nil
}

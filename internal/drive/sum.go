package drive

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
)

// longestSum is how large a file may be for a sum of all that is in it. A document of Office can have any size, because its
// list of parts is enough.
const longestSum = 1 << 30

// sum is what the contents of a file are known by later, or "" for one that is too large. SharePoint can give a file another tag
// and leave what is in it as it is: it looks at pictures and documents some time after it got them, and writes down what it
// found. Without the sum, the next version from here would pass for one that met the changes of somebody else.
func sum(r io.ReaderAt, size int64) (string, error) {
	if of, err := document(r, size); of != "" || err != nil || size > longestSum {
		return of, err
	}
	all := sha256.New()
	n, err := io.CopyBuffer(struct{ io.Writer }{all}, struct{ io.Reader }{io.NewSectionReader(r, 0, size)}, make([]byte, blockSize))
	if err == nil && n != size {
		err = ErrChanged
	}
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%d:%x", size, all.Sum(nil)), nil
}

// document is the sum of a document of Office, and "" for all other files. SharePoint writes some properties into each that it
// gets, and with that changes its size. They do not count here, and everything that a person can change does: the text, where a
// link leads, a query, the title.
//
// It begins with outline, which costs only a look at the list of parts.
func document(r io.ReaderAt, size int64) (string, error) {
	z, first, err := outline(r, size)
	if first == "" || err != nil {
		return "", err
	}
	var parts []string
	for _, f := range z.File {
		if !mixed(f.Name) {
			continue
		}
		what, err := own(f)
		if err != nil {
			return "", err
		}
		if what != "" {
			parts = append(parts, what)
		}
	}
	return first + hashed(parts), nil
}

// outline is the first half of the sum of a document: the parts that SharePoint leaves alone. It is "" for all other files.
func outline(r io.ReaderAt, size int64) (*zip.Reader, string, error) {
	z, err := zip.NewReader(r, size)
	if errors.Is(err, zip.ErrFormat) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	var parts []string
	for _, f := range z.File {
		if !mixed(f.Name) && !strings.HasSuffix(f.Name, "/") {
			parts = append(parts, listed(f))
		}
	}
	if len(parts) == 0 {
		return nil, "", nil
	}
	return z, "office:" + hashed(parts) + ":", nil
}

func hashed(parts []string) string {
	slices.Sort(parts)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(parts, "\n"))))
}

// listed is a part with all that is in it. The list of a zip file has a sum of each.
func listed(f *zip.File) string {
	return fmt.Sprintf("%q %x %d", f.Name, f.CRC32, f.UncompressedSize64)
}

// mixed says whether a part has, or may have, something in it that SharePoint wrote.
func mixed(name string) bool {
	return name == "[Content_Types].xml" || strings.HasSuffix(name, ".rels") || strings.HasPrefix(name, "docProps/") || strings.HasPrefix(name, "customXml/") || strings.HasPrefix(name, "[trash]/")
}

// own is what in such a part is from a person, or "" when there is nothing.
func own(f *zip.File) (string, error) {
	// longest is more than any of them has. A larger one counts as it is.
	const longest = 16 << 20
	name := f.Name
	switch {
	case strings.HasPrefix(name, "customXml/_rels/"), strings.HasPrefix(name, "customXml/itemProps"):
		// These only say that the parts beside them are there.
		return "", nil
	case strings.HasSuffix(name, ".rels"), name == "docProps/core.xml", name == "docProps/app.xml", strings.HasPrefix(name, "customXml/"):
	default:
		return "", nil
	}
	if f.UncompressedSize64 > longest {
		return listed(f), nil
	}
	in, err := f.Open()
	if err != nil {
		return "", err
	}
	defer in.Close()
	if strings.HasPrefix(name, "customXml/") {
		// Power Query keeps its queries here, and add-ins what they like. SharePoint puts its own beside them, and can give all of
		// them other numbers. The namespace is at the start, and in some of them each letter has two bytes.
		start, err := io.ReadAll(io.LimitReader(in, 8<<10))
		if err != nil {
			return "", err
		}
		start = bytes.ReplaceAll(start, []byte{0}, nil)
		for _, of := range []string{"schemas.microsoft.com/office/2006/metadata/", "schemas.microsoft.com/sharepoint/"} {
			if bytes.Contains(start, []byte(of)) {
				return "", nil
			}
		}
		return fmt.Sprintf("customXml %x %d", f.CRC32, f.UncompressedSize64), nil
	}
	data, err := io.ReadAll(in)
	if err != nil {
		return "", err
	}
	var some []string
	switch name {
	case "docProps/core.xml":
		some, err = titles(data)
	case "docProps/app.xml":
		some, err = bases(data)
	default:
		some, err = links(data)
	}
	if err != nil {
		// It is not what it says it is, and then nobody knows what in it is from whom.
		return listed(f), nil
	}
	if len(some) == 0 {
		return "", nil
	}
	return fmt.Sprintf("%q %s", name, hashed(some)), nil
}

// links are the relations that a list of them has: the pictures of a page, and where its links lead. Those to the properties are
// left out, because SharePoint adds some.
func links(data []byte) (all []string, err error) {
	var is struct {
		Relationship []struct {
			ID         string `xml:"Id,attr"`
			Type       string `xml:",attr"`
			Target     string `xml:",attr"`
			TargetMode string `xml:",attr"`
		}
	}
	if err := xml.Unmarshal(data, &is); err != nil {
		return nil, err
	}
	for _, r := range is.Relationship {
		switch kind := r.Type[strings.LastIndexByte(r.Type, '/')+1:]; kind {
		case "customXml", "custom-properties", "core-properties", "extended-properties":
		default:
			all = append(all, fmt.Sprintf("%q %q %q %q", r.ID, r.Type, r.Target, r.TargetMode))
		}
	}
	return all, nil
}

// bases is what the links of a document begin with, if somebody typed that. All else in that part comes from the programs.
func bases(data []byte) ([]string, error) {
	var is struct{ HyperlinkBase string }
	if err := xml.Unmarshal(data, &is); err != nil || is.HyperlinkBase == "" {
		return nil, err
	}
	return []string{fmt.Sprintf("%q", is.HyperlinkBase)}, nil
}

// titles are the properties that people type.
func titles(data []byte) (all []string, err error) {
	var is struct {
		Title       string `xml:"title"`
		Subject     string `xml:"subject"`
		Creator     string `xml:"creator"`
		Keywords    string `xml:"keywords"`
		Description string `xml:"description"`
		Category    string `xml:"category"`
		Status      string `xml:"contentStatus"`
	}
	if err := xml.Unmarshal(data, &is); err != nil {
		return nil, err
	}
	for i, text := range []string{is.Title, is.Subject, is.Creator, is.Keywords, is.Description, is.Category, is.Status} {
		if text != "" {
			all = append(all, fmt.Sprintf("%d %q", i, text))
		}
	}
	return all, nil
}

// fromHere says which of these sums a version on the server has, or "" when it has none of them.
func (o *outbox) fromHere(ctx context.Context, p string, e Entry, sums ...string) (string, error) {
	like := func(start string) bool {
		return slices.ContainsFunc(sums, func(was string) bool { return strings.HasPrefix(was, start) })
	}
	// Most others have another size, and are not read.
	office := like("office:")
	if !office && !like(fmt.Sprintf("%d:", e.Size)) {
		return "", nil
	}
	f := o.drive.OpenAt(p, e, new(Seen))
	f.plain = true
	defer f.Done()
	if office {
		_, first, err := outline(during{ctx, f}, e.Size)
		if err != nil {
			return "", err
		}
		if first != "" && !like(first) {
			// The text is another one, and nothing else needs a look.
			return "", nil
		}
	}
	is, err := sum(during{ctx, f}, e.Size)
	if err != nil || is == "" || !slices.Contains(sums, is) {
		return "", err
	}
	return is, nil
}

// held is the sum of a version that is on this computer from the time when a program read it, or "" when not all of it is.
func (b *blocks) held(p string, e Entry) string {
	if e.ETag == "" || e.Size > longestSum {
		return ""
	}
	of, err := sum(kept{b, p, e}, e.Size)
	if err != nil {
		return ""
	}
	return of
}

// kept reads a version without asking the server.
type kept struct {
	b *blocks
	p string
	e Entry
}

func (k kept) ReadAt(buf []byte, off int64) (n int, err error) {
	for n < len(buf) && off < k.e.Size {
		at := k.b.key(k.p, k.e, off/blockSize)
		data := k.b.have(at)
		if data == nil {
			return n, ErrOffline
		}
		got := copy(buf[n:], data[off-at.index*blockSize:])
		n, off = n+got, off+int64(got)
	}
	if n < len(buf) {
		return n, io.EOF
	}
	return n, nil
}

// have returns a part that is in memory or on the disk, or nil.
func (b *blocks) have(k blockKey) []byte {
	b.mu.Lock()
	e := b.byKey[k]
	b.mu.Unlock()
	if e != nil {
		if n := e.Value.(*block); ended(n.done) && n.err == nil {
			return n.data
		}
	}
	if data, _, found := b.copies.Get(b.name(k)); found && int64(len(data)) == k.room() {
		return data
	}
	return nil
}

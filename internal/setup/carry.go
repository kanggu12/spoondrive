// Package setup is what the setup file for Windows does. That file is a small program with an archive behind it, which has
// the programs for both kinds of processors and the driver. A double-click installs them for the person who made it, and goes
// on with the sign-in. scripts/install.ps1 does the same from an archive that it downloads, and both leave the same behind.
package setup

import (
	"archive/zip"
	"compress/flate"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ErrEmpty means that a setup file has nothing behind the program.
var ErrEmpty = errors.New("this file is not complete. Download it again")

// Pack writes a setup file: the program, and the archive with these files behind it, by their names in the archive.
func Pack(out io.Writer, program io.Reader, files map[string]string) error {
	n, err := io.Copy(out, program)
	if err != nil {
		return err
	}
	z := zip.NewWriter(out)
	// The archive counts from the beginning of the whole file.
	z.SetOffset(n)
	z.RegisterCompressor(zip.Deflate, func(w io.Writer) (io.WriteCloser, error) { return flate.NewWriter(w, flate.BestCompression) })
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	// The same files give the same setup file.
	slices.Sort(names)
	for _, name := range names {
		if err := add(z, name, files[name]); err != nil {
			return err
		}
	}
	return z.Close()
}

func add(z *zip.Writer, name, from string) error {
	f, err := os.Open(from)
	if err != nil {
		return err
	}
	defer f.Close()
	w, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)})
	if err != nil {
		return err
	}
	_, err = io.Copy(w, f)
	return err
}

// Cargo is what a setup file carries.
type Cargo struct {
	file *os.File
	zip  *zip.Reader
}

// Open reads what is behind the program in a setup file.
func Open(name string) (*Cargo, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	z, err := zip.NewReader(f, st.Size())
	if err != nil {
		f.Close()
		return nil, ErrEmpty
	}
	return &Cargo{f, z}, nil
}

// Close ends the reading.
func (c *Cargo) Close() error { return c.file.Close() }

// Read returns one of the files. The archive has a sum of each, and one that was damaged on its way is an error.
func (c *Cargo) Read(name string) ([]byte, error) {
	f, err := c.zip.Open(name)
	if err != nil {
		return nil, ErrEmpty
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, fmt.Errorf("%w (%s: %v)", ErrEmpty, name, err)
	}
	return data, nil
}

// Find returns the name of the first file that a pattern fits.
func (c *Cargo) Find(pattern string) (string, error) {
	for _, f := range c.zip.File {
		if ok, _ := path.Match(pattern, f.Name); ok {
			return f.Name, nil
		}
	}
	return "", ErrEmpty
}

// joined adds a folder to a list of them, as the variable Path is one. It returns the same list when the folder is in it.
func joined(list, dir string) string {
	for one := range strings.SplitSeq(list, ";") {
		if strings.EqualFold(strings.TrimRight(one, `\`), strings.TrimRight(dir, `\`)) {
			return list
		}
	}
	if list = strings.TrimRight(list, ";"); list == "" {
		return dir
	}
	return list + ";" + dir
}

// newer says whether a version comes after another one. What is no version comes before all others.
func newer(a, b string) bool {
	x, y := numbers(a), numbers(b)
	if c := slices.Compare(x[:], y[:]); c != 0 {
		return c > 0
	}
	// 1.2.3-snapshot comes before 1.2.3.
	return !strings.Contains(a, "-") && strings.Contains(b, "-")
}

func numbers(version string) (n [3]int) {
	version, _, _ = strings.Cut(strings.TrimPrefix(version, "v"), "-")
	for i, part := range strings.SplitN(version, ".", 3) {
		n[i], _ = strconv.Atoi(part)
	}
	return n
}

// Package extension is the button for Chrome and Edge that opens what somebody sees on SharePoint in the file manager. Its files are in the program, which
// puts them on the disk, tells the browsers where the program is, and answers the button.
package extension

import (
	"bytes"
	"embed"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"

	"github.com/kanggu12/spoondrive/internal/place"
)

//go:embed files
var files embed.FS

const (
	// Origin is who the browser says is calling. It follows from the key in the manifest, and is the same on every computer.
	Origin = "chrome-extension://kdienjieklghbpnmdaalfgmdcofgjnpg/"
	// name is what the button calls the program by.
	name = "io.github.kanggu12.spoondrive"
	// most is how long a message may be. The longest address that a browser takes along is shorter.
	most = 64 << 10
)

// inDevelopment is the version in the files of this repository: in the manifest, where a browser takes nothing but numbers, and in the two programs of the
// extension, which tell by it whether they belong together.
var inDevelopment, numbers = []byte(`"0.0.0"`), regexp.MustCompile(`^\d+\.\d+\.\d+`)

// Put writes the files of the extension into a folder, where a browser can load them from. It leaves alone what is there already, because a browser reads
// them anew when they change.
func Put(dir, version string) error {
	return each(func(file string, data []byte) error {
		if n := numbers.FindString(version); filepath.Ext(file) != ".png" && n != "" {
			data = bytes.Replace(data, inDevelopment, []byte(`"`+n+`"`), 1)
		}
		at := filepath.Join(dir, file)
		if has, err := os.ReadFile(at); err == nil && bytes.Equal(has, data) {
			return nil
		}
		return place.Write(at, data)
	})
}

// Delete takes the files away again, and the folder if nothing else is in it.
func Delete(dir string) error {
	err := each(func(file string, _ []byte) error { return gone(filepath.Join(dir, file)) })
	// This takes only an empty one.
	_ = os.Remove(dir)
	return err
}

// ErrNoBrowser means that none of the browsers that take the extension has ever been used here.
var ErrNoBrowser = errors.New("no Chrome, Edge or Chromium has been used on this computer yet")

// ErrPackaged means that the only ones here come as a Snap or a Flatpak. Such a browser keeps its settings elsewhere, and does not look where the program is named.
var ErrPackaged = errors.New("the browser on this computer is a Snap or a Flatpak, and the button does not work in one")

// gone deletes a file that need not be there.
func gone(at string) error {
	if err := os.Remove(at); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// each goes through the files.
func each(f func(file string, data []byte) error) error {
	all, err := files.ReadDir("files")
	if err != nil {
		return err
	}
	for _, e := range all {
		data, err := files.ReadFile("files/" + e.Name())
		if err != nil {
			return err
		}
		if err := f(e.Name(), data); err != nil {
			return err
		}
	}
	return nil
}

// introduction is the file that tells a browser which program answers the button, and that nobody else may call it.
func introduction(program string) []byte {
	data, _ := json.MarshalIndent(map[string]any{
		"name": name, "description": "Opens SharePoint in the file manager", "path": program, "type": "stdio", "allowed_origins": []string{Origin},
	}, "", "  ")
	return append(data, '\n')
}

// Wish is what the button wants.
type Wish struct {
	// Do is hello, open, on or login.
	Do string `json:"do"`
	// Address is a place on SharePoint, or the name of a library.
	Address string `json:"address"`
	// For is what on gets when that is not Address: the library that somebody has chosen out of several.
	For string `json:"for"`
	// Browser is its name, with hello.
	Browser string `json:"browser"`
}

// Answer is what the window of the button shows.
type Answer struct {
	OK    bool   `json:"ok"`
	Title string `json:"title"`
	Text  string `json:"text,omitempty"`
	// Choices are buttons, and Command is for a terminal when there is none.
	Choices []Choice `json:"choices,omitempty"`
	Command string   `json:"command,omitempty"`
}

// Choice is a button, with what it does then. The address stays the same one.
type Choice struct {
	Label string `json:"label"`
	Do    string `json:"do"`
	For   string `json:"for,omitempty"`
}

// Serve reads one wish from a browser and writes the answer. A browser starts the program anew for each.
func Serve(in io.Reader, out io.Writer, grant func(Wish) Answer) error {
	var size uint32
	if err := binary.Read(in, binary.NativeEndian, &size); err != nil {
		return err
	}
	if size > most {
		return fmt.Errorf("a message of %d bytes is too long", size)
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(in, data); err != nil {
		return err
	}
	var w Wish
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	data, err := json.Marshal(grant(w))
	if err != nil {
		return err
	}
	// In one piece: the browser may end this program as soon as it has the answer.
	_, err = out.Write(append(binary.NativeEndian.AppendUint32(nil, uint32(len(data))), data...))
	return err
}

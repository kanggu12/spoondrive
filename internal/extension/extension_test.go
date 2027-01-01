package extension

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestTheNumber has the browser come to the number of the extension that the program lets in: it is made of the key in the manifest.
func TestTheNumber(t *testing.T) {
	data, err := files.ReadFile("files/manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var m struct{ Key string }
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	key, err := base64.StdEncoding.DecodeString(m.Key)
	if err != nil {
		t.Fatal(err)
	}
	sum, id := sha256.Sum256(key), ""
	for _, b := range sum[:16] {
		id += string('a'+rune(b>>4)) + string('a'+rune(b&15))
	}
	if Origin != "chrome-extension://"+id+"/" {
		t.Errorf("the key belongs to %s, and the program lets in %s", id, Origin)
	}
	// The extension calls the program by this name.
	if data, err := files.ReadFile("files/worker.js"); err != nil || !strings.Contains(string(data), `"`+name+`"`) {
		t.Errorf("the worker does not call %s: %v", name, err)
	}
}

// TestPut puts the files of two versions into a folder one after the other, and takes them away.
func TestPut(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "extension")
	version := func() string {
		data, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
		if err != nil {
			t.Fatal(err)
		}
		var m struct{ Version string }
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatal(err)
		}
		return m.Version
	}
	for _, c := range [][2]string{{"0.18.0", "0.18.0"}, {"0.19.1-snapshot", "0.19.1"}, {"dev", "0.0.0"}} {
		if err := Put(dir, c[0]); err != nil {
			t.Fatal(err)
		}
		if got := version(); got != c[1] {
			t.Errorf("%s is %s in the manifest, want %s", c[0], got, c[1])
		}
		// The window and the worker tell by it whether they are of one version.
		for _, file := range []string{"popup.js", "worker.js"} {
			if data, err := os.ReadFile(filepath.Join(dir, file)); err != nil || !strings.Contains(string(data), `const version = "`+c[1]+`";`) {
				t.Errorf("%s of %s has another version: %v", file, c[0], err)
			}
		}
	}
	before, err := os.Stat(filepath.Join(dir, "popup.css"))
	if err != nil {
		t.Fatal(err)
	}
	if err := Put(dir, "0.20.0"); err != nil {
		t.Fatal(err)
	}
	// A browser sees another file there when it was written once more.
	if after, err := os.Stat(filepath.Join(dir, "popup.css")); err != nil || !os.SameFile(before, after) {
		t.Errorf("popup.css was written although it is the same: %v", err)
	}
	// What is not from here stays.
	other := filepath.Join(dir, "mine.txt")
	if err := os.WriteFile(other, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Delete(dir); err != nil {
		t.Fatal(err)
	}
	if all, err := os.ReadDir(dir); err != nil || len(all) != 1 || all[0].Name() != "mine.txt" {
		t.Errorf("%v %v", all, err)
	}
	if err := os.Remove(other); err != nil {
		t.Fatal(err)
	}
	if err := Delete(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("the folder is still there: %v", err)
	}
}

// message is what a browser writes.
func message(text string) []byte {
	return append(binary.NativeEndian.AppendUint32(nil, uint32(len(text))), text...)
}

// TestServe has a browser ask for something, and things that no browser sends.
func TestServe(t *testing.T) {
	var out bytes.Buffer
	var got Wish
	said := Answer{Title: "It is a <b>library</b>", Choices: []Choice{{Label: "Turn it on", Do: "on"}}}
	if err := Serve(bytes.NewReader(message(`{"do":"open","address":"https://contoso.sharepoint.com/x?a=1&b=2"}`)), &out, func(w Wish) Answer { got = w; return said }); err != nil {
		t.Fatal(err)
	}
	if got != (Wish{Do: "open", Address: "https://contoso.sharepoint.com/x?a=1&b=2"}) {
		t.Errorf("%+v", got)
	}
	var back Answer
	if size := binary.NativeEndian.Uint32(out.Bytes()); int(size) != out.Len()-4 || json.Unmarshal(out.Bytes()[4:], &back) != nil || back.Title != said.Title || !slices.Equal(back.Choices, said.Choices) {
		t.Errorf("%d bytes: %q", size, out.Bytes())
	}
	for name, in := range map[string][]byte{"nothing": nil, "half a length": {1, 0}, "less than it says": message(`{"do":"open"}`)[:9], "too much": {0xff, 0xff, 0xff, 0xff}, "no JSON": message("open")} {
		out.Reset()
		if err := Serve(bytes.NewReader(in), &out, func(Wish) Answer { t.Errorf("%s: it was asked for something", name); return Answer{} }); err == nil || out.Len() > 0 {
			t.Errorf("%s: %v, %q", name, err, out.Bytes())
		}
	}
}

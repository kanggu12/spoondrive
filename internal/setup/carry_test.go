package setup

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// packed makes a setup file with two files in it.
func packed(t *testing.T) (name string, whole []byte) {
	t.Helper()
	dir := t.TempDir()
	for name, text := range map[string]string{"one": "the program", "two": "the license"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	files := map[string]string{"x64/spoondrive.exe": filepath.Join(dir, "one"), "LICENSE": filepath.Join(dir, "two")}
	if err := Pack(&out, bytes.NewReader(bytes.Repeat([]byte("MZ stub "), 1000)), files); err != nil {
		t.Fatal(err)
	}
	name = filepath.Join(dir, "setup.exe")
	if err := os.WriteFile(name, out.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return name, out.Bytes()
}

// TestCargo packs files behind a program and takes them out again.
func TestCargo(t *testing.T) {
	name, whole := packed(t)
	if _, again := packed(t); !bytes.Equal(whole, again) {
		t.Error("the same files gave another setup file")
	}
	if !bytes.HasPrefix(whole, []byte("MZ stub ")) {
		t.Error("it does not begin with the program")
	}
	// A signature goes behind all of it, and what is before it stays readable.
	for _, signed := range []bool{false, true} {
		if signed {
			if err := os.WriteFile(name, append(whole, make([]byte, 9000)...), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		c, err := Open(name)
		if err != nil {
			t.Fatalf("signed %v: %v", signed, err)
		}
		if b, err := c.Read("x64/spoondrive.exe"); err != nil || string(b) != "the program" {
			t.Errorf("signed %v: read %q, %v", signed, b, err)
		}
		if _, err := c.Read("arm64/spoondrive.exe"); !errors.Is(err, ErrEmpty) {
			t.Errorf("a file that is not in it: %v", err)
		}
		if found, err := c.Find("x64/*.exe"); err != nil || found != "x64/spoondrive.exe" {
			t.Errorf("found %q, %v", found, err)
		}
		if _, err := c.Find("*.msi"); !errors.Is(err, ErrEmpty) {
			t.Errorf("a pattern that fits nothing: %v", err)
		}
		c.Close()
	}
}

// TestDamagedCargo opens a setup file whose download ended early, and one in which a byte is another.
func TestDamagedCargo(t *testing.T) {
	name, whole := packed(t)
	if err := os.WriteFile(name, whole[:len(whole)-40], 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(name); !errors.Is(err, ErrEmpty) {
		t.Errorf("half of it: %v", err)
	}
	at := bytes.Index(whole, []byte("x64/spoondrive.exe")) + len("x64/spoondrive.exe") + 14
	whole[at] ^= 0xff
	if err := os.WriteFile(name, whole, 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if b, err := c.Read("x64/spoondrive.exe"); !errors.Is(err, ErrEmpty) {
		t.Errorf("a damaged file: %q, %v", b, err)
	}
}

func TestJoined(t *testing.T) {
	for _, one := range [][3]string{
		{``, `C:\a`, `C:\a`},
		{`C:\b`, `C:\a`, `C:\b;C:\a`},
		{`%USERPROFILE%\b;`, `C:\a`, `%USERPROFILE%\b;C:\a`},
		{`C:\b;c:\A;C:\c`, `C:\a`, `C:\b;c:\A;C:\c`},
		{`C:\a\;C:\c`, `C:\a`, `C:\a\;C:\c`},
		{`C:\ab`, `C:\a`, `C:\ab;C:\a`},
	} {
		if got := joined(one[0], one[1]); got != one[2] {
			t.Errorf("%q and %q: %q, not %q", one[0], one[1], got, one[2])
		}
	}
}

func TestNewer(t *testing.T) {
	order := []string{"", "0.9.0", "0.10.0-snapshot", "0.10.0", "0.10.1", "1.0.0"}
	for i, a := range order {
		for j, b := range order {
			if got := newer(a, b); got != (i > j) {
				t.Errorf("newer(%q, %q) is %v", a, b, got)
			}
		}
	}
}

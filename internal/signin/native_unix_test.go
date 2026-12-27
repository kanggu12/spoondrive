//go:build !windows

package signin

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestWhatWindowsSaysAboutItsBrowser(t *testing.T) {
	// As reg.exe writes it.
	kind := "\r\nHKEY_CURRENT_USER\\Software\\Microsoft\\Windows\\Shell\\Associations\\UrlAssociations\\https\\UserChoice\r\n    ProgId    REG_SZ    ChromeHTML\r\n\r\n"
	if got := value(kind); got != "ChromeHTML" {
		t.Errorf("%q", got)
	}
	command := "\r\nHKEY_CLASSES_ROOT\\ChromeHTML\\shell\\open\\command\r\n    (Default)    REG_SZ    \"C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe\" --single-argument %1\r\n\r\n"
	if got := program(value(command)); got != `C:\Program Files\Google\Chrome\Application\chrome.exe` {
		t.Errorf("%q", got)
	}
	if got := program(`C:\b\brave.exe --single-argument %1`); got != `C:\b\brave.exe` {
		t.Errorf("%q", got)
	}
	if got := program(value("ERROR: The system was unable to find the specified registry key or value.\r\n")); got != "" {
		t.Errorf("%q", got)
	}
}

func TestWhatACompanyTurnedOff(t *testing.T) {
	const said = "\r\nHKEY_LOCAL_MACHINE\\SOFTWARE\\Policies\\Microsoft\\Edge\r\n    RemoteDebuggingAllowed    REG_DWORD    "
	for text, want := range map[string]bool{
		said + "0x0\r\n\r\n": true,
		said + "0x1\r\n\r\n": false,
		"ERROR: The system was unable to find the specified registry key or value.\r\n": false,
		"": false,
	} {
		if got := off(text); got != want {
			t.Errorf("%q: %v", text, got)
		}
	}
}

func TestTheBrowserBehindAnEntry(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"microsoft-edge-stable", "brave-browser-stable", "chromium", "firefox", "flatpak"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// The lines are those of the packages.
	for i, one := range []struct{ run, want string }{
		{dir + "/microsoft-edge-stable %U", "Microsoft Edge"},
		{dir + "/brave-browser-stable %U", "Brave"},
		{"env BAMF_DESKTOP_FILE_HINT=/var/lib/snapd/desktop/applications/chromium_chromium.desktop " + dir + "/chromium %U", "Chromium"},
		{dir + "/firefox %u", ""},
		{dir + "/flatpak run --branch=stable com.google.Chrome @@u %U @@", ""},
		{dir + "/vivaldi-stable %U", ""},
	} {
		entry := fmt.Sprintf("com.example.Browser%d.desktop", i)
		if err := os.WriteFile(filepath.Join(dir, entry), []byte("[Desktop Entry]\nName=Browser\nExec="+one.run+"\n\n[Desktop Action new]\nExec=other\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if b, ok := behind(entry, []string{dir + "/none", dir}); b.Name != one.want || ok != (one.want != "") {
			t.Errorf("%s: %+v %v", one.run, b, ok)
		}
	}
}

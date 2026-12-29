package cli

import (
	"io"
	"strings"
	"testing"
	"time"

	"github.com/kanggu12/spoondrive/internal/sharepoint"
)

// TestASignInEndsWithItsLine has pipes that stay open behind a sign-in, as that of the script for Windows does while its window is open.
func TestASignInEndsWithItsLine(t *testing.T) {
	line := strings.TrimSuffix(sharepoint.Written("https://contoso.sharepoint.com", "FedAuth=77u/abc=; rtFa=def="), "\n")
	for _, text := range []string{line + "\n", line + "\r\n", "\ufeff" + line + "\r\n"} {
		in, out := io.Pipe()
		go func() { _, _ = io.WriteString(out, text) }()
		got := make(chan string, 1)
		go func() { said, _ := handedOn(in); got <- said }()
		select {
		case said := <-got:
			if said != text {
				t.Errorf("%q came as %q", text, said)
			}
		case <-time.After(5 * time.Second):
			t.Errorf("%q: it waits for the end of the pipe", text)
		}
		in.Close()
	}
	// Everything else can go on in the next line, and one can be missing at the end.
	for _, text := range []string{line, "", "curl 'https://contoso.sharepoint.com/' \\\n  -b 'FedAuth=77u/abc=; rtFa=def='\n", "FedAuth=77u/abc=\nrtFa=def=\n", "\n" + line + "\n"} {
		if said, err := handedOn(strings.NewReader(text)); said != text || err != nil {
			t.Errorf("%q came as %q %v", text, said, err)
		}
	}
}

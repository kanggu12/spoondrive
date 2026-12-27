package cli

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/kanggu12/spoondrive/internal/drive"
	"github.com/kanggu12/spoondrive/internal/sharepoint"
	"github.com/kanggu12/spoondrive/internal/signin"
	"github.com/kanggu12/spoondrive/internal/version"
)

// withoutWindow is the way in that needs no browser on this computer.
const withoutWindow = "Without a window: spoondrive login --stdin"

// longest is how much text a sign-in may come in. A copied request has a few kilobytes.
const longest = 1 << 20

func isTerminal(f *os.File) bool {
	_, err := unix.IoctlGetTermios(int(f.Fd()), unix.TCGETS)
	return err == nil
}

// noScreen signs in where no window can be shown.
func (a *app) noScreen(host string) (string, string, sharepoint.Person, error) {
	if !isTerminal(a.stdin) {
		// Nobody is there to paste anything.
		return "", "", sharepoint.Person{}, &problem{code: failed, text: "this computer has no screen for a browser window",
			more: []string{"In a terminal, spoondrive login takes the sign-in from another computer."}, try: "spoondrive help login"}
	}
	const why = "this computer has no screen"
	if a.abroad() {
		return "", "", sharepoint.Person{}, wrong("spoondrive help login", why+" for a browser window")
	}
	a.line("Window", plain, "none, because "+why)
	return a.byHand(host)
}

// abroad says whether the sign-in is for another computer. Then the window of this one is wanted, and
// the steps that lead to a third would help nobody.
func (a *app) abroad() bool { return a.has("copy") || a.has("print") }

// noWindow signs in where a window should open and does not. The problem says why, and helps is what
// the command does that it names.
func (a *app) noWindow(host, helps string, p *problem) (string, string, sharepoint.Person, error) {
	// Whoever asked for one browser wants to hear about that one.
	if !isTerminal(a.stdin) || a.has("browser") || a.abroad() {
		return "", "", sharepoint.Person{}, p
	}
	a.line("Window", plain, "none")
	why := []string{strings.ToUpper(p.text[:1]) + p.text[1:] + "."}
	for _, line := range p.more {
		if line != withoutWindow {
			why = append(why, line)
		}
	}
	a.finish()
	fmt.Fprintf(a.err, "\n%s\n", clean(strings.Join(why, "\n")))
	if helps != "" {
		fmt.Fprintf(a.err, "%s %s\n", a.mark(dim, helps), clean(p.try))
	}
	return a.byHand(host)
}

// released is a version that has its files on GitHub.
var released = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)

// steps says how to bring a sign-in from another computer: with a line that opens a window there,
// and with nothing but the browser.
func steps(host, version string) string {
	start := signin.Start(host)
	from := "https://raw.githubusercontent.com/kanggu12/spoondrive/main/scripts/signin"
	if released.MatchString(version) {
		from = strings.Replace(from, "main", "v"+version, 1)
	}
	host = strings.TrimPrefix(host, "https://")
	windows, others, own := "irm "+from+".ps1 | iex", " | bash", "spoondrive login --copy"
	if host != "" {
		windows = "& ([scriptblock]::Create((irm " + from + ".ps1))) " + host
		others += " -s -- " + host
		own = "spoondrive login " + host + " --copy"
	}
	return fmt.Sprintf(`
Sign in on any computer with a browser. One line there opens a window, and puts
a code on the clipboard once you are signed in.

  On Windows:

    powershell -c "%s"

  On macOS or Linux:

    curl -fsSL %s.sh%s

  With spoondrive, also on WSL:

    %s

Or with nothing but the browser there:

  1. Open %s and sign in.
  2. Press F12 (Cmd-Option-I on a Mac), choose Network, and load the page again.
  3. Right-click the first line of the list, and choose Copy, Copy as cURL.

Paste it here and press Enter. What you paste is not shown.
`, windows, from, others, own, start)
}

// byHand signs in with what somebody copied out of a browser. At a terminal it says how, and asks
// again when that was something else.
func (a *app) byHand(host string) (at, cookie string, who sharepoint.Person, err error) {
	if !isTerminal(a.stdin) {
		text, err := io.ReadAll(io.LimitReader(a.stdin, longest))
		if err != nil {
			return "", "", who, err
		}
		at, cookie, who, _, err = a.understand(host, string(text))
		return at, cookie, who, err
	}
	a.finish()
	fmt.Fprint(a.err, steps(host, version.Version))
	for {
		text, err := a.paste()
		if err != nil {
			return "", "", who, err
		}
		at, cookie, who, again, err := a.understand(host, text)
		a.erase()
		if !again {
			a.say("")
			return at, cookie, who, err
		}
		fmt.Fprintf(a.err, "\n%s %s\nPaste it again, or press Ctrl-C to stop.\n", a.mark(red, "spoondrive:"), clean(err.Error()))
	}
}

// understand takes the sign-in out of a text and tries it. again says that another text can help.
func (a *app) understand(host, text string) (at, cookie string, who sharepoint.Person, again bool, err error) {
	bad := func(format string, args ...any) (string, string, sharepoint.Person, bool, error) {
		return "", "", who, true, &problem{code: needLogin, text: fmt.Sprintf(format, args...), try: "spoondrive help login"}
	}
	cookie, at, err = sharepoint.CookieFrom(text)
	switch {
	case err != nil && strings.HasPrefix(strings.TrimSpace(text), "curl"):
		return bad("%v. The first line of the list has it, when the page was open and you were signed in", err)
	case err != nil:
		return bad("%v", err)
	case at != "" && at != host && host != "" && !a.guessed:
		return "", "", who, true, &problem{code: misused, text: fmt.Sprintf("this sign-in is for %s, and not for %s", bare(at), bare(host)),
			try: "spoondrive login " + short(at) + " --stdin"}
	case at == "" && host == "":
		return "", "", who, false, &problem{code: misused, text: "the text does not say which SharePoint it is for", try: "spoondrive login contoso.sharepoint.com --stdin"}
	case at == "":
		at = host
	}
	// A server can take its time, or ask for a pause first.
	a.wait("Sign-in", "asking whether it works")
	who, err = sharepoint.Try(a.ctx, at, cookie, version.Version)
	if errors.Is(err, drive.ErrSignedOut) {
		return bad("%s does not accept this sign-in. It has expired, or your company lets it work only where it was made", bare(at))
	}
	if a.ctx.Err() != nil {
		return "", "", who, false, a.ctx.Err()
	}
	if err != nil {
		return "", "", who, false, wrong("curl -I "+at, "%s", away(at, err))
	}
	return at, cookie, who, false, nil
}

// away says why a server does not answer, as far as this computer knows. The browser often gets
// through where this program does not, and then the reason is on this side.
func away(host string, err error) string {
	name := bare(host)
	if host == "" {
		name = "SharePoint"
	}
	var unknown x509.UnknownAuthorityError
	var refused *tls.CertificateVerificationError
	var on *net.OpError
	var lookup *net.DNSError
	switch {
	case errors.As(err, &unknown):
		return "this computer does not know the certificate that " + name + " answers with. The proxy of a company often brings its own, which has to be installed here too"
	case errors.As(err, &refused):
		return "the certificate that " + name + " answers with is not accepted: " + refused.Err.Error()
	case errors.As(err, &on) && on.Op == "proxyconnect":
		return "the proxy " + proxy(host) + " does not answer. It comes from HTTPS_PROXY"
	case strings.Contains(err.Error(), "Proxy Authentication Required"):
		return "the proxy " + proxy(host) + " wants a name and a password. They belong into HTTPS_PROXY: http://NAME:PASSWORD@" + proxy(host)
	case errors.As(err, &lookup):
		return "there is no server " + name + ", or this computer has no network"
	}
	return name + " does not answer"
}

// proxy is the one that leads to a server.
func proxy(host string) string {
	if host == "" {
		host = "https://sharepoint.com"
	}
	if to, err := url.Parse(host); err == nil {
		if by, err := http.ProxyFromEnvironment(&http.Request{URL: to}); err == nil && by != nil {
			return by.Host
		}
	}
	return "of this computer"
}

// paste reads what somebody pastes at the terminal.
func (a *app) paste() (string, error) {
	fd := int(a.stdin.Fd())
	was, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		return "", err
	}
	// It is as good as a password, so it does not show. And a terminal that puts lines together
	// drops what is longer than 4,095 characters, which such a request is.
	quiet := *was
	quiet.Lflag &^= unix.ECHO | unix.ICANON
	quiet.Cc[unix.VMIN], quiet.Cc[unix.VTIME] = 1, 0
	if err := unix.IoctlSetTermios(fd, unix.TCSETS, &quiet); err != nil {
		return "", err
	}
	defer unix.IoctlSetTermios(fd, unix.TCSETS, was)
	if a.typed == nil {
		// One for all pastes: a second reader would take from the first.
		pieces := make(chan string)
		a.typed = pieces
		go func() {
			defer close(pieces)
			for buf := make([]byte, 4096); ; {
				n, err := a.stdin.Read(buf)
				if err != nil {
					return
				}
				pieces <- string(buf[:n])
			}
		}()
	}
	text := ""
	for {
		// It has several lines. It is over when nothing follows after the end of one, and a line that
		// ends with one of these goes on, however long a slow connection takes to bring the rest.
		var over <-chan time.Time
		whole := strings.TrimRight(text, "\r\n")
		if whole != text && strings.TrimSpace(text) != "" && !strings.HasSuffix(whole, "\\") && !strings.HasSuffix(whole, "^") && !strings.HasSuffix(whole, "`") {
			over = time.After(300 * time.Millisecond)
		}
		select {
		case piece, more := <-a.typed:
			before, _, ended := strings.Cut(piece, "\x04")
			text += before
			if (!more || ended) && strings.TrimSpace(text) == "" {
				return "", context.Canceled
			}
			if !more || ended || len(text) > longest {
				return text, nil
			}
		case <-over:
			return text, nil
		case <-a.ctx.Done():
			return "", a.ctx.Err()
		}
	}
}

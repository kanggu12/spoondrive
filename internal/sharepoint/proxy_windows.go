package sharepoint

import (
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The browser goes through the proxy that is in the settings of Windows, and what it can reach, this program has to reach
// too. The variables that other programs know come first.

var (
	winhttp     = windows.NewLazySystemDLL("winhttp.dll")
	kernel32    = windows.NewLazySystemDLL("kernel32.dll")
	getSettings = winhttp.NewProc("WinHttpGetIEProxyConfigForCurrentUser")
	openSession = winhttp.NewProc("WinHttpOpen")
	closeHandle = winhttp.NewProc("WinHttpCloseHandle")
	getProxy    = winhttp.NewProc("WinHttpGetProxyForUrl")
	globalFree  = kernel32.NewProc("GlobalFree")
)

// These are of winhttp.h.
type (
	proxySettings struct {
		detect             int32
		script, list, past *uint16
	}
	proxyOptions struct {
		flags, how uint32
		script     *uint16
		_          uintptr
		_          uint32
		logon      int32
	}
	proxyAnswer struct {
		access     uint32
		list, past *uint16
	}
)

const (
	noProxy    = 1 // WINHTTP_ACCESS_TYPE_NO_PROXY
	byDetect   = 1 // WINHTTP_AUTOPROXY_AUTO_DETECT
	byScript   = 2 // WINHTTP_AUTOPROXY_CONFIG_URL
	dhcpAndDNS = 3
)

// fromEnvironment says whether somebody chose a proxy, or none, with the variables.
func fromEnvironment() bool {
	return slices.ContainsFunc([]string{"HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY"}, func(name string) bool { return os.Getenv(name) != "" })
}

// ProxySource says where the way out comes from.
func ProxySource() string {
	if fromEnvironment() {
		return "HTTPS_PROXY"
	}
	return "the proxy settings of Windows"
}

// wayOut remembers the proxy for one server.
type wayOut struct {
	host string

	mu     sync.Mutex
	at     time.Time
	by     *url.URL
	asking chan struct{}
}

// The settings are asked again after this, because a laptop goes from the office to somewhere else. A script of a company can
// take a while to arrive, and nobody waits longer for it than patience.
const lasts, patience = time.Minute, 5 * time.Second

func newProxy(host string) proxyFunc {
	if fromEnvironment() {
		return http.ProxyFromEnvironment
	}
	w := &wayOut{host: host}
	return w.proxy
}

func (w *wayOut) proxy(*http.Request) (*url.URL, error) {
	w.mu.Lock()
	first := w.at.IsZero()
	if w.asking == nil && (first || time.Since(w.at) > lasts) {
		asking := make(chan struct{})
		w.asking = asking
		go func() {
			by := ofWindows(w.host)
			w.mu.Lock()
			w.by, w.at, w.asking = by, time.Now(), nil
			w.mu.Unlock()
			close(asking)
		}()
	}
	asking := w.asking
	w.mu.Unlock()
	if first && asking != nil {
		select {
		case <-asking:
		case <-time.After(patience):
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.by, nil
}

// ofWindows asks Windows for the way to a server. nil is the direct one.
func ofWindows(host string) *url.URL {
	to, err := url.Parse(host)
	if err != nil {
		return nil
	}
	if ip := net.ParseIP(to.Hostname()); ip != nil && ip.IsLoopback() || to.Hostname() == "localhost" {
		return nil
	}
	var s proxySettings
	if ok, _, _ := getSettings.Call(uintptr(unsafe.Pointer(&s))); ok == 0 {
		return nil
	}
	defer free(s.script, s.list, s.past)
	// A script comes first, as in the browser, and then what somebody wrote down.
	if s.script != nil {
		if by, found := asked(host, proxyOptions{flags: byScript, script: s.script, logon: 1}, to); found {
			return by
		}
	}
	if s.list != nil {
		return choose(windows.UTF16PtrToString(s.list), wide(s.past), to)
	}
	if s.detect != 0 {
		by, _ := asked(host, proxyOptions{flags: byDetect, how: dhcpAndDNS, logon: 1}, to)
		return by
	}
	return nil
}

// asked has Windows run the script of a company for a server.
func asked(host string, how proxyOptions, to *url.URL) (*url.URL, bool) {
	name, _ := windows.UTF16PtrFromString("spoondrive")
	session, _, _ := openSession.Call(uintptr(unsafe.Pointer(name)), noProxy, 0, 0, 0)
	if session == 0 {
		return nil, false
	}
	defer closeHandle.Call(session)
	at, err := windows.UTF16PtrFromString(host + "/")
	if err != nil {
		return nil, false
	}
	var a proxyAnswer
	if ok, _, _ := getProxy.Call(session, uintptr(unsafe.Pointer(at)), uintptr(unsafe.Pointer(&how)), uintptr(unsafe.Pointer(&a))); ok == 0 {
		return nil, false
	}
	defer free(a.list, a.past)
	if a.list == nil {
		return nil, true
	}
	return choose(windows.UTF16PtrToString(a.list), wide(a.past), to), true
}

// choose takes the proxy for a server out of what Windows writes: "proxy:8080", or "http=one:80;https=two:80", with those
// that need none in a list such as "*.contoso.com;<local>".
func choose(list, past string, to *url.URL) *url.URL {
	split := func(s string) []string {
		return strings.FieldsFunc(s, func(r rune) bool { return r == ';' || r == ' ' })
	}
	name := strings.ToLower(to.Hostname())
	for _, p := range split(strings.ToLower(past)) {
		if p == "<local>" && !strings.Contains(name, ".") {
			return nil
		}
		if _, bare, found := strings.Cut(p, "://"); found {
			p = bare
		}
		if fits, _ := path.Match(p, name); fits {
			return nil
		}
	}
	for _, one := range split(list) {
		kind, by, named := strings.Cut(one, "=")
		if !named {
			by = one
		} else if !strings.EqualFold(kind, to.Scheme) {
			continue
		}
		if !strings.Contains(by, "://") {
			by = "http://" + by
		}
		if u, err := url.Parse(by); err == nil && u.Host != "" {
			return u
		}
	}
	return nil
}

func wide(p *uint16) string {
	if p == nil {
		return ""
	}
	return windows.UTF16PtrToString(p)
}

func free(all ...*uint16) {
	for _, p := range all {
		if p != nil {
			globalFree.Call(uintptr(unsafe.Pointer(p)))
		}
	}
}

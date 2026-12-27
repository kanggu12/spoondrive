//go:build !windows

package sharepoint

import "net/http"

// newProxy returns the way out for the requests to a server.
func newProxy(string) proxyFunc { return http.ProxyFromEnvironment }

// ProxySource says where the way out comes from.
func ProxySource() string { return "HTTPS_PROXY" }

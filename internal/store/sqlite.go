package store

import (
	"fmt"
	"net/url"
	"path/filepath"
)

// SQLiteDSN returns the address of a SQLite file for the modernc driver. Each connection waits busyMs milliseconds for a lock; params adds its own settings.
// A relative path stays relative to the current directory. It goes in the address without the "//" that starts a host name, because SQLite reads the first part of a path after "//" as a host name.
// The driver runs the pragmas in order, so busy_timeout comes first: a later pragma that needs a lock then waits for it.
func SQLiteDSN(path string, busyMs int, params url.Values) string {
	query := url.Values{"_pragma": {fmt.Sprintf("busy_timeout(%d)", busyMs)}}

	for key, values := range params {
		for _, value := range values {
			query.Add(key, value)
		}
	}

	address := &url.URL{Scheme: "file", Path: path, RawQuery: query.Encode()}
	if !filepath.IsAbs(path) {
		address = &url.URL{Scheme: "file", Opaque: address.EscapedPath(), RawQuery: address.RawQuery}
	}

	return address.String()
}

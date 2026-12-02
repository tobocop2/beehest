package store

import (
	"fmt"
	"net/url"
	"path/filepath"
)

// SQLiteDSN returns the address of a SQLite file for the modernc driver, with busy_timeout of busyMs set before the pragmas of params.
func SQLiteDSN(path string, busyMs int, params url.Values) string {
	query := url.Values{"_pragma": {fmt.Sprintf("busy_timeout(%d)", busyMs)}}

	for key, values := range params {
		for _, value := range values {
			query.Add(key, value)
		}
	}

	address := &url.URL{Scheme: "file", Path: path, RawQuery: query.Encode()}
	// A relative path stays relative to the current directory and is opaque, because SQLite reads the first part of a path after "//" as a host name.
	if !filepath.IsAbs(path) {
		address = &url.URL{Scheme: "file", Opaque: address.EscapedPath(), RawQuery: address.RawQuery}
	}

	return address.String()
}

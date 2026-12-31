package config

import (
	"net/url"
	"strings"

	"github.com/tobocop2/beehest/internal/model"
)

// databaseVar is the one setting that puts the state of beehest on Postgres. It is an environment variable and never a config key, so the password is never in a file.
const databaseVar = model.DatabaseVar

// redacted replaces the password in a text that Redact cleans.
const redacted = "***"

// Database says where the state of beehest lives. The zero value is the SQLite files of the state folder.
// Every copy of one Database shares one pool of connections, which Pool returns. A caller parses the address once and passes the Database down.
type Database struct {
	address *url.URL
	shared  *sharedPool
}

// ParseDatabase decodes a Postgres address. A refusal names the variable and, for a wrong scheme, the scheme. It never holds the address, which holds the password.
func ParseDatabase(raw string) (Database, error) {
	address, err := url.Parse(raw)
	if err != nil {
		return Database{}, refuse("%s is not an address that beehest reads. Write it as postgres://user:password@host:5432/name, or unset it to keep the SQLite files of the state folder.", databaseVar)
	}

	if address.Scheme != "postgres" && address.Scheme != "postgresql" {
		return Database{}, refuse("%s has the scheme %q, and beehest reads only postgres:// and postgresql:// addresses. Write one of them, or unset it to keep the SQLite files of the state folder.", databaseVar, address.Scheme)
	}

	return Database{address: address, shared: &sharedPool{}}, nil
}

// DatabaseOf reads BEEHEST_DATABASE_URL from env. An unset or empty variable gives the zero Database, which is SQLite.
func DatabaseOf(env map[string]string) (Database, error) {
	raw := env[databaseVar]
	if raw == "" {
		return Database{}, nil
	}

	return ParseDatabase(raw)
}

// Postgres reports whether the state lives in a Postgres database.
func (d Database) Postgres() bool { return d.address != nil }

// Host returns the host name of the server, for a message. The zero Database has none.
func (d Database) Host() string {
	if d.address == nil {
		return ""
	}

	return d.address.Hostname()
}

// URL returns the address for the driver. It holds the password, so it never goes into a message.
func (d Database) URL() string {
	if d.address == nil {
		return ""
	}

	return d.address.String()
}

// URLWith is URL with one more setting at the end of its query. The driver takes the last value of a setting. The zero Database has no address.
func (d Database) URLWith(setting string) string {
	if d.address == nil {
		return ""
	}

	longer := *d.address
	// The driver refuses an empty pair, and an address can end in the separator.
	longer.RawQuery = strings.TrimPrefix(strings.TrimSuffix(longer.RawQuery, "&")+"&"+setting, "&")

	return longer.String()
}

// Named returns the Database with the same server and role and the database name instead. The zero Database stays the zero Database.
func (d Database) Named(name string) Database {
	if d.address == nil {
		return d
	}

	renamed := *d.address
	renamed.Path = "/" + name
	renamed.RawPath = ""

	return Database{address: &renamed, shared: &sharedPool{}}
}

// Redact returns text with the password of the address replaced, for an error that a driver wrote.
func (d Database) Redact(text string) string {
	if d.address == nil {
		return text
	}

	password, found := d.address.User.Password()
	if !found || password == "" {
		return text
	}

	return strings.ReplaceAll(text, password, redacted)
}

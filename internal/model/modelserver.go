package model

import (
	"errors"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// maxURLPort is the largest TCP port.
const maxURLPort = 65535

// ParseBaseURL reads the address of a model server. It refuses an address whose port beehest cannot open and an address that can carry a secret.
// Its error holds no part of the address.
func ParseBaseURL(base string) (*url.URL, error) {
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return nil, errors.New("write it as an address with http or https and a host, such as http://127.0.0.1:8080")
	}

	if u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return nil, errors.New("it holds a user name, a password, a query or a fragment. Remove it, and name the variable that holds the key in `api_key_env`")
	}

	return u, checkHostAndPort(u)
}

// checkHostAndPort refuses a port outside 1 to 65535, and a host that names this machine in a form for which the sandbox opens no port.
func checkHostAndPort(u *url.URL) error {
	if port := u.Port(); port != "" {
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > maxURLPort {
			return errors.New("its port is not a number from 1 to 65535")
		}
	}

	if !LoopbackHost(u.Hostname()) && UnopenedHost(u.Hostname()) {
		return errors.New("it writes this machine in a form for which the sandbox opens no port. Write the host as 127.0.0.1 or localhost")
	}

	return nil
}

// CheckKeyEnv refuses a name that is not the name of a variable, or that does not mark a secret: beehest removes the value of a variable from its output
// only when its name marks a secret. It also refuses a name of StepDeniedEnv, because the step gets the key. Its error does not quote the name, because a
// key written there by mistake would be printed.
func CheckKeyEnv(name string) error {
	if slices.Contains(StepDeniedEnv(), name) {
		return errors.New("no step gets this variable, because it holds a forge token, the SSH agent or the database. Give the key of the model server a variable of its own, such as LOCAL_MODEL_KEY")
	}

	if !envNamePattern.MatchString(name) || !SecretEnvName(name) {
		return errors.New("write the name of a variable that ends in _KEY or holds TOKEN or SECRET, such as LOCAL_MODEL_KEY. Write no key here")
	}

	return nil
}

// LoopbackHost reports whether the host is localhost or a loopback address.
func LoopbackHost(host string) bool {
	ip := net.ParseIP(host)

	return host == "localhost" || (ip != nil && ip.IsLoopback())
}

// UnopenedHost reports whether a host that is no LoopbackHost has a form that can name this machine: localhost in capitals, with a dot at its end or below
// another name, the unspecified address, or digits and dots that are no full address. The last form can also name another machine, as 10.1 does.
func UnopenedHost(host string) bool {
	name, ip := strings.ToLower(strings.TrimSuffix(host, ".")), net.ParseIP(host)
	if ip != nil {
		return ip.IsUnspecified()
	}

	return name == "localhost" || strings.HasSuffix(name, ".localhost") || strings.Trim(name, "0123456789.") == ""
}

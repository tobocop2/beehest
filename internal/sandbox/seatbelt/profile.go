// Package seatbelt is the sandbox enforcer for macOS. It runs the command under sandbox-exec with a Seatbelt profile that beehest generates from the plan.
//
// The profile denies everything by default and then allows what the plan lists: reads by path, writes by path (a write path is readable too), and TCP
// connect to the port of the allow-list proxy on localhost. It grants no unix socket, so a command reaches no socket outside the plan, a pathname socket
// or any other. Seatbelt lets a program stat any path (file-read-metadata), so a command can learn that a file exists but cannot read it.
// A command reads the arguments, the environment, the path and the open files of itself only. It can list the number and the short name of each process.
// A command signals the processes of its own sandbox only, so `timeout` can end a step. Each start of sandbox-exec is a sandbox of its own, also with the same profile.
//
// Each pattern of DenyRead then gets a deny rule for read and write, after the allow rules, so a file that matches is closed inside a folder that the plan opens.
//
// Each path of DenyWrite gets a deny rule for write, also after the allow rules, so it stays readable and cannot be changed, moved or removed. Each folder of
// the plan that holds such a path can be written, and it cannot be moved or removed, because the closed path would go with it.
//
// The text of the profile holds no path. Each path of the plan is passed to sandbox-exec as a -D parameter that the profile reads with (param "name"),
// so a path with a quote, a parenthesis or a newline cannot add a rule. A deny pattern is passed as the regular expression that it becomes.
//
// sandbox-exec is deprecated by Apple, and it is still part of every macOS. If the program is missing, or the system refuses the profile, Check says that the
// enforcer cannot run, and a gate under the sandbox is refused. It is never run unconfined.
package seatbelt

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tobocop2/beehest/internal/sandbox"
)

// Name is the name of this enforcer in sandbox_enforcer.
const Name = "seatbelt"

// header is the part of the profile that does not depend on the plan: deny by default, then what every program needs to start and to run.
// The kern.procargs rule and the process-info rules work only together: with one of them alone, macOS still gives a command the environment of another process.
const header = `(version 1)
(deny default)
(allow process-exec)
(allow process-fork)
(allow signal (target same-sandbox))
(allow sysctl-read)
(deny sysctl-read (sysctl-name-prefix "kern.procargs"))
(deny process-info*)
(allow process-info* (target self))
(allow mach-lookup
	(global-name "com.apple.system.opendirectoryd.libinfo")
	(global-name "com.apple.system.logger")
	(global-name "com.apple.logd")
	(global-name "com.apple.system.notification_center")
	(global-name "com.apple.cfprefsd.daemon")
	(global-name "com.apple.diagnosticd"))
(allow ipc-posix-shm-read-data)
(allow file-read-metadata)
(allow file-ioctl)
(allow file-read-data (literal "/"))
`

// keychainRule is the rule that a plan with Keychain adds: the lookup of securityd, the one Mach service that a read of the login Keychain needs.
const keychainRule = "(allow mach-lookup (global-name \"com.apple.SecurityServer\"))\n"

// keychainFileRule is the second rule of a plan with Keychain: the read of one file, the login keychain. The client reads the file itself, so the service alone does
// not give it the login. The path comes as a -D parameter, like each path of the profile.
const keychainFileRule = "(allow file-read* (literal (param \"KEYCHAIN\")))\n"

// loginKeychain returns the login keychain of the user who runs beehest, and false when the home folder is unknown.
func loginKeychain() (string, bool) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", false
	}

	return filepath.Join(home, "Library", "Keychains", "login.keychain-db"), true
}

// systemRead lists the folders of macOS that every program loads from at start, whatever the plan reads: the system frameworks, the shared cache of the
// libraries, the time zones and the choice of /bin/sh. None of them holds data of a person. The plan names every other path, /etc and /usr included.
func systemRead() []string {
	return []string{"/System", "/Library/Apple", "/private/var/db/dyld", "/private/var/db/timezone", "/private/var/select"}
}

// Profile returns the Seatbelt profile for a plan and the -D arguments that give the profile its paths and its port. port is the port of the allow-list
// proxy, or 0 when the plan has no network. The text depends on the number of paths, and on the folders between a closed path and the write folder that holds it.
func Profile(plan sandbox.Plan, port int) (text string, defines []string) {
	var b strings.Builder

	b.WriteString(header)

	reads := append(systemRead(), plan.Read...)
	defines = rules(&b, "R", "file-read*", reads, resolve, defines)
	defines = rules(&b, "W", "file-read* file-write*", plan.Write, resolveFolder, defines)

	if plan.Keychain {
		defines = keychainRules(&b, defines)
	}

	defines = proxyRule(&b, port, defines)
	defines = loopbackRules(&b, plan, defines)
	defines = closures(&b, plan, defines)
	defines = denials(&b, plan.DenyRead, defines)

	return b.String(), defines
}

// keychainRules writes the two rules of a plan with Keychain and adds the -D argument of the file. With no home folder it writes the lookup only: the file stays closed.
func keychainRules(b *strings.Builder, defines []string) []string {
	b.WriteString(keychainRule)

	path, ok := loginKeychain()
	if !ok {
		return defines
	}

	b.WriteString(keychainFileRule)

	return append(defines, "KEYCHAIN="+resolve(path))
}

// proxyRule writes the rule that lets the command connect to the port of the allow-list proxy on localhost, and adds its -D argument. A port of 0 adds nothing.
func proxyRule(b *strings.Builder, port int, defines []string) []string {
	if port <= 0 {
		return defines
	}

	b.WriteString("(allow network-outbound (remote ip (string-append \"localhost:\" (param \"PORT\"))))\n")

	return append(defines, "PORT="+strconv.Itoa(port))
}

// listenParam is the name of the -D argument that holds the port that the command listens on.
const listenParam = "LISTEN"

// loopbackRules writes the rule that lets the command connect to each loopback port of the plan on localhost, and for the port that the command listens on the
// rules that also let it bind the port and take connections on it, and adds the -D arguments. No other port opens. Seatbelt reads localhost as every address
// of this host, so a port of the plan also opens on the other addresses of the host itself.
func loopbackRules(b *strings.Builder, plan sandbox.Plan, defines []string) []string {
	for i, port := range plan.Loopback {
		name := "L" + strconv.Itoa(i)
		fmt.Fprintf(b, "(allow network-outbound (remote ip %s))\n", localhost(name))

		defines = append(defines, name+"="+strconv.Itoa(port))
	}

	if plan.Listen == 0 {
		return defines
	}

	address := localhost(listenParam)
	fmt.Fprintf(b, "(allow network-bind (local ip %s))\n(allow network-inbound (local ip %s))\n(allow network-outbound (remote ip %s))\n", address, address, address)

	return append(defines, listenParam+"="+strconv.Itoa(plan.Listen))
}

// localhost is the address of the profile for the port in the -D argument name, on localhost.
func localhost(name string) string {
	return fmt.Sprintf("(string-append \"localhost:\" (param %q))", name)
}

// closures writes one deny rule for the write of each closed path of the plan, after the allow rules, and one for the move and the removal of each folder that
// must stay in its place (see sandbox.Plan.FixedFolders), and adds the -D arguments. A path that does not exist yet is closed as well.
func closures(b *strings.Builder, plan sandbox.Plan, defines []string) []string {
	closed := resolveFolders(plan.DenyWrite)

	for i, path := range closed {
		name := "C" + strconv.Itoa(i)
		fmt.Fprintf(b, "(deny file-write* (%s (param %q)))\n", filter(path), name)

		defines = append(defines, name+"="+path)
	}

	for i, folder := range (sandbox.Plan{Write: resolveFolders(plan.Write), DenyWrite: closed}).FixedFolders() {
		name := "H" + strconv.Itoa(i)
		fmt.Fprintf(b, "(deny file-write-unlink (literal (param %q)))\n", name)

		defines = append(defines, name+"="+folder)
	}

	return defines
}

// resolveFolders returns resolveFolder of each path.
func resolveFolders(paths []string) []string {
	out := make([]string, 0, len(paths))
	for _, path := range paths {
		out = append(out, resolveFolder(path))
	}

	return out
}

// denials writes one deny rule for each pattern, after the allow rules, and adds its -D argument. The last rule that matches a path decides, so a file that
// matches a pattern is closed for read and write inside a folder that the plan opens, also when it does not exist yet.
func denials(b *strings.Builder, patterns, defines []string) []string {
	for i, pattern := range patterns {
		name := "D" + strconv.Itoa(i)
		fmt.Fprintf(b, "(deny file-read* file-write* (regex (param %q)))\n", name)

		defines = append(defines, name+"="+patternRegex(resolvePattern(pattern)))
	}

	return defines
}

// resolvePattern follows the symbolic links of the folder that holds the pattern, as resolve does for a path of an allow rule: the part before the first
// segment with a glob character. The folder is read as the path that its quoted text names, so a folder with a bracket in its name is that folder.
func resolvePattern(pattern string) string {
	folder, rest := sandbox.SplitPattern(pattern)
	resolved := sandbox.QuoteGlob(resolve(sandbox.UnquoteGlob(folder)))

	if rest == "" {
		return resolved
	}

	return resolved + "/" + rest
}

// patternRegex returns the regular expression for the whole path that a pattern names: "**/" is any number of folders, "*" is any run of characters inside
// a name, a backslash quotes the character after it, and the letters of the last segment match in either case. Every other character stands for itself.
func patternRegex(pattern string) string {
	nameStart := strings.LastIndex(pattern, "/") + 1

	return "^" + globRegex(pattern[:nameStart], false) + globRegex(pattern[nameStart:], true) + "$"
}

// globRegex turns the text of a pattern into a regular expression. With fold, each letter matches in both cases.
func globRegex(text string, fold bool) string {
	var b strings.Builder

	for rest := text; rest != ""; {
		expression, used := token(rest, fold)
		b.WriteString(expression)

		rest = rest[used:]
	}

	return b.String()
}

// token returns the regular expression for the first item of a pattern text, and the number of bytes that the item takes.
func token(rest string, fold bool) (expression string, used int) {
	switch {
	case strings.HasPrefix(rest, "**/"):
		return "(.*/)?", len("**/")
	case rest[0] == '*':
		return "[^/]*", 1
	case rest[0] == '\\' && len(rest) > 1:
		r, size := utf8.DecodeRuneInString(rest[1:])

		return literal(r, fold), 1 + size
	}

	r, size := utf8.DecodeRuneInString(rest)

	return literal(r, fold), size
}

// literal is the regular expression for one character: itself, or with fold the pair of its two cases.
func literal(r rune, fold bool) string {
	if lower, upper := unicode.ToLower(r), unicode.ToUpper(r); fold && lower != upper {
		return fmt.Sprintf("[%c%c]", lower, upper)
	}

	return regexp.QuoteMeta(string(r))
}

// rules writes one allow rule for each path and adds its -D argument, the path that real returns. A folder is allowed with all that lies below it, a file by itself.
func rules(b *strings.Builder, prefix, operations string, paths []string, real func(string) string, defines []string) []string {
	for i, path := range paths {
		name := prefix + strconv.Itoa(i)
		fmt.Fprintf(b, "(allow %s (%s (param %q)))\n", operations, filter(path), name)

		defines = append(defines, name+"="+real(path))
	}

	return defines
}

// filter returns the Seatbelt path filter for a path: subpath for a folder or a path that does not exist yet, literal for a file.
func filter(path string) string {
	info, err := os.Stat(path)
	if err == nil && !info.IsDir() {
		return "literal"
	}

	return "subpath"
}

// resolveFolder is resolve for a write path: it follows the links of the folder that holds the path. A path that a step replaced by a link opens nothing behind it.
func resolveFolder(path string) string {
	return filepath.Join(resolve(filepath.Dir(path)), filepath.Base(path))
}

// resolve follows the symbolic links of a path, because Seatbelt compares the real path (/tmp is /private/tmp). A path that does not exist is kept as it is.
func resolve(path string) string {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return path
	}

	return resolved
}

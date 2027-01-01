package gate

import (
	"slices"
	"strings"

	"github.com/tobocop2/beehest/internal/model"
)

const (
	// programMarker starts the line that the job writes when it refuses a head or fails the final check of the gate program. The reason follows.
	programMarker = "beehest-gate-program"

	// programCheck is the word that compares the gate paths with the base commit after the last head command.
	programCheck = "gpcompare"
)

// programFirst is the word that resolves git and the tools of the final check to absolute paths, before any head command runs.
// The words of the gate program use these paths and never a tool through the PATH, which head code can write.
func programFirst(tools Tools) string {
	return `gpabs() { for t in "$@"; do case $t in /*) ;; *) return 1 ;; esac; done; }; ` + tools.words() +
		`gpabs "$gpbin" "$gpenv" "$gpfind" "$gpsort" "$gpreadlink" "$gpcat" "$gptail" "$gpshasum" && ` +
		`case $gpshasum in */shasum) gpshaarg='-a 256' ;; *) gpshaarg= ;; esac`
}

// programGit is the word that defines the git of a job with a gate program, before its first git call. gpgit starts the resolved git through the
// resolved env with an empty environment and then only the variables of gitAllowed: of the caller it keeps PATH, HOME and TMPDIR, and drops every
// GIT_* variable. It also turns the hooks off with the setting model.GitHooksOff, but Apple Git 2.39 still runs a hook of the repository in git remote remove, so the empty
// template of each repository that the job makes (cloneWords, gpsnapshot) is what keeps hooks out. gpsrc is the git that reads the repository of the head and the address of the base:
// gpgit in a local job, and in a host job the git of the host with its config, which holds the credentials of the forge.
func programGit(local bool) string {
	src := `gpsrc() { "$gpbin" "$@"; }`
	if local {
		src = `gpsrc() { gpgit "$@"; }`
	}

	return `{ gpgit() { "$gpenv" -i ` + gitAllowed + ` "$gpbin" -c ` + model.GitHooksOff + ` "$@"; }; ` + src + `; }`
}

// gitAllowed is the whole environment of a git call of the job: no system or global config file, an empty XDG_CONFIG_HOME (gpempty, so no
// attributes or ignore file of the user), no replace refs and no prompt on a terminal.
const gitAllowed = `PATH="$PATH" HOME="$HOME" TMPDIR=` + model.TempExpr + ` GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null XDG_CONFIG_HOME="$gpempty" ` +
	`GIT_NO_REPLACE_OBJECTS=1 GIT_TERMINAL_PROMPT=0`

// gitWord is the one constructor of a git call in the words of a job. A job with a gate program calls gpgit (see programGit); a job with none
// runs the git of the PATH, as it did.
func gitWord(program bool, args string) string {
	if program {
		return "gpgit " + args
	}

	return "git " + args
}

// programShell defines the shell functions of the gate program. Git reads the private repository of the snapshot through gpgit (see programGit).
// The snapshot folder only feeds the overlay: the final compare never reads it. It reads the values that the job kept
// in shell variables (a path, a mode and a digest of the content or of the link target for each listed file). The final compare uses no git word
// and no tool through the PATH: it reads the digest, the execute bit and the kind of each file.
//
// The snapshot folder and the link targets are in no shell variable, because dash 0.5.13 in the C locale can change a value with letters outside
// ASCII. For that reason snapMark stands for the snapshot folder, which programOf writes as one literal word.
const programShell = `{
gpfail() { echo "` + programMarker + ` $*"; return 1; }
gphash() { set -- $("$gpshasum" $gpshaarg "$1"); printf %s "$1"; }
gplink() { set -- $("$gpreadlink" -n -- "$1" | "$gpshasum" $gpshaarg); printf %s "$1"; }
gpsnapshot() {
	mkdir -p @snap@/files && : > @snap@/manifest || return 1
	gpgit init -q --bare --template="$gpempty" @snap@/repo.git || return 1
	gpgit -C @snap@/repo.git fetch -q --no-tags -- "$PWD" "$gpsha" || gpsrc -C @snap@/repo.git fetch -q --no-tags -- "$gpurl" "$gpsha" || return 1
	[ "$(gpgit -C @snap@/repo.git rev-parse --verify -q "$gpsha^{commit}")" = "$gpsha" ] || return 1
	gpgit -C @snap@/repo.git ls-tree -r "$gpsha" -- $gppaths > @snap@/tree.txt || return 1
	gpwant=
	while IFS= read -r line; do
		meta=${line%%"$gptab"*}; path=${line#*"$gptab"}
		case $path in \"*) return 1 ;; esac
		set -- $meta
		[ "$2" = blob ] || return 1
		mkdir -p "$(dirname -- @snap@"/files/$path")" && gpgit -C @snap@/repo.git cat-file blob "$3" > @snap@"/files/$path" || return 1
		sum=$(gphash @snap@"/files/$path")
		gpwant="${gpwant}${gpwant:+$gpnl}$1$gptab$path$gptab$sum"
		printf '%s\t%s\n' "$1" "$path" >> @snap@/manifest
	done < @snap@/tree.txt
	gpwantlist=$(printf '%s\n' "$gpwant" | while IFS="$gptab" read -r m p s; do printf '%s\n' "$p"; done | LC_ALL=C "$gpsort")
}
gprefuse() {
	gpgit cat-file -e "$gpsha^{commit}" || gpsrc fetch -q --no-tags -- "$gpurl" "$gpsha"
	mb=$(gpgit merge-base HEAD "$gpsha") && [ -n "$mb" ] || { gpfail "the head has no merge base with the base commit $gpsha, so the gate program cannot be compared"; return 1; }
	changed=$(gpgit diff-tree -r --no-renames --name-only "$mb" HEAD -- $gppaths) || { gpfail "the gate program of the head cannot be compared with the base commit $gpsha"; return 1; }
	[ -z "$changed" ] || { gpfail "the head changed the gate program, paths $(printf %s "$changed" | paste -s -d ' ' -). The gate runs the program of the base commit. The owner lands a change of these paths, then the gate runs again"; return 1; }
}
gprestore() {
	while IFS="$gptab" read -r mode path; do
		mkdir -p -- "$(dirname -- "$path")" || return 1
		case $mode in
		120000) set -- "$(cat -- @snap@"/files/$path"; printf x)" && ln -s -- "${1%x}" "$path" ;;
		100755) cp -- @snap@"/files/$path" "$path" && chmod 755 "./$path" ;;
		*) cp -- @snap@"/files/$path" "$path" && chmod 644 "./$path" ;;
		esac || return 1
	done < @snap@/manifest
}
gpmode() {
	has=0; [ -n "$("$gpfind" -P "$2" -maxdepth 0 -perm -100)" ] && has=1
	want=0; [ "$1" = 100755 ] && want=1
	[ "$has" = "$want" ]
}
gpentry() {
	case $1 in
	120000) [ -L "$2" ] && [ "$(gplink "$2")" = "$3" ] ;;
	*) [ -f "$2" ] && [ ! -L "$2" ] && [ "$(gphash "$2")" = "$3" ] && gpmode "$1" "$2" ;;
	esac
}
gplist() {
	gpdisk=
	for p in $gppaths; do
		q=${p%/}
		case $q in */*) d=${q%/*}; b=${q##*/} ;; *) d=.; b=$q ;; esac
		[ -n "$("$gpfind" -P "$d" -maxdepth 1 -name "$b")" ] || continue
		[ -z "$("$gpfind" -P "$q" ! -type f ! -type l ! -type d)" ] || { gpfail "$p holds a file that is not a regular file, a link or a folder"; return 1; }
		found=$("$gpfind" -P "$q" ! -type d)
		[ -z "$found" ] || gpdisk="${gpdisk}${gpdisk:+$gpnl}$found"
	done
	gpdisk=$(printf '%s\n' "$gpdisk" | LC_ALL=C "$gpsort")
}
gpdiff() {
	printf '%s\n' "$1" | while IFS= read -r l; do case "$gpnl$2$gpnl" in *"$gpnl$l$gpnl"*) ;; *) printf '%s ' "$l" ;; esac; done
}
gpcompare() {
	gplist || return 1
	[ "$gpdisk" = "$gpwantlist" ] || { gpfail "the gate program changed while the gate ran: $(gpdiff "$gpdisk" "$gpwantlist")$(gpdiff "$gpwantlist" "$gpdisk")"; return 1; }
	bad=$(printf '%s\n' "$gpwant" | while IFS="$gptab" read -r mode path sum; do gpentry "$mode" "$path" "$sum" || { printf %s "$path"; break; }; done)
	[ -z "$bad" ] || { gpfail "the gate program changed while the gate ran: $bad"; return 1; }
}
}`

// snapMark is the place of the snapshot folder in programShell.
const snapMark = "@snap@"

// programOf is programShell for the clone folder of one job.
func programOf(clone string) string {
	return strings.ReplaceAll(programShell, snapMark, model.ShellQuote(clone+"/snap"))
}

// programBefore are the words after the checkout and before any head command: the values of the gate program, the functions, the snapshot of the
// listed paths at the base commit, the refusal of a head that changed them, the overlay that puts the base files in the copy, and the deletion of the snapshot.
func programBefore(project model.Project, cloneURL, clone, baseSHA string) []string {
	words := []string{
		"gpurl=" + model.ShellQuote(cloneURL) + "; gpsha=" + model.ShellQuote(baseSHA) +
			"; gppaths=" + model.ShellQuote(strings.Join(project.GateProgram, " ")) + `; gptab=$(printf '\t'); gpnl=$(printf '\nx'); gpnl=${gpnl%x}`,
		programOf(clone),
		`{ gpsnapshot || gpfail "the base commit ` + baseSHA + ` cannot be read, so the gate program cannot be copied from it"; }`,
		`gprefuse`,
	}

	for _, path := range project.GateProgram {
		quoted := model.ShellQuote(path)
		words = append(words, "{ "+gitWord(true, "rm -r -q -f --ignore-unmatch -- "+quoted)+" && rm -rf -- "+quoted+"; }")
	}

	return append(words, `{ gprestore || gpfail "the gate program of the base commit cannot be written into the copy"; }`)
}

// programResult is the result of a job that wrote a program marker line, or false when the log holds none.
func programResult(log string, project model.Project) (Result, bool) {
	for _, line := range strings.Split(log, "\n") {
		reason, found := strings.CutPrefix(line, programMarker+" ")
		if !found {
			continue
		}

		steps := slices.Concat(hostSteps(project, StatusUnknown), []Step{{Name: model.StepGateProgram, Status: StatusFail, RC: NoCode}})

		return Result{Report: tail("the gate refused the head at the step " + model.StepGateProgram + ": " + reason + "\n"), Steps: steps}, true
	}

	return Result{}, false
}

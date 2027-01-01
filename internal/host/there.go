package host

// ThereScript is a part of the scripts that ask a host whether a file is there. It defines there, which succeeds when the file $1 is there, also
// as a link to nothing, and returns 1 when the file is surely not there. The nearest thing above a file that is not there must be a folder that this
// user can enter. If it is not, nothing is known about the file, and the script ends with exit 3 and the cause.
// The path stays in the positional arguments, because dash can change a letter such as "ü" in the value of an assignment.
const ThereScript = `there() {
! test -e "$1" && ! test -L "$1" || return 0
while case $1 in */*) set -- "${1%/*}" ;; *) set -- . ;; esac; set -- "${1:-/}"; test "$1" != . && ! test -e "$1" && ! test -L "$1"; do :; done
test -d "$1" && test -x "$1" && return 1
echo "$1 is not a folder that this user can enter, so nothing is known about a file in it" >&2; exit 3
}
`

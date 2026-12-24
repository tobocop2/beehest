#!/bin/sh
# Check that `go install` builds beehest at a release tag and that the program prints the tag.
#
# Usage: check-go-install.sh <tag>. The module cache and the program go to a new folder, so no file of this checkout or of an earlier build counts.
# The GOPROXY and GONOSUMDB of the environment apply.
set -eu

tag=${1:?usage: check-go-install.sh <tag>}
work=$(mktemp -d)
cd "$work"
export GOBIN="$work/bin" GOMODCACHE="$work/mod" GOWORK=off GOFLAGS=-modcacherw

# The module proxy learns a new tag on its first request, so a lookup can fail for a short time.
tries=1
until go install "github.com/tobocop2/beehest/cmd/beehest@$tag"; do
	if [ "$tries" -ge 5 ]; then
		echo "check-go-install: go install failed 5 times for $tag"
		exit 1
	fi
	tries=$((tries + 1))
	sleep 15
done

want="beehest ${tag#v}"
got=$("$GOBIN/beehest" version)
if [ "$got" != "$want" ]; then
	echo "check-go-install: the installed program prints \"$got\", not \"$want\""
	exit 1
fi
echo "check-go-install: ok $tag in $work"

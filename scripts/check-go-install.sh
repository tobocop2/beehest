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

# The module proxy can say for 30 minutes that a new tag does not exist, when somebody asked for it before the tag did.
# 120 waits of 15 seconds are 30 minutes.
waits=0
until go install "github.com/tobocop2/beehest/cmd/beehest@$tag"; do
	if [ "$waits" -ge 120 ]; then
		echo "check-go-install: go install still fails after 30 minutes of waits for $tag"
		exit 1
	fi
	waits=$((waits + 1))
	sleep 15
done

want="beehest ${tag#v}"
got=$("$GOBIN/beehest" version)
if [ "$got" != "$want" ]; then
	echo "check-go-install: the installed program prints \"$got\", not \"$want\""
	exit 1
fi
echo "check-go-install: ok $tag in $work"

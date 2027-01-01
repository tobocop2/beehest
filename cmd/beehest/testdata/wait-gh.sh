#!/bin/sh
# The stand-in for gh in the scripts of a wait that names people. It holds the work folder in place of @WORK@.
# A pull request list is empty, the active login is runner, and the comments of any item are the list in comments.json of the work folder (none while the file is absent).
# Each read of the comments adds a line to comments.reads, so a script can wait for reads instead of for time.
# Any other call fails, so `gh version` stays a refusal.
case "$1 $2" in
  "--version ") echo "gh version 2.101.0 (2026-09-15)"; exit 0 ;;
  "pr list") echo '[]'; exit 0 ;;
  "api graphql") echo '[{"data":{"repository":{"list":{"totalCount":0,"pageInfo":{"hasNextPage":false,"endCursor":null},"nodes":[]}}}}]'; exit 0 ;;
  "api user") echo runner; exit 0 ;;
esac
for arg in "$@"; do
  case "$arg" in
    repos/*/issues/*/comments)
      echo read >> "@WORK@/comments.reads"
      printf '['
      if [ -f "@WORK@/comments.json" ]; then cat "@WORK@/comments.json"; else printf '[]'; fi
      printf ']\n'
      exit 0 ;;
  esac
done
exit 1

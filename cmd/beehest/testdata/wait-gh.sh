#!/bin/sh
# The stand-in for gh in the scripts of a wait that names people. It holds the work folder in place of @WORK@.
# A pull request list is empty, the active login is runner, and the comments of any item are the list in comments.json of the work folder (none while the file is absent).
# Any other call fails, so `gh version` stays a refusal.
case "$1 $2" in
  "pr list") echo '[]'; exit 0 ;;
  "api user") echo runner; exit 0 ;;
esac
for arg in "$@"; do
  case "$arg" in
    repos/*/issues/*/comments)
      printf '['
      if [ -f "@WORK@/comments.json" ]; then cat "@WORK@/comments.json"; else printf '[]'; fi
      printf ']\n'
      exit 0 ;;
  esac
done
exit 1

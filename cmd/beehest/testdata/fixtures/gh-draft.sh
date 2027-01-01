#!/bin/sh
# The stand-in for gh over one pull request of the active account. The files title and body of the folder pull hold its texts, byte for byte, and gh.log gets the first words of each call.
# As the real gh does, it ends each text that --jq prints with one line break that is not in the text.
# When the file person exists, a person replaces the body with that file right after the pull request opens.
# When the file one-more exists, a body gets a second line break: the adapter then returns the body as v0.1.0-alpha.11 did.
if [ "$1" = "--version" ]; then echo "gh version 2.101.0 (2026-09-15)"; exit 0; fi
pull="@WORK@/pull"
echo "$1 $2 $3" >> "@WORK@/gh.log"
store() {
  while [ $# -gt 0 ]; do
    case "$1" in
      --title) printf %s "$2" > "$pull/title"; shift ;;
      --body) printf %s "$2" > "$pull/body"; shift ;;
    esac
    shift
  done
}
case "$*" in
  "pr create "*)
    store "$@"
    if [ -e "@WORK@/person" ]; then cat "@WORK@/person" > "$pull/body"; fi
    echo "https://github.com/example/shop/pull/1" ;;
  "pr edit 1 "*) store "$@" ;;
  "pr list "*) if [ -e "$pull/body" ]; then echo '[{"number":1}]'; else echo '[]'; fi ;;
  "pr view 1 "*"--json body --jq .body")
    cat "$pull/body"
    if [ -e "@WORK@/one-more" ]; then echo; fi
    echo ;;
  "issue view 1 "*"--json title --jq .title") cat "$pull/title"; echo ;;
  "pr view 1 "*"--json author") echo '{"author":{"login":"me"}}' ;;
  "pr view 1 "*"--json number,"*) echo '{"number":1,"state":"OPEN","headRefOid":"abc123","baseRefName":"main","author":{"login":"me"},"assignees":[],"isDraft":true,"labels":[],"body":"","reviews":[],"reviewRequests":[]}' ;;
  "api user --jq .login") echo me ;;
  "api graphql "*'headRefName:$h'*)
    if [ -e "$pull/body" ]; then total=1 rows='{"number":1,"state":"OPEN","headRefName":"1","baseRefName":"main","authorAssociation":"OWNER","isCrossRepository":false}'; else total=0 rows=; fi
    printf %s "[{\"data\":{\"repository\":{\"list\":{\"totalCount\":$total,\"pageInfo\":{\"hasNextPage\":false,\"endCursor\":null},\"nodes\":[$rows]}}}}]" ;;
  "api graphql "*authorAssociation*) printf %s '{"data":{"repository":{"issueOrPullRequest":{"authorAssociation":"OWNER"}}}}' ;;
  "auth token"*) echo fake-token ;;
  "label list "* | "workflow list "*) ;; # gh prints nothing when a list is empty
  *) echo '[]' ;;
esac

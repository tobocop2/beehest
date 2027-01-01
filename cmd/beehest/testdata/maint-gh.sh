#!/bin/sh
# The stand-in for gh. It logs every call to gh.log in the work folder. The state of the forge is in the folder gh of the work folder:
# gh/open holds <number><TAB><branch> for each open pull request, with a third column "other" for one from another repository.
# gh/created holds <branch> <url> for each pull request that was created, gh/others the same for each one from another repository,
# gh/unsaid the same for each one whose repository this gh does not give,
# gh/state-<number> holds OPEN or MERGED for the pull request of that number.
# The owner login of the engine: beehest reads this token for an https remote. It is not a call of the forge, so it is not logged.
if [ "$1 $2" = "auth token" ]; then
  echo fake-gh-token
  exit 0
fi
# The version of gh, which the engine reads at its start. It is not a call of the forge either.
if [ "$1" = "--version" ]; then
  echo "gh version 2.101.0 (2026-09-15)"
  exit 0
fi
echo "gh $*" >> "@WORK@/gh.log"
mkdir -p "@WORK@/gh"
case "$1 $2" in
  "pr list")
    # Like gh: the pull requests as JSON, then the --jq program of the call. The exit code is the one of that program.
    filter=.
    branch=
    while [ $# -gt 0 ]; do
      case "$1" in
        --jq) filter=$2 ;;
        --head) branch=$2 ;;
      esac
      shift
    done
    touch "@WORK@/gh/open" "@WORK@/gh/created" "@WORK@/gh/others" "@WORK@/gh/unsaid"
    if [ -n "$branch" ]; then
      # The pull requests of other repositories come first, as newer ones do.
      {
        jq -R '. + " true"' "@WORK@/gh/others"
        jq -R '. + " null"' "@WORK@/gh/unsaid"
        jq -R '. + " false"' "@WORK@/gh/created"
      } | jq -s --arg branch "$branch" '[.[] | split(" ") | select(.[0] == $branch) | {url: .[1], isCrossRepository: (.[2] | fromjson)}]' > "@WORK@/gh/list.json"
    else
      jq -Rn '[inputs | split("\t") | {number: (.[0] | tonumber), headRefName: .[1], isCrossRepository: (.[2] == "other")}]' "@WORK@/gh/open" > "@WORK@/gh/list.json"
    fi
    jq -r "$filter" "@WORK@/gh/list.json"
    exit $?
    ;;
  "pr create")
    branch=$(printf '%s\n' "$*" | sed 's/.*--head \([^ ]*\).*/\1/')
    n=$(( $(wc -l < "@WORK@/gh/created" 2> /dev/null || echo 0) + 1 ))
    url="https://github.example/acme/pull/$n"
    printf '%s %s\n' "$branch" "$url" >> "@WORK@/gh/created"
    echo "$url"
    exit 0
    ;;
  "pr view")
    number=${3##*/}
    if [ -f "@WORK@/gh/state-$number" ]; then cat "@WORK@/gh/state-$number"; else echo OPEN; fi
    exit 0
    ;;
  "issue comment")
    cat > /dev/null
    exit 0
    ;;
  "api graphql")
    # The reads of the engine, in the shape of gh. Every item of the maintenance scripts is the owner's own.
    case "$*" in
      *'headRefName:$h'*) echo '[{"data":{"repository":{"list":{"totalCount":0,"pageInfo":{"hasNextPage":false,"endCursor":null},"nodes":[]}}}}]' ;; # the engine asks for the pull requests of an item branch: there is none
      *issueOrPullRequest*) echo '{"data":{"repository":{"issueOrPullRequest":{"authorAssociation":"OWNER"}}}}' ;;
    esac
    exit 0
    ;;
esac
exit 0

#!/bin/sh
# Run the live rows of the GitLab forge against a seeded GitLab CE container on the rig. This is a script for the rig, not for the laptop.
# It needs docker, curl, jq, git, glab and go. It prints one "LIVE <row> <ok|FAIL|SKIP>" line for each row.
#
#   sh scripts/gitlab-rig.sh <work folder under /home/jobs>
#
# GITLAB_EDITION=ee and GITLAB_LICENSE=<key> select the Ultimate rows U1 to U5. Without a key they print SKIP. No license generator is used.
set -eu

work=${1:?work folder}
edition=${GITLAB_EDITION:-ce}
version=${GITLAB_VERSION:?set GITLAB_VERSION to the full image tag, for example 19.6.0}
port=${GITLAB_PORT:-8929}
name=gitlab-live-$$
host=127.0.0.1:$port
image=gitlab/gitlab-$edition:$version-$edition.0

if [ "$edition" = ee ] && [ -z "${GITLAB_LICENSE:-}" ]; then
	echo "LIVE U1 SKIP"
	echo "LIVE U2 SKIP"
	echo "LIVE U3 SKIP"
	echo "LIVE U4 SKIP"
	echo "LIVE U5 SKIP"
	edition=ce
	image=gitlab/gitlab-ce:$version-ce.0
fi

mkdir -p "$work"
umask 077

echo "image $image on $host"
docker run -d --name "$name" --memory 10g -p "127.0.0.1:$port:80" -e GITLAB_OMNIBUS_CONFIG="external_url 'http://$host'" "$image" >/dev/null

started=$(date +%s)
until curl -fsS "http://$host/-/readiness" >/dev/null 2>&1; do
	[ $(($(date +%s) - started)) -lt 900 ] || { echo "GitLab was not ready in 15 minutes"; docker logs --tail 40 "$name"; exit 1; }
	sleep 10
done
echo "ready after $(($(date +%s) - started)) seconds"

# Tokens. The strings come from /dev/urandom and go to files of mode 600. Nothing prints them.
root_token=glpat-$(head -c 40 /dev/urandom | od -An -tx1 | tr -d ' \n' | cut -c1-30)

docker exec "$name" gitlab-rails runner "u = User.find_by_username('root'); t = u.personal_access_tokens.create!(name: 'rig', scopes: [:api], expires_at: 30.days.from_now); t.set_token('$root_token'); t.save!"
printf '%s' "$root_token" >"$work/root.token"

api() { # api <token> <method> <path> [curl args]
	token=$1 method=$2 path=$3
	shift 3
	curl -fsS -X "$method" -H "PRIVATE-TOKEN: $token" "http://$host/api/v4/$path" "$@"
}

make_user() { # make_user <name>: makes the user and writes its token to a file of mode 600
	id=$(api "$root_token" POST users -d "email=$1@example.org" -d "username=$1" -d "name=$1" -d "password=$(head -c 12 /dev/urandom | od -An -tx1 | tr -d ' \n')Aa1!" -d skip_confirmation=true | jq .id)
	api "$root_token" POST "users/$id/personal_access_tokens" -d "name=rig" -d "scopes[]=api" -d "expires_at=$(date -d '+30 days' +%F)" | jq -r .token >"$work/$1.token"
	echo "$id"
}

writer_id=$(make_user writer)
other_id=$(make_user stranger)
writer_token=$(cat "$work/writer.token")
other_token=$(cat "$work/stranger.token")

group=$(api "$root_token" POST groups -d name=live -d path=live | jq .id)
sub=$(api "$root_token" POST groups -d name=sub -d path=sub -d "parent_id=$group" | jq .id)
project=$(api "$root_token" POST projects -d name=project -d path=project -d "namespace_id=$sub" -d initialize_with_readme=true -d default_branch=main | jq .id)
repo=live/sub/project
api "$root_token" POST "projects/$project/members" -d "user_id=$writer_id" -d access_level=30 >/dev/null

commit() { # commit <branch> <start> <file> <text>
	api "$root_token" POST "projects/$project/repository/commits" -H 'Content-Type: application/json' \
		-d "{\"branch\":\"$1\",\"start_branch\":\"$2\",\"commit_message\":\"$4\",\"actions\":[{\"action\":\"create\",\"file_path\":\"$3\",\"content\":\"$4\"}]}" | jq -r .id
}

mr() { # mr <token> <source> <title> <description>
	api "$1" POST "projects/$project/merge_requests" -d "source_branch=$2" -d target_branch=main -d "title=$3" -d "description=$4" | jq .iid
}

# The seed. Row L3 needs more merge requests than one page holds, and row L1 reads them one at a time.
issue=$(api "$root_token" POST "projects/$project/issues" -d title=live -d "assignee_ids[]=$writer_id" | jq .iid)
sha=$(commit feat main feat.txt feat)
pull=$(mr "$writer_token" feat "Add the adapters" "Closes #$issue")
i=0
while [ "$i" -lt 101 ]; do
	commit "bulk-$i" main "bulk-$i.txt" bulk >/dev/null
	mr "$writer_token" "bulk-$i" "bulk $i" bulk >/dev/null
	i=$((i + 1))
done
api "$root_token" POST "projects/$project/merge_requests/$pull/approve" >/dev/null
api "$writer_token" POST "projects/$project/merge_requests/$pull/notes" --data-urlencode "body=looks good" >/dev/null
refs=$(api "$root_token" GET "projects/$project/merge_requests/$pull" | jq -c .diff_refs)
api "$writer_token" POST "projects/$project/merge_requests/$pull/discussions" -H 'Content-Type: application/json' \
	-d "{\"body\":\"rename this\",\"position\":{\"position_type\":\"text\",\"base_sha\":$(echo "$refs" | jq .base_sha),\"start_sha\":$(echo "$refs" | jq .start_sha),\"head_sha\":$(echo "$refs" | jq .head_sha),\"new_path\":\"feat.txt\",\"new_line\":1}}" >/dev/null

merge_sha=$(commit merge-me main merge.txt merge)
merge_mr=$(mr "$writer_token" merge-me "merge me" merge)
new_sha=$(commit new-branch main new.txt new)
ready_sha=$(commit ready-me main ready.txt ready)
ready_mr=$(mr "$writer_token" ready-me "Draft: ready me" ready)
api "$writer_token" PUT "projects/$project/merge_requests/$ready_mr" -d "title=ready me" >/dev/null

api "$root_token" POST "projects/$project/repository/branches" -d branch=integration/round -d ref=main >/dev/null
api "$root_token" DELETE "projects/$project/protected_branches/main" >/dev/null
api "$root_token" POST "projects/$project/protected_branches" -d name=main -d push_access_level=0 -d merge_access_level=30 >/dev/null
api "$root_token" POST "projects/$project/protected_branches" -d 'name=integration/*' -d push_access_level=0 -d merge_access_level=30 >/dev/null

fork=$(api "$other_token" POST "projects/$project/fork" | jq .id)
sleep 20
curl -fsS -X POST -H "PRIVATE-TOKEN: $other_token" -H 'Content-Type: application/json' "http://$host/api/v4/projects/$fork/repository/commits" \
	-d '{"branch":"stranger","start_branch":"main","commit_message":"s","actions":[{"action":"create","file_path":"s.txt","content":"s"}]}' >/dev/null
stranger_mr=$(curl -fsS -X POST -H "PRIVATE-TOKEN: $other_token" "http://$host/api/v4/projects/$fork/merge_requests" -d source_branch=stranger -d target_branch=main -d "target_project_id=$project" -d title=stranger | jq .iid)

# The Fixture of the seed, read by TestLive_SharedSuite.
head_sha=$sha
cat >"$work/fixture.json" <<EOF
{"Pull":$pull,"Title":"Add the adapters","Body":"Closes #$issue","Author":"writer","Assignee":"writer","Asked":"","Label":"","State":"OPEN","Base":"main","Branch":"feat","Tip":"$head_sha",
 "Draft":false,"Issue":$issue,"Commits":1,"Files":1,"Comment":"looks good","Inline":"rename this","DefaultBranch":"main","GoneBranch":"gone","NewBranch":"live-new","CIWrite":"yes"}
EOF

export GITLAB_LIVE_HOST=$host GITLAB_LIVE_PROJECT=$repo GITLAB_LIVE_TOKEN=$writer_token GITLAB_LIVE_EDITION=$edition GITLAB_LIVE_FIXTURE=$work/fixture.json
export GITLAB_LIVE_MERGE_MR=$merge_mr GITLAB_LIVE_MERGE_SHA=$merge_sha GITLAB_LIVE_NEW_BRANCH=new-branch GITLAB_LIVE_WILDCARD_BRANCH=integration/round
export GITLAB_LIVE_STRANGER_MR=$stranger_mr GITLAB_LIVE_READY_MR=$ready_mr GITLAB_LIVE_PUSH_URL="http://$host/$repo.git"
echo "unused seeded commits: $new_sha $ready_sha"

go test -tags gitlablive -count=1 -v ./internal/forge/gitlab/ -run 'TestLive_' 2>&1 | tee "$work/live.log" | grep -E '^(LIVE |--- FAIL|FAIL|ok )' || true

docker stop "$name" >/dev/null
echo "container $name stopped. Remove it and $work with the clean-tree helper of the host."

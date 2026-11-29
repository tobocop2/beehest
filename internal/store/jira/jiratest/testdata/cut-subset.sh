#!/bin/sh
# Cuts jira-oas-subset.json from the OpenAPI document that Atlassian publishes for Jira Cloud (REST API version 2).
# Usage: sh cut-subset.sh <downloaded swagger.v3.json> <output file> <date>
# Download the document first: curl -fsSL -o swagger.v3.json https://dac-static.atlassian.com/cloud/jira/platform/swagger.v3.json
# The subset keeps the nine operations that the adapter calls, each with the schemas it refers to, and records where it came from.
set -eu

source_file=$1
out=$2
date=$3
url=https://dac-static.atlassian.com/cloud/jira/platform/swagger.v3.json
sha=$(sha256sum "$source_file" | cut -d' ' -f1)

jq --arg url "$url" --arg sha "$sha" --arg date "$date" '
def refs: [.. | strings | select(startswith("#/components/")) | ltrimstr("#/components/") | split("/") | {k: .[0], n: .[1]}] | unique;
. as $doc
| [
    ["/rest/api/2/myself", "get"],
    ["/rest/api/2/issue/{issueIdOrKey}", "get"],
    ["/rest/api/2/issue/{issueIdOrKey}", "put"],
    ["/rest/api/2/issue", "post"],
    ["/rest/api/2/issue/{issueIdOrKey}/comment", "get"],
    ["/rest/api/2/issue/{issueIdOrKey}/comment", "post"],
    ["/rest/api/2/issue/{issueIdOrKey}/transitions", "get"],
    ["/rest/api/2/issue/{issueIdOrKey}/transitions", "post"],
    ["/rest/api/2/search/jql", "post"]
  ] as $ops
| (reduce $ops[] as $op ({}; .[$op[0]][$op[1]] = ($doc.paths[$op[0]][$op[1]] | del(.security)))) as $paths
| ({seen: [], todo: ($paths | refs)}
   | until(.todo | length == 0;
       .seen += .todo
       | .todo = (([.todo[] as $r | $doc.components[$r.k][$r.n] | refs[]] | unique) - .seen))) as $closure
| (reduce $closure.seen[] as $r ({}; .[$r.k][$r.n] = $doc.components[$r.k][$r.n])) as $components
| {
    openapi: $doc.openapi,
    info: $doc.info,
    "x-beehest-source-url": $url,
    "x-beehest-source-version": $doc.info.version,
    "x-beehest-source-sha256": $sha,
    "x-beehest-source-date": $date,
    paths: $paths,
    components: $components
  }
' "$source_file" > "$out"

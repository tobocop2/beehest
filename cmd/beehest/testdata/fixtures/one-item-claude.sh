#!/bin/sh
# The fake claude of the one-item scripts. It names the step from the first words of the shipped prompt and adds it to calls.log.
# The file mode holds the case. defect plants a fault in the change, endless makes each review ask for changes, empty changes nothing, and broken makes the gate red for good.
# keys adds three keys, gone adds a key that the sweep removes, rename renames a file of the base, merge merges a newer base, evil adds keys in that merge, and octopus does so in a merge of three parents.
# With the file hang, the first review never ends.
step=
answer=done
asked=
quiet=
write=
while IFS= read -r line; do
  case $line in
    'Read the task below and write a short design'*) step=plan ;;
    'Make the change that'*) step=implement ;;
    'Sweep your own change'*) step=sweep ;;
    'Review the diff of'* | 'Review the whole pull request'*) step=review ;;
    'Fix each problem'*) step=fix ;;
    'The fix agent gets your answer.'*) asked=yes ;;
    'Never write the value of a key'*) quiet=yes ;;
    'The fixes of'*) step=design ;;
    'greeting.txt: the greeting is wrong') [ "$step" = fix ] && echo "$line" >> "@WORK@/told.log" ;;
    'Write the commit message to '* | 'If you changed a file, write the commit message to '*) write=${line#*'message to '}; write=${write%% as JSON*} ;;
    'Write to '*) write=${line#Write to }; write=${write%% as JSON*} ;;
  esac
done <<EOF
$(beehestprompt)
EOF
echo "$step" >> "@WORK@/calls.log"
if [ "$step" = sweep ]; then
  case "$*" in *--resume*) echo resumed >> "@WORK@/resumed.log" ;; esac
fi
mode=
[ -e "@WORK@/mode" ] && mode=$(cat "@WORK@/mode")
# The claude CLI keeps the transcript of a session in this folder, and beehest resumes a session only when it is there.
project=$(pwd | sed 's/[^a-zA-Z0-9]/-/g')
mkdir -p "${CLAUDE_CONFIG_DIR:-$HOME/.claude}/projects/$project"
echo '{}' > "${CLAUDE_CONFIG_DIR:-$HOME/.claude}/projects/$project/s1.jsonl"
# Each key is spelled from two parts, so no file of this repository holds one.
private_key() { printf '%s%s\n' '-----BEGIN RSA PRIVATE' ' KEY-----'; }
case $step in
  implement)
    [ "$mode" = empty ] || echo hello > greeting.txt
    case $mode in
      defect) echo helo > greeting.txt ;;
      broken) : > broken ;;
      rename) mv old.pem moved.pem ;;
      gone) private_key > gone.pem ;;
      keys)
        # git diff shows no line of a file that is binary or that .gitattributes marks -diff, unless the reader asks for text.
        printf '%s%s\n' AKIA IOSFODNN7EXAMPLE > key.txt
        echo 'key.txt -diff' > .gitattributes
        { printf '\000\n'; private_key; } > pem.bin
        printf '%s%s\n' ghp_ 0123456789abcdefghij0123456789abcdef > 'a token.txt' ;;
      merge | evil | octopus)
        # In the merge case the branch and a newer base change one file, and the base adds a key of its own to it, twice. The diff of the merge against the branch then shows both lines.
        if [ "$mode" = merge ]; then
          { echo branch; cat notes.txt; } > notes.new
          mv notes.new notes.txt
          git add notes.txt
          { private_key; private_key; } >> "@WORK@/origin/notes.txt"
          git -C "@WORK@/origin" add notes.txt
        fi
        git add greeting.txt
        git commit -q -m 'add the greeting'
        side=
        if [ "$mode" = octopus ]; then
          # The base adds a key in a file of its own, and a side commit gives the merge its third parent. Two of the three diffs add that file.
          private_key > "@WORK@/origin/newer.pem"
          git -C "@WORK@/origin" add newer.pem
          side=$(git commit-tree -p HEAD~1 -m side 'HEAD~1^{tree}')
        fi
        git -C "@WORK@/origin" commit -q --allow-empty -m newer
        git fetch -q origin
        git merge -q --no-ff --no-commit origin/main $side
        case $mode in
          evil)
            # git shows no line of these two in the combined diff of a merge.
            echo '*.key -diff' > .gitattributes
            private_key > merged.key
            { printf '\000\n'; private_key; } > merged.bin
            private_key > merged.pem
            git add .gitattributes merged.key merged.bin merged.pem ;;
          octopus)
            private_key > third.pem
            git add third.pem ;;
        esac
        git commit -q -m 'merge main' ;;
    esac
    printf '{"commit_subject":"add the greeting"}\n' > "$write" ;;
  sweep)
    if [ "$mode" = gone ]; then
      mv gone.pem "@WORK@"
      printf '{"commit_subject":"remove the key"}\n' > "$write"
    fi ;;
  fix)
    echo hello > greeting.txt
    echo fixed >> fixed.txt
    printf '{"commit_subject":"fix the greeting","resolved":"[]","wontfix":"[]"}\n' > "$write" ;;
  review)
    if [ -e "@WORK@/hang" ] && [ ! -e "@WORK@/hung" ]; then : > "@WORK@/hung"; exec sleep 30; fi
    verdict=approve findings='[]' mechanism=
    if [ "$mode" = endless ] || { [ "$mode" = defect ] && [ ! -e "@WORK@/found" ]; }; then
      : > "@WORK@/found"
      # The fix agent gets the answer of the review. As a real agent, this one puts the finding there only when the prompt asks for it, and quotes a value unless the prompt forbids it.
      [ -n "$asked" ] && answer='greeting.txt: the greeting is wrong'
      [ -n "$quiet" ] || answer='greeting.txt: the greeting is wrong, and here is the value that I saw'
      verdict=changes mechanism=greeting.txt findings='[{\"id\":\"\",\"severity\":\"blocking\",\"path\":\"greeting.txt\",\"text\":\"the greeting is wrong\"}]'
    fi
    printf '{"verdict":"%s","findings":"%s","mechanism":"%s","dependency":""}\n' "$verdict" "$findings" "$mechanism" > "$write" ;;
  design) printf '{"decision":"keep","reason":"one slip"}\n' > "$write" ;;
esac
printf '{"type":"result","session_id":"s1","result":"%s"}\n' "$answer"

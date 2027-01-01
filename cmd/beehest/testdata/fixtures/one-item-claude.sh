#!/bin/sh
# The fake claude of the one-item scripts. It names the step from the first words of the shipped prompt and adds it to calls.log.
# The file mode holds the case: defect plants a fault and three keys in the change, leaky plants the three keys and no fix removes them, endless makes each review ask for changes, and empty changes nothing. With the file hang, the first review never ends.
step=
answer=done
asked=
write=
data=
key=
while IFS= read -r line; do
  case $line in
    'Read the task below and write a short design'*) step=plan ;;
    'Make the change that'*) step=implement ;;
    'Sweep your own change'*) step=sweep ;;
    'Review the diff of'* | 'Review the whole pull request'*) step=review ;;
    'Fix each problem'*) step=fix ;;
    'The fix agent gets your answer.'*) asked=yes ;;
    'The fixes of'*) step=design ;;
    'These files hold a key.'*) key=told ;;
    *':key.txt' | *':pem.txt' | *':token.txt' | 'greeting.txt: the greeting is wrong') [ "$step" = fix ] && echo "$line" >> "@WORK@/told.log" ;;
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
case $step in
  implement)
    [ "$mode" = empty ] || echo hello > greeting.txt
    [ "$mode" != defect ] || echo helo > greeting.txt
    if [ "$mode" = defect ] || [ "$mode" = leaky ]; then
      # Each key is spelled from two parts, so no file of this repository holds one.
      printf '%s%s\n' AKIA IOSFODNN7EXAMPLE > key.txt
      printf '%s%s\n' '-----BEGIN RSA PRIVATE' ' KEY-----' > pem.txt
      printf '%s%s\n' ghp_ 0123456789abcdefghij0123456789abcdef > token.txt
    fi
    printf '{"commit_subject":"add the greeting"}\n' > "$write" ;;
  fix)
    echo hello > greeting.txt
    echo fixed >> fixed.txt
    if [ -n "$key" ] && [ "$mode" != leaky ]; then mv key.txt pem.txt token.txt "@WORK@"; fi
    printf '{"commit_subject":"fix the greeting","resolved":"[]","wontfix":"[]"}\n' > "$write" ;;
  review)
    if [ -e "@WORK@/hang" ] && [ ! -e "@WORK@/hung" ]; then : > "@WORK@/hung"; exec sleep 30; fi
    verdict=approve findings='[]' mechanism=
    if [ "$mode" = endless ] || { [ "$mode" = defect ] && [ ! -e "@WORK@/found" ]; }; then
      : > "@WORK@/found"
      # The fix agent gets the answer of the review. As a real agent, this one puts the finding there only when the prompt asks for it.
      [ -n "$asked" ] && answer='greeting.txt: the greeting is wrong'
      verdict=changes mechanism=greeting.txt findings='[{\"id\":\"\",\"severity\":\"blocking\",\"path\":\"greeting.txt\",\"text\":\"the greeting is wrong\"}]'
    fi
    printf '{"verdict":"%s","findings":"%s","mechanism":"%s","dependency":""}\n' "$verdict" "$findings" "$mechanism" > "$write" ;;
  design) printf '{"decision":"keep","reason":"one slip"}\n' > "$write" ;;
esac
printf '{"type":"result","session_id":"s1","result":"%s"}\n' "$answer"

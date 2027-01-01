---
name: beehest-answer
description: "Answer the question of a paused beehest item. Arguments: <item> <text>"
---

This is the chat command beehest answer. The user calls it with `$beehest-answer`. The arguments are the words after the call in the message of the user, and the text below writes them as <arguments>.

Answer the question of a paused item with beehest.

The arguments are: <arguments>

1. The first word of the arguments is the item id. The rest is the answer. For a question with numbered options, the number of an option is an answer. For a question with choices, `$beehest-status` shows a code for each one, such as `2-kfmt`. Use the code, and put the reason of the user after it. Never make up a code from a number.
2. If the item id or the answer is missing, ask the user for it and stop. If the user does not know the item, run `$beehest-status` to list the questions that wait.
3. Show the command, then run it. Pass the answer as one single-quoted argument, and write each `'` in the answer as `'\''`. The shell then keeps `&`, `;`, `*`, `$` and `#` as text. For the answer `don't use *`, the command is:

```sh
beehest answer <item> 'don'\''t use *'
```

4. Report the output of beehest. Do not answer the same question twice: after the answer, `$beehest-status` still shows the question as paused until the run continues. To continue the run, the user runs `$beehest-run <item>`.
5. A wait with people that sets `via` takes its answers as comments on the pull request or issue that `via` names, so the command refuses it. Tell the user to write the answer as a comment there.

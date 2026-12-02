---
name: beehest-status
description: "Show the beehest runs and the questions that wait for an answer. Arguments: [--config <folder>]"
---

This is the chat command beehest status. The user calls it with `$beehest-status`. The arguments are the words after the call in the message of the user, and the text below writes them as <arguments>.

Show the state of the runs with beehest.

The arguments are: <arguments>

Show the command, then run it with the arguments:

```sh
beehest status <arguments>
```

Report the output as it is. Point out each question that waits for an answer, with its item id. The user answers with `$beehest-answer <item> <text>`.

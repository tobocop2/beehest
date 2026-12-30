{{ if .by }}{{ .by }} answered your question.{{ else }}A person answered your question. The record names nobody, so do not write who decided.{{ end }} You stopped with a `hold` note, and this session goes on from there.

## Your note

{{ .note }}

## The answer

{{ .answer }}

The answer is one of the options of your note. Do what it says, and finish the plan. Make no commit and change no file of the repository.

## The plan

End your turn with the whole plan again, in the same form. The implement lane reads only this text, so it holds every part of the plan and the decision of this answer.
The section `## Points` stays last. Write nothing of a comment above it.

## The outputs

Write the output `acceptance_script` as the whole text of the acceptance script that fits the answer, or an empty text when the item needs none. It is public: it holds no private name, no word of a comment and no path of your temporary folder.
Write the output `regressions` as before, and `new_behavior` when your task has it.
Write the output `hold` as an empty text. Write a new note in the same form only when the answer leaves a question that you cannot decide: the run asks again, at most three times. The output file needs only `hold` when you write a new note.

Write the outputs to {{ .output_file }} as JSON, as text values, for example `{"regressions":"0","hold":"","acceptance_script":"..."}`.

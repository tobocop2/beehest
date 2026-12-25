# Print each distinct comment block of the input files that holds one of three licence phrases, once, with its files. The phrases are those
# of the MIT text, of the BSD condition on binary copies and of the permission notices. A block that only names a licence is left out.
# Input: one line "label|path" for each file, sorted. A block is a /* */ comment or a run of // lines.

function flush(    key, i, licence) {
	if (block == "") return
	key = plain
	gsub(/[ \t]+/, " ", key)
	licence = tolower(key) ~ /permission is hereby granted|redistributions in binary form|permission to use, copy, modify/
	if (licence) {
		if (!(key in files)) {
			order[++blocks] = key
			text[key] = block
		}
		if (!((key, label) in listed)) {
			listed[key, label] = 1
			files[key] = files[key] "  " label "\n"
		}
	}
	block = plain = ""
}

# add keeps the line for the output, and its words without the comment marks for the match, so a phrase that wraps still matches.
function add(line) {
	block = block line "\n"
	sub(/^[ \t\/*]+/, "", line)
	sub(/[ \t]*\*\/[ \t]*$/, "", line)
	plain = plain " " line
}

{
	label = path = $0
	sub(/\|.*/, "", label)
	sub(/^[^|]*\|/, "", path)
	inside = 0
	while ((got = (getline line < path)) > 0) {
		sub(/\r$/, "", line)
		if (inside) {
			add(line)
			if (index(line, "*/")) {
				inside = 0
				flush()
			}
		} else if (line ~ /^[ \t]*\/\*/) {
			flush()
			add(line)
			if (index(substr(line, index(line, "/*") + 2), "*/")) flush()
			else inside = 1
		} else if (line ~ /^[ \t]*\/\//) {
			add(line)
		} else {
			flush()
		}
	}
	if (got < 0) {
		print "notices: cannot read " path > "/dev/stderr"
		failed = 1
		exit 1
	}
	flush()
	close(path)
}

END {
	if (failed) exit 1
	bar = "================================================================================"
	for (i = 1; i <= blocks; i++) printf "\n%s\nFrom the header of:\n%s%s\n\n%s", bar, files[order[i]], bar, text[order[i]]
}

# Print each distinct comment block of the input files that holds one of three licence phrases, once, with its files. The phrases are those
# of the MIT text, of the BSD condition on binary copies and of the permission notices.
# Then print each licence text that a line of the input files calls for, once, with those lines and their files. Each line that holds a
# licence word, in a comment or in code, must be a row of the table dir/lines.tsv. A line with no row, or a text that is not there, is an
# error. A comment block that names a licence family also needs a line that calls for a text of that family, so that lines
# with "-" rows cannot state a licence together.
# An identifier of the SPDX list (dir/spdx-ids.txt) also makes a licence line, unless it is an ordinary word of these sources.
# Input: -v dir=<folder of the texts>, and one line "label|path" for each file, sorted. A block is a /* */ comment or a run of // lines.

BEGIN {
	# The table: one "identifiers<tab>line" row. "-" gives no identifier.
	table = dir "/lines.tsv"
	while ((got = (getline line < table)) > 0) {
		tab = index(line, "\t")
		if (line ~ /^#/ || !tab) continue
		of = substr(line, 1, tab - 1)
		ids[substr(line, tab + 1)] = of
		if (of == "-") continue
		count = split(of, wanted, " ")
		for (j = 1; j <= count; j++)
			if (!(wanted[j] in listed_id)) {
				listed_id[wanted[j]] = 1
				order_id[++texts] = wanted[j]
			}
	}
	if (got < 0) {
		print "notices: cannot read " table > "/dev/stderr"
		failed = 1
		exit 1
	}

	# The identifiers of the list that are also ordinary words of the sources. A line with one of them alone states no licence.
	count = split("Aladdin GD Gutmann ICU ISC Intel JSON LOOP MIPS MIT OpenSSL PostgreSQL Ruby SunPro TCL W3C X11 Xerox blessing curl snprintf xinetd", word, " ")
	for (j = 1; j <= count; j++) common[word[j]] = 1
	list = dir "/spdx-ids.txt"
	while ((got = (getline line < list)) > 0)
		if (!(line in common)) spdx[line] = 1
	if (got < 0) {
		print "notices: cannot read " list ": restore it from the repository" > "/dev/stderr"
		failed = 1
		exit 1
	}

	# A licence line holds one of these phrases, in any case of letters, or one of these names.
	phrases = "licen[cs]|copyleft|public domain|general public|free software|later version|at your option"
	phrases = phrases "|permission (is hereby|is granted|to use, copy)|redistribut"
	phrases = phrases "|(library|linking|special|classpath|autoconf|bison|font|llvm) exception"
	phrases = phrases "|(mit|bsd|isc|apache|zlib|mozilla|boost|artistic|eclipse)([- ]style)? terms"
	phrases = phrases "|under (the |a )?([a-z0-9-]+ )?(mit|bsd|isc|gnu|apache|mozilla|boost|artistic|eclipse)([^a-z]|$)"
	names = "(^|[^A-Za-z0-9_])([AL]?GPL|MPL|EPL|CDDL|APSL|CC-BY|CC0|EUPL|SSPL|BUSL|WTFPL|OFL)([^A-Za-z_]|$)|(Apache|BSD)-[0-9]"
}

# identified is true when a word of the line is an identifier of the SPDX list.
function identified(line,    count, j, word, id) {
	count = split(line, word, /[^A-Za-z0-9_.+-]+/)
	for (j = 1; j <= count; j++) {
		id = word[j]
		sub(/^[.+-]+/, "", id)
		sub(/[.+-]+$/, "", id)
		if (id in spdx) return 1
	}
	return 0
}

# check looks up a licence line, without its comment marks and outer blanks, and records the texts that it calls for.
function check(line,    count, j, id, wanted) {
	of = ""
	if (tolower(line) !~ phrases && line !~ names && !identified(line)) return
	sub(/^[ \t\/*#;]+/, "", line)
	sub(/[ \t]*\*\/[ \t]*$/, "", line)
	gsub(/[ \t]+/, " ", line)
	sub(/ $/, "", line)
	# The copyright line of this holder states no licence, and each release of a library can write a new year in it.
	if (line ~ /^Copyright \(C\) [0-9][0-9][0-9][0-9](-[0-9][0-9][0-9][0-9])? Free Software Foundation, Inc\.$/)
		sub(/[0-9][0-9][0-9][0-9](-[0-9][0-9][0-9][0-9])?/, "<years>", line)
	if (!(line in ids)) {
		if (!(line in unknown)) {
			unknown[line] = label
			odd[++odds] = line
		}
		return
	}
	if (ids[line] != "-") of = ids[line]
	count = split(ids[line], wanted, " ")
	for (j = 1; j <= count; j++) {
		id = wanted[j]
		if (!((id, line) in stated)) {
			stated[id, line] = 1
			lines[id] = lines[id] "  " line "\n"
		}
		if (!((id, label) in citing)) {
			citing[id, label] = 1
			if (!(id in cited)) first[id] = label
			cited[id] = cited[id] "  " label "\n"
		}
	}
}

# needs records a comment block that names a family with no line that calls for a text of it.
function needs(family, named,    count, j, id) {
	if (!named) return
	count = split(called, id, " ")
	for (j = 1; j <= count; j++)
		if (index(id[j], family "-") == 1) return
	if (!((family, label) in missed)) {
		missed[family, label] = 1
		bare[++bares] = "notices: " label " names the " family " family in a comment, and no line of the comment calls for a text of it: " \
			"give the identifier in the row of one of its lines in scripts/licences/lines.tsv"
	}
}

# families checks the words of one comment block, joined, so that a name that wraps still matches.
function families(words,    rest) {
	rest = words
	gsub(/(lesser|library|affero) general public/, "", rest)
	needs("LGPL", words ~ /lesser general public|library general public|(^|[^a-z])lgpl/)
	needs("AGPL", words ~ /affero general public|(^|[^a-z])agpl/)
	needs("GPL", rest ~ /general public license|(^|[^a-z])gpl/)
	needs("MPL", words ~ /mozilla public/)
	needs("APSL", words ~ /apple public (source )?license/)
	needs("Apache", words ~ /apache license|apache\.org\/licenses/)
	needs("EPL", words ~ /eclipse public/)
	needs("EUPL", words ~ /european union public/)
	needs("SSPL", words ~ /server side public/)
	needs("CDDL", words ~ /common development and distribution/)
	needs("GCC", words ~ /runtime library exception/)
	needs("LLVM", words ~ /llvm exception/)
}

function flush(    key, i, licence) {
	if (block == "") return
	key = plain
	gsub(/[ \t]+/, " ", key)
	families(tolower(key))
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
	block = plain = called = ""
}

# add keeps the line for the output, and its words without the comment marks for the match, so a phrase that wraps still matches.
function add(line) {
	block = block line "\n"
	called = called " " of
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
		check(line)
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
	for (i = 1; i <= odds; i++) {
		print "notices: " unknown[odd[i]] " has a licence line that scripts/licences/lines.tsv does not hold: " odd[i] > "/dev/stderr"
		failed = 1
	}
	if (odds) print "notices: add a row for each: the SPDX identifiers of the texts that the line calls for, or -, then a tab and the line" > "/dev/stderr"
	for (i = 1; i <= bares; i++) {
		print bare[i] > "/dev/stderr"
		failed = 1
	}
	for (i = 1; i <= texts; i++) {
		id = order_id[i]
		if (!(id in cited)) continue
		path = dir "/" id ".txt"
		while ((got = (getline line < path)) > 0) body[id] = body[id] line "\n"
		if (got < 0) {
			print "notices: " first[id] " has a licence line for " id ", and scripts/licences has no " id ".txt: add the text of the SPDX licence list and its checksum" > "/dev/stderr"
			failed = 1
		}
		close(path)
	}
	if (failed) exit 1
	bar = "================================================================================"
	for (i = 1; i <= blocks; i++) printf "\n%s\nFrom the header of:\n%s%s\n\n%s", bar, files[order[i]], bar, text[order[i]]
	for (i = 1; i <= texts; i++) {
		id = order_id[i]
		if (id in cited) printf "\n%s\nLicence text: %s\nHeader lines that call for it:\n%sCompiled files with these lines:\n%s%s\n\n%s", bar, id, lines[id], cited[id], bar, body[id]
	}
}

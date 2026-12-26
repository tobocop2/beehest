# Print each distinct comment block of the input files that holds one of three licence phrases, once, with its files. The phrases are those
# of the MIT text, of the BSD condition on binary copies and of the permission notices.
# Then print the text of each licence that any comment block names, once, with the files that name it. The table dir/names.tsv gives the
# texts for each name. A name that has no row, or a text that is not there, is an error.
# Input: -v dir=<folder of the texts>, and one line "label|path" for each file, sorted. A block is a /* */ comment or a run of // lines.

BEGIN {
	# The table: one "name<tab>identifiers" row. "-" gives no identifier.
	table = dir "/names.tsv"
	while ((got = (getline line < table)) > 0) {
		if (line ~ /^#/ || split(line, column, "\t") != 2) continue
		ids[column[1]] = column[2]
		row[++rows] = column[1]
	}
	if (got < 0) {
		print "notices: cannot read " table > "/dev/stderr"
		failed = 1
		exit 1
	}

	# The shapes in which a header states a licence name.
	spdx = "SPDX-License-Identifier: *[A-Za-z0-9.+()-]+( (WITH|AND|OR) [A-Za-z0-9.+()-]+)*"
	titled = "([A-Z0-9][A-Za-z0-9.+-]*,? )*[Ll]icen[cs]e(,? ([Vv]ersion |v)[0-9][0-9.]*)?"
	short = "([AL]?GPL|MPL|EPL|CDDL|APSL)[v-]?[0-9.]*[+]?( [Vv]ersion [0-9][0-9.]*)?"
	exception = "([A-Z][A-Za-z0-9.+-]* )*([Ll]ibrary|[Ll]inking|[Ss]pecial|Classpath|Autoconf|Bison|Font|LLVM) [Ee]xceptions?(,? [Vv]ersion [0-9][0-9.]*)?"
}

function record(name) {
	if (!(name in named)) {
		found[++finds] = name
		first[name] = label
	}
	if (!((name, label) in naming)) {
		naming[name, label] = 1
		named[name] = named[name] "  " label "\n"
	}
}

# scan records each licence name of one shape in the words of a block. later is its "or any later version" clause.
function scan(words, shape, later,    before, after, name) {
	while (match(words, shape)) {
		before = RSTART > 1 ? substr(words, RSTART - 1, 1) : ""
		after = substr(words, RSTART + RLENGTH, 1)
		name = substr(words, RSTART, RLENGTH)
		words = substr(words, RSTART + RLENGTH)
		if (before ~ /[A-Za-z0-9_]/ || after ~ /[A-Za-z_]/) continue
		sub(/[.,]+$/, "", name)
		if (shape == titled) {
			# Drop the end of the sentence before the name, and the words that open a sentence.
			sub(/^.*[a-z][a-z]\. /, "", name)
			while (sub(/^(The|This|That|These|See|Please|A|An|Such|Each|Your|Our|Original|Read|Under|Of),? /, "", name)) {}
			if (name ~ /^[Ll]icen[cs]e/) continue
		}
		if (name ~ /General Public License$/) name = name later
		record(name)
	}
}

function flush(    key, licence, later) {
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
	if (key ~ /[Ll]icen[cs]e|GPL|MPL|EPL|CDDL|APSL|[Ee]xception/) {
		later = ""
		if (match(key, /[Vv]ersion [0-9][0-9.]*( of the [Ll]icense)?, or( \(at your option\))? any later/)) {
			later = substr(key, RSTART, RLENGTH)
			match(later, /[0-9][0-9.]*/)
			later = " version " substr(later, RSTART, RLENGTH) " or any later version"
		}
		scan(key, spdx, later)
		scan(key, titled, later)
		scan(key, short, later)
		scan(key, exception, later)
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
	# The identifiers in the order of the table, and under each the names that the headers state.
	for (i = 1; i <= finds; i++) {
		name = found[i]
		if (!(name in ids)) {
			print "notices: " first[name] " names \"" name "\", and scripts/licences/names.tsv has no row for it" > "/dev/stderr"
			failed = 1
		}
	}
	for (i = 1; i <= rows; i++) {
		name = row[i]
		if (!(name in named) || ids[name] == "-") continue
		count = split(ids[name], wanted, " ")
		for (j = 1; j <= count; j++) {
			id = wanted[j]
			if (!(id in under)) {
				order_id[++licences] = id
				path = dir "/" id ".txt"
				while ((got = (getline line < path)) > 0) body[id] = body[id] line "\n"
				if (got < 0) {
					print "notices: " first[name] " names \"" name "\", and scripts/licences has no " id ".txt" > "/dev/stderr"
					failed = 1
				}
				close(path)
			}
			under[id] = under[id] "\"" name "\":\n" named[name]
		}
	}
	if (failed) exit 1
	bar = "================================================================================"
	for (i = 1; i <= blocks; i++) printf "\n%s\nFrom the header of:\n%s%s\n\n%s", bar, files[order[i]], bar, text[order[i]]
	for (i = 1; i <= licences; i++) {
		id = order_id[i]
		printf "\n%s\nLicence text: %s\nThe headers of these compiled files name it:\n%s%s\n\n%s", bar, id, under[id], bar, body[id]
	}
}

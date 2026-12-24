# Counts the test cases of JUnit reports on a build host, as countFile of report.go counts them: one line " tests=T skipped=S" for all files.
# It prints nothing and exits 1 for a report that it cannot read for certain, so a cut or unusual report gives no count rather than a wrong one.
# The records end at "<", so each record is one piece of markup and the text after it.

function fail() { failed = 1; exit 1 }

# entities fails on an "&" that does not start an entity or a reference to a character that XML allows.
function entities(text,    ref, code, i) {
	gsub(/&(amp|lt|gt|quot|apos);/, "", text)
	while (match(text, /&#(x[0-9a-fA-F]+|[0-9]+);/)) {
		ref = substr(text, RSTART + 2, RLENGTH - 3)
		text = substr(text, 1, RSTART - 1) substr(text, RSTART + RLENGTH)
		code = 0
		if (substr(ref, 1, 1) == "x") {
			for (i = 2; i <= length(ref); i++) code = code * 16 + index("0123456789abcdef", tolower(substr(ref, i, 1))) - 1
		} else code = ref + 0
		if (!(code == 9 || code == 10 || code == 13 || (code >= 32 && code <= 55295) || (code >= 57344 && code <= 65533) || (code >= 65536 && code <= 1114111))) fail()
	}
	if (index(text, "&")) fail()
}

function chars(text) {
	if (index(text, "]]>")) fail()
	entities(text)
	if (depth == 0 && !closed && text !~ /^[ \t\r\n]*$/) fail()
}

function number(value) {
	if (value !~ /^[+-]?[0-9]+$/) return ""
	if (length(value) > 9) fail()
	return value + 0
}

function open(name,    parent) {
	if (closed) fail()
	parent = depth ? kind[depth] : ""
	depth++
	tag[depth] = name
	kind[depth] = "other"
	if (depth == 1) {
		if (name != "testsuites" && name != "testsuite") fail()
		kind[depth] = name == "testsuite" ? "suite" : "root"
	} else if (name == "testsuite" && (parent == "root" || parent == "suite")) {
		kind[depth] = "suite"
	} else if (name == "testcase" && parent == "suite") {
		kind[depth] = "case"
		cases[depth - 1]++
		skipseen = 0
	} else if (name == "skipped" && parent == "case" && !skipseen) {
		skipseen = 1
		skips[depth - 2]++
	}
	if (kind[depth] == "suite") {
		cases[depth] = skips[depth] = 0
		tests[depth] = attr["tests"]
		skipped[depth] = attr["skipped"]
	}
}

function shut(    own, skip) {
	if (kind[depth] == "suite") {
		own = number(tests[depth])
		total += own == "" ? cases[depth] : own
		skip = number(skipped[depth])
		if (skip == "" || skip < 0) skip = 0
		allskipped += skip > skips[depth] ? skip : skips[depth]
	}
	depth--
	if (depth == 0) closed = 1
}

# element reads a start tag, an empty element or an end tag at the start of the record, and then the text after it.
function element(rest,    name, key, value, end, local) {
	if (substr(rest, 1, 1) == "/") {
		if (!depth || !match(rest, /^\/[A-Za-z_][A-Za-z0-9_.-]*[ \t\r\n]*>/)) fail()
		name = substr(rest, 2, RLENGTH - 2)
		sub(/[ \t\r\n]+$/, "", name)
		if (name != tag[depth]) fail()
		rest = substr(rest, RLENGTH + 1)
		shut()
		chars(rest)
		return
	}
	if (!match(rest, /^[A-Za-z_][A-Za-z0-9_.-]*/)) fail()
	name = substr(rest, 1, RLENGTH)
	rest = substr(rest, RLENGTH + 1)
	split("", attr)
	while (match(rest, /^[ \t\r\n]+[A-Za-z_][A-Za-z0-9_.:-]*[ \t\r\n]*=[ \t\r\n]*/)) {
		key = substr(rest, 1, RLENGTH)
		rest = substr(rest, RLENGTH + 1)
		sub(/^[ \t\r\n]+/, "", key)
		sub(/[ \t\r\n]*=[ \t\r\n]*$/, "", key)
		if (!match(rest, quoted)) fail()
		value = substr(rest, 2, RLENGTH - 2)
		rest = substr(rest, RLENGTH + 1)
		entities(value)
		local = key
		sub(/^.*:/, "", local)
		if (local == "tests" || local == "skipped") {
			if (local != key || (key in attr) || index(value, "&")) fail()
			attr[key] = value
		}
	}
	if (!match(rest, /^[ \t\r\n]*\/?>/)) fail()
	end = substr(rest, 1, RLENGTH)
	rest = substr(rest, RLENGTH + 1)
	open(name)
	if (index(end, "/")) shut()
	chars(rest)
}

# comment reads one record of a comment. A comment holds no "--" but the one that ends it.
function comment(text,    at) {
	at = index(text, "-->")
	if (index(text, "--") != at) fail()
	if (!at) return
	mode = ""
	chars(substr(text, at + 3))
}

function cdata(text,    at) {
	at = index(text, "]]>")
	if (!at) return
	mode = ""
	chars(substr(text, at + 3))
}

function finish() {
	if (seen && (mode != "" || depth || !closed)) fail()
}

BEGIN {
	RS = "<"
	quoted = "^(\"[^\"<]*\"|\047[^\047<]*\047)"
}

FNR == 1 {
	finish()
	seen++
	depth = closed = 0
	mode = ""
	sub(/^\357\273\277/, "")
}

/[\001-\010\013\014\016-\037]/ || index($0, "\357\277\276") || index($0, "\357\277\277") { fail() }

mode == "comment" { comment("<" $0); next }

mode == "cdata" { cdata($0); next }

FNR == 1 { chars($0); next }

substr($0, 1, 3) == "!--" { mode = "comment"; comment(substr($0, 4)); next }

substr($0, 1, 8) == "![CDATA[" {
	if (!depth) fail()
	mode = "cdata"
	cdata(substr($0, 9))
	next
}

substr($0, 1, 1) == "?" {
	end = index($0, "?>")
	if (!end) fail()
	declared = tolower(substr($0, 1, end))
	if (declared ~ /^\?xml[ \t\r\n].*version/ && declared !~ /version[ \t\r\n]*=[ \t\r\n]*.1\.0./) fail()
	if (declared ~ /encoding/ && declared !~ /encoding[ \t\r\n]*=[ \t\r\n]*.utf-8./) fail()
	chars(substr($0, end + 2))
	next
}

{ element($0) }

END {
	if (failed) exit 1
	finish()
	if (failed || seen != ARGC - 1) exit 1
	if (total <= 0) exit 0
	if (allskipped > total) allskipped = total
	if (total > 9999999) exit 1
	printf " tests=%d skipped=%d\n", total, allskipped
}

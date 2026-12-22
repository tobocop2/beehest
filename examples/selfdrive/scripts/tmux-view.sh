#!/bin/sh
# usage: sh examples/selfdrive/scripts/tmux-view.sh start | loop
#   start   open the tmux session of the view, or add the overview window to a session that lost it
#   loop    the program of the overview window: read `beehest status --json` again and again, print the overview and keep one window for each open item run
#
# The view is optional. It is a client of beehest. No run reads it, so a closed window, a stopped script or a missing tmux changes no run.
# The window of a run is the plain command `beehest status <run> --follow`, with its keyboard free. After a restart of the view, tmux or beehest, the windows come back from the recorded state.
# A window that you close stays closed until the view starts again.
#
# The titles and the questions are text that other people and agents wrote. tmux runs the commands inside a #(...) of a window name or a border, so
# `plain` keeps letters, digits and a few marks only. The run ids and the item ids go to tmux as arguments and never through a shell.
#
# Environment:
#   BEEHEST_VIEW_SESSION        the name of the tmux session (default beehest)
#   BEEHEST_VIEW_REPO           owner/name of the GitHub repository that holds the item titles. Empty shows no title
#   BEEHEST_VIEW_SECONDS        the seconds between two reads (default 10)
#   BEEHEST_VIEW_KEEP_SECONDS   the seconds that a window stays after its run ends (default 900)
#   BEEHEST_VIEW_TICKS          stop after this many reads. Empty runs until you stop it
#   BEEHEST_CONFIG, BEEHEST_STATE_DIR   as for beehest
# A tmux server that already runs does not get BEEHEST_DATABASE_URL: the value can hold a password, and tmux would show it in the process list.
set -eu

SESSION=${BEEHEST_VIEW_SESSION:-beehest}
REPO=${BEEHEST_VIEW_REPO:-}
SECONDS_BETWEEN=${BEEHEST_VIEW_SECONDS:-10}
KEEP=${BEEHEST_VIEW_KEEP_SECONDS:-900}
TICKS=${BEEHEST_VIEW_TICKS:-}

case $SESSION in
'' | *[!A-Za-z0-9_-]*)
	echo "tmux-view: BEEHEST_VIEW_SESSION is not a session name. Use letters, digits, _ and -." >&2
	exit 2
	;;
esac

for value in "$SECONDS_BETWEEN" "$KEEP" "${TICKS:-1}"; do
	case $value in
	'' | 0* | *[!0-9]*)
		echo "tmux-view: BEEHEST_VIEW_SECONDS, BEEHEST_VIEW_KEEP_SECONDS and BEEHEST_VIEW_TICKS take a whole number of 1 or more." >&2
		exit 2
		;;
	esac
done

for tool in tmux jq beehest; do
	command -v "$tool" > /dev/null || { echo "tmux-view: $tool is not on the PATH. The round does not need this view: read \`beehest status\` in its place." >&2; exit 1; }
done

# shellcheck disable=SC2016 # the $ names in the two programs below are variables of jq
# RUNS prints one line for each item run: run|item|open or the end state|kind|note. A run or an item with an unusual id gets no window.
# An open run whose current step is a review is a Review. The note says how to answer the question of a run that waits.
RUNS='
def id: type == "string" and test("^[A-Za-z0-9][A-Za-z0-9._/:-]*$");
.runs[]
| select((.id | id) and (.item | id) and (.item | startswith("round/") | not))
| (.state == "running" or .state == "queued") as $open
| [ .id, .item,
    (if $open then "open" else .state end),
    (if (.now // "") | test("review") then "Review" else "Fix" end),
    (if $open and (.question // "") != "" then
       (if (.asked.via // 0) > 0 then "waits: answer in a comment on number \(.asked.via)" else "waits: beehest answer \(.item) TEXT" end)
     else "" end) ]
| join("|")'

# shellcheck disable=SC2016
# OVERVIEW prints the runs, the hosts and the questions. `clean` drops the control characters, so a text cannot move the cursor or set the title of the terminal.
OVERVIEW='
def clean($most): tostring | gsub("[\\p{Cc}\\p{Cf}]+"; " ") | .[0:$most];
def open: .state == "running" or .state == "queued";
def rounded: . * 100 | round / 100;
([.runs[] | select(open)]) as $open
| "Open runs: \($open | length)",
  ($open[] | "  \(.id | clean(60))  \(.state)  \(.now // "" | clean(40))  \(.label // "" | clean(40))"),
  "",
  "Hosts:",
  ((.hosts // [])[] | "  \(.name | clean(40))  \(.verdict | clean(20))"
    + (if .cores then "  load \(.load.one | rounded) on \(.cores) cores" else "" end)
    + ([(.slots // [])[] | "  \(.class | clean(20)) \(.taken)/\(.cap)"] | add // "")
    + (if .error then "  \(.error | clean(100))" else "" end)),
  "",
  "Questions for you:",
  ($open[] | select((.question // "") != "")
    | "  \(.item | clean(60)): \(.question | clean(600))",
      (if ((.asked.choices // []) | length) > 0 then "    choices: \(.asked.choices | join(", ") | clean(200))" else empty end),
      (if (.asked.via // 0) > 0 then "    answer in a comment on number \(.asked.via)" else "    beehest answer \(.item | clean(60)) \u0027<your answer>\u0027" end))'

# plain <most>: read a text and keep what is safe in a tmux name.
plain() { LC_ALL=C tr '\n' ' ' | LC_ALL=C tr -cd 'A-Za-z0-9 ._/:-' | cut -c "1-$1" | sed 's/ *$//'; }

# title_of <item>: print the title of a GitHub issue, or nothing.
title_of() {
	[ -n "$REPO" ] || return 0
	case $1 in
	*[!0-9]*) return 0 ;;
	esac
	gh issue view "$1" --repo "$REPO" --json title --jq .title 2> /dev/null < /dev/null | plain 32 || true
}

# windows: print one line for each window of the session: id|run|end time|pane dead|title|name. The name is last, because a person can put any character in it.
# The id of a window never changes. Its index does, when a window closes and the option renumber-windows is on.
windows() { tmux list-windows -t "=$SESSION" -F '#{window_id}|#{@beehest_run}|#{@beehest_ended}|#{pane_dead}|#{@beehest_title}|#{window_name}'; }

# window_of <run>: print the line of the window of a run.
window_of() { printf '%s\n' "$shown" | awk -F '|' -v run="$1" '$2 == run { print; exit }'; }

# with_settings <tmux command> <argument>...: run a tmux command that starts a program, and give the program the settings of the view.
# A server or a session that already runs has the environment of its first client, which can lack beehest on its PATH.
with_settings() {
	command=$1
	shift
	for setting in PATH BEEHEST_CONFIG BEEHEST_STATE_DIR BEEHEST_VIEW_SESSION BEEHEST_VIEW_REPO BEEHEST_VIEW_SECONDS BEEHEST_VIEW_KEEP_SECONDS; do
		value=$(printenv "$setting" || true)
		[ -z "$value" ] || set -- -e "$setting=$value" "$@"
	done
	tmux "$command" "$@"
}

# open_window <run> <item> <kind>: the options are set in the same tmux call as the window, so a follow that ends at once still leaves its text.
open_window() {
	title=$(title_of "$2")
	index=$(($(tmux list-windows -t "=$SESSION" -F '#{window_index}' | sort -n | tail -n 1) + 1))
	target="=$SESSION:$index"
	with_settings new-window -d -t "$target" -n "$(printf '%s %s %s' "$3" "$2" "$title" | plain 48)" beehest status "$1" --follow \; \
		set-option -w -t "$target" remain-on-exit on \; \
		set-option -w -t "$target" allow-rename off \; \
		set-option -w -t "$target" pane-border-format ' #{@beehest_note} ' \; \
		set-option -w -t "$target" @beehest_title "$title" \; \
		set-option -w -t "$target" @beehest_run "$1"
}

# note <target> <text>: show the text above the window, or hide the line for an empty text.
note() {
	tmux set-option -w -t "$1" @beehest_note "$2" \; set-option -w -t "$1" pane-border-status "$([ -n "$2" ] && echo top || echo off)"
}

# sync <runs>: give each open run its window, name it after its state, and close the window of a run that ended KEEP seconds ago.
sync() {
	shown=$(windows)
	now=$(date +%s)

	while IFS='|' read -r run item state kind text; do
		[ -n "$run" ] || continue
		line=$(window_of "$run")

		if [ -z "$line" ]; then
			case "$state $opened " in
			"open "*" $run "*) ;;
			"open "*) if open_window "$run" "$item" "$kind"; then opened="$opened $run"; fi ;;
			esac
			continue
		fi

		IFS='|' read -r target _ ended dead title name <<LINE
$line
LINE
		opened="$opened $run"

		if [ "$state" = open ]; then
			want=$(printf '%s %s %s' "$kind" "$item" "$title" | plain 48)
			[ "$dead" != 1 ] || with_settings respawn-pane -t "$target"
			note "$target" "$text"
		else
			want=$(printf '%s: %s %s' "$state" "$item" "$title" | plain 48)
			if [ -z "$ended" ]; then
				tmux set-option -w -t "$target" @beehest_ended "$now"
				note "$target" ''
			elif [ $((now - ended)) -ge "$KEEP" ]; then
				tmux kill-window -t "$target"
				continue
			fi
		fi

		[ "$name" = "$want" ] || tmux rename-window -t "$target" "$want"
	done <<RUNS_END
$1
RUNS_END
}

loop() {
	opened=
	count=0
	[ -z "${TMUX_PANE:-}" ] || tmux set-option -w -t "$TMUX_PANE" @beehest_run overview

	while :; do
		[ ! -t 1 ] || printf '\033[H\033[2J'
		date '+beehest, read at %H:%M:%S'
		echo

		if status=$(beehest status --json < /dev/null) && runs=$(printf '%s' "$status" | jq -r "$RUNS"); then
			printf '%s' "$status" | jq -r "$OVERVIEW" || echo "The overview could not be printed."
			sync "$runs" || echo "A window could not be changed. The next read tries again."
		else
			echo "beehest status gave no answer. The windows stay as they are."
		fi

		count=$((count + 1))
		[ -z "$TICKS" ] || [ "$count" -lt "$TICKS" ] || return 0
		sleep "$SECONDS_BETWEEN"
	done
}

start() {
	self=$(cd "$(dirname "$0")" && pwd)/$(basename "$0")

	if tmux has-session -t "=$SESSION" 2> /dev/null; then
		if windows | awk -F '|' '$2 == "overview" { found = 1 } END { exit !found }'; then
			echo "The view runs. Open it with: tmux attach -t $SESSION"
			return 0
		fi

		with_settings new-window -d -t "=$SESSION:" -n Overview sh "$self" loop
	else
		with_settings new-session -d -s "$SESSION" -n Overview sh "$self" loop
	fi

	echo "The view is open. See it with: tmux attach -t $SESSION"
}

case ${1:-} in
start) start ;;
loop) loop ;;
*)
	echo "usage: sh tmux-view.sh start | loop" >&2
	exit 2
	;;
esac

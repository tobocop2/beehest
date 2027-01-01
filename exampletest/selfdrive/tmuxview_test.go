package selfdrive_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
)

// fakeTmux writes each call as one line with every argument in brackets. It lists the windows of the test, and it has a session when HAS_SESSION is yes.
const fakeTmux = `#!/bin/sh
for word in "$@"; do printf '[%s]' "$word" >> "$CALLS"; done
echo >> "$CALLS"
case "$*" in
"has-session "*) [ "$HAS_SESSION" = yes ] ;;
"list-windows "*"#{window_index}") echo 0; echo 4 ;;
"list-windows "*) printf '%s' "$WINDOWS" ;;
esac
`

// fakeGh prints a title that a stranger wrote.
const fakeGh = "#!/bin/sh\necho \"gh $*\" >> \"$CALLS\"\necho 'Pin #(touch pwned) the `url` | now'\n"

type viewRun struct {
	out   string
	calls string
	code  int
}

// runView runs the script with fakes of tmux, gh and beehest. An empty status makes beehest fail.
func runView(t *testing.T, mode, status, windows string, vars ...string) viewRun {
	t.Helper()

	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	beehest := "#!/bin/sh\necho \"beehest $*\" >> \"$CALLS\"\n[ -n \"$STATUS\" ] || exit 1\nprintf '%s' \"$STATUS\"\n"

	require.NoError(t, os.WriteFile(calls, nil, 0o600))

	for name, text := range map[string]string{"tmux": fakeTmux, "gh": fakeGh, "beehest": beehest, "sleep": "#!/bin/sh\n"} {
		require.NoError(t, exectest.Write(filepath.Join(dir, name), text))
	}

	cmd := exec.CommandContext(t.Context(), "sh", "scripts/tmux-view.sh", mode) //nolint:gosec // the script under test

	cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "CALLS="+calls, "STATUS="+status, "WINDOWS="+windows, "HAS_SESSION=no", "TMUX_PANE=", //nolint:forbidigo // the script needs the tools of the environment of the test
		"BEEHEST_CONFIG=", "BEEHEST_STATE_DIR=", "BEEHEST_VIEW_SESSION=", "BEEHEST_VIEW_REPO=", "BEEHEST_VIEW_SECONDS=", "BEEHEST_VIEW_KEEP_SECONDS=", "BEEHEST_VIEW_TICKS=1")
	cmd.Env = append(cmd.Env, vars...)

	out, _ := cmd.CombinedOutput() //nolint:errcheck // the exit code of the script is part of the result

	text, err := os.ReadFile(calls) //nolint:gosec // the log of the test
	require.NoError(t, err)

	return viewRun{out: string(out), calls: string(text), code: cmd.ProcessState.ExitCode()}
}

const (
	openRun    = `{"id":"item-1722-r1","item":"1722","state":"running","now":"implement"}`
	reviewRun  = `{"id":"item-1747-r1","item":"1747","state":"running","now":"candidate-review","label":"review 1/18"}`
	doneRun    = `{"id":"item-1722-r1","item":"1722","state":"done"}`
	roundRun   = `{"id":"round-self-1","item":"round/integration/self-1","state":"running"}`
	waitingRun = `{"id":"item-415-r1","item":"415","state":"running","question":"Keep \u001b]0;x\u0007 A or B?","asked":{"choices":["A","B"]}}`
)

// statusOf is the JSON of beehest status with the given runs and one host.
func statusOf(runs ...string) string {
	return `{"runs":[` + strings.Join(runs, ",") + `],"hosts":[{"name":"box","verdict":"ok","load":{"one":1.234},"cores":4,"slots":[{"class":"gate","cap":1,"taken":1}]},{"name":"gone","verdict":"unreadable","error":"no answer"}]}`
}

func TestView_OpensOneWindowForEachOpenItemRunWithThePlainFollowCommand(t *testing.T) {
	t.Parallel()

	run := runView(t, "loop", statusOf(roundRun, openRun, reviewRun, `{"id":"item-9-r1","item":"9","state":"done"}`), "")

	require.Zero(t, run.code, run.out)
	assert.Equal(t, 2, strings.Count(run.calls, "[new-window]"), "the round and an ended run get no window: %s", run.calls)
	assert.Contains(t, run.calls, "[-d][-t][=beehest:5][-n][Fix 1722][beehest][status][item-1722-r1][--follow][;][set-option][-w][-t][=beehest:5][remain-on-exit][on]")
	assert.Contains(t, run.calls, "[-n][Review 1747][beehest][status][item-1747-r1][--follow]")
}

func TestView_ATitleReachesTmuxWithNoCharacterThatTmuxRuns(t *testing.T) {
	t.Parallel()

	run := runView(t, "loop", statusOf(openRun), "", "BEEHEST_VIEW_REPO=your-org/your-repo")

	require.Zero(t, run.code, run.out)
	assert.Contains(t, run.calls, "gh issue view 1722 --repo your-org/your-repo --json title --jq .title\n")
	assert.Contains(t, run.calls, "[-n][Fix 1722 Pin touch pwned the url  now][beehest]")
	assert.NotContains(t, run.calls, "#(")
}

func TestView_ARunWithAnUnusualIdGetsNoWindow(t *testing.T) {
	t.Parallel()

	run := runView(t, "loop", statusOf(`{"id":"x;touch pwned","item":"1","state":"running"}`, `{"id":"item-2-r1","item":"#(id)","state":"running"}`), "")

	require.Zero(t, run.code, run.out)
	assert.NotContains(t, run.calls, "[new-window]")
}

func TestView_AWaitingRunShowsItsAnswerCommandAndTheOverviewShowsTheQuestion(t *testing.T) {
	t.Parallel()

	run := runView(t, "loop", statusOf(waitingRun), "@3|item-415-r1||0||Fix 415\n")

	require.Zero(t, run.code, run.out)
	assert.Contains(t, run.calls, "[set-option][-w][-t][@3][@beehest_note][waits: beehest answer 415 TEXT][;][set-option][-w][-t][@3][pane-border-status][top]")
	assert.Contains(t, run.out, "  415: Keep  ]0;x  A or B?\n    choices: A, B\n    beehest answer 415 '<your answer>'\n")
	assert.NotContains(t, run.out, "\x1b", "a question cannot send a control character to the terminal")
	assert.Contains(t, run.out, "  box  ok  load 1.23 on 4 cores  gate 1/1\n  gone  unreadable  no answer\n")
}

func TestView_AWaitThatACommentAnswersNamesTheNumberAndNoCommand(t *testing.T) {
	t.Parallel()

	run := runView(t, "loop", statusOf(`{"id":"item-415-r1","item":"415","state":"running","question":"Merge?","asked":{"via":77}}`), "@3|item-415-r1||0||Fix 415\n")

	require.Zero(t, run.code, run.out)
	assert.Contains(t, run.calls, "[@beehest_note][waits: answer in a comment on number 77]")
	assert.NotContains(t, run.out, "beehest answer")
}

func TestView_TheNameOfAWindowFollowsTheStepOfItsRun(t *testing.T) {
	t.Parallel()

	run := runView(t, "loop", statusOf(reviewRun, openRun), "@2|item-1747-r1||0|Fix the check|Fix 1747 Fix the check\n@3|item-1722-r1||0||Fix 1722\n")

	require.Zero(t, run.code, run.out)
	assert.Contains(t, run.calls, "[rename-window][-t][@2][Review 1747 Fix the check]")
	assert.Equal(t, 1, strings.Count(run.calls, "[rename-window]"), "a name that is right stays")
}

func TestView_AFollowThatEndedStartsAgainWhileItsRunIsOpen(t *testing.T) {
	t.Parallel()

	run := runView(t, "loop", statusOf(openRun), "@3|item-1722-r1||1||Fix 1722\n")

	require.Zero(t, run.code, run.out)
	assert.Contains(t, run.calls, "[-t][@3]\n")
	assert.Contains(t, run.calls, "[respawn-pane][-e]")
	assert.NotContains(t, run.calls, "[new-window]")
}

// A tmux server that already runs can have a PATH with no beehest, so each program that the view starts gets the settings of the view.
func TestView_TheWindowOfARunGetsTheSettingsOfTheView(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		windows string
		want    string
	}{
		"new_window":       {want: `\[new-window\](\[-e\]\[[^]]*\])*\[-e\]\[BEEHEST_CONFIG=/a config\]\[-e\]\[PATH=[^]]*\]\[-d\]`},
		"follow_that_died": {windows: "@3|item-1722-r1||1||Fix 1722\n", want: `\[respawn-pane\](\[-e\]\[[^]]*\])*\[-e\]\[BEEHEST_CONFIG=/a config\]\[-e\]\[PATH=[^]]*\]\[-t\]\[@3\]`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			run := runView(t, "loop", statusOf(openRun), tc.windows, "BEEHEST_CONFIG=/a config", "BEEHEST_DATABASE_URL=postgres://u:secret@h/d")

			require.Zero(t, run.code, run.out)
			assert.Regexp(t, tc.want, run.calls)
			assert.NotContains(t, run.calls, "secret", "the process list shows the arguments of tmux")
		})
	}
}

func TestView_TheWindowOfAnEndedRunStaysForTheKeepTimeAndThenCloses(t *testing.T) {
	t.Parallel()

	now := time.Now().Unix()

	for name, tc := range map[string]struct {
		ended string
		want  string
		never string
	}{
		"just_ended_gets_the_time":      {ended: "", want: "[@beehest_ended][", never: "[kill-window]"},
		"inside_the_keep_time_stays":    {ended: strconv.FormatInt(now, 10), want: "[rename-window][-t][@3][done: 1722]", never: "[kill-window]"},
		"after_the_keep_time_it_closes": {ended: strconv.FormatInt(now-901, 10), want: "[kill-window][-t][@3]\n", never: "[rename-window]"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			run := runView(t, "loop", statusOf(doneRun), "@3|item-1722-r1|"+tc.ended+"|1||Fix 1722\n")

			require.Zero(t, run.code, run.out)
			assert.Contains(t, run.calls, tc.want)
			assert.NotContains(t, run.calls, tc.never)
			assert.NotContains(t, run.calls, "[respawn-pane]", "the text of an ended run stays")
		})
	}
}

func TestView_AWindowThatAPersonClosedStaysClosed(t *testing.T) {
	t.Parallel()

	// The fake never lists the window that the first read opened, as when a person closes it at once.
	run := runView(t, "loop", statusOf(openRun), "", "BEEHEST_VIEW_TICKS=3")

	require.Zero(t, run.code, run.out)
	assert.Equal(t, 3, strings.Count(run.calls, "beehest status --json\n"))
	assert.Equal(t, 1, strings.Count(run.calls, "[new-window]"))
}

func TestView_AStatusThatFailsChangesNoWindowAndTheNextReadTriesAgain(t *testing.T) {
	t.Parallel()

	run := runView(t, "loop", "", "@3|item-1722-r1||0||Fix 1722\n", "BEEHEST_VIEW_TICKS=2")

	require.Zero(t, run.code, run.out)
	assert.Equal(t, 2, strings.Count(run.out, "beehest status gave no answer. The windows stay as they are.\n"))
	assert.NotContains(t, run.calls, "[")
}

func TestView_StartOpensTheSessionOrItsMissingOverview(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		session string
		windows string
		want    string
		never   string
		out     string
	}{
		"no_session":            {session: "no", want: "[-d][-s][beehest][-n][Overview]", out: "The view is open. See it with: tmux attach -t beehest\n"},
		"session_with_overview": {session: "yes", windows: "@1|overview||0||Overview\n", want: "[has-session]", never: "[new-", out: "The view runs. Open it with: tmux attach -t beehest\n"},
		"session_that_lost_it":  {session: "yes", windows: "@2|item-1722-r1||0||Fix 1722\n", want: "[-d][-t][=beehest:][-n][Overview]", never: "[new-session]", out: "The view is open."},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			run := runView(t, "start", "", tc.windows, "HAS_SESSION="+tc.session, "BEEHEST_CONFIG=/a config", "BEEHEST_DATABASE_URL=postgres://u:secret@h/d")

			require.Zero(t, run.code, run.out)
			assert.Contains(t, run.calls, tc.want)
			assert.Contains(t, run.out, tc.out)
			assert.NotContains(t, run.calls, "secret", "the process list shows the arguments of tmux")

			if tc.never != "" {
				assert.NotContains(t, run.calls, tc.never)
			}

			if tc.never != "[new-" {
				assert.Contains(t, run.calls, "[-e][BEEHEST_CONFIG=/a config]")
				assert.Regexp(t, `\[sh\]\[/[^]]*/scripts/tmux-view\.sh\]\[loop\]\n`, run.calls)
			}
		})
	}
}

func TestView_TheOverviewWindowMarksItself(t *testing.T) {
	t.Parallel()

	run := runView(t, "loop", statusOf(), "", "TMUX_PANE=%7")

	require.Zero(t, run.code, run.out)
	assert.Contains(t, run.calls, "[set-option][-w][-t][%7][@beehest_run][overview]\n")
}

func TestView_RefusesAWrongSettingAndAnUnknownCommand(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		mode string
		env  string
		want string
	}{
		"session_with_a_space": {mode: "start", env: "BEEHEST_VIEW_SESSION=a b", want: "BEEHEST_VIEW_SESSION is not a session name"},
		"zero_seconds":         {mode: "start", env: "BEEHEST_VIEW_SECONDS=0", want: "take a whole number of 1 or more"},
		"keep_is_a_word":       {mode: "loop", env: "BEEHEST_VIEW_KEEP_SECONDS=long", want: "take a whole number of 1 or more"},
		"unknown_command":      {mode: "stop", env: "HAS_SESSION=no", want: "usage: sh tmux-view.sh start | loop"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			run := runView(t, tc.mode, statusOf(), "", tc.env)

			assert.Equal(t, 2, run.code, run.out)
			assert.Contains(t, run.out, tc.want)
			assert.Empty(t, run.calls)
		})
	}
}

func TestView_WithNoTmuxItSaysThatTheRoundDoesNotNeedIt(t *testing.T) {
	t.Parallel()

	shell, err := exec.LookPath("sh")
	require.NoError(t, err)

	cmd := exec.CommandContext(t.Context(), shell, "scripts/tmux-view.sh", "start") //nolint:gosec // the script under test
	cmd.Env = []string{"PATH=" + t.TempDir()}

	out, err := cmd.CombinedOutput()

	require.Error(t, err)
	assert.Equal(t, 1, cmd.ProcessState.ExitCode())
	assert.Equal(t, "tmux-view: tmux is not on the PATH. The round does not need this view: read `beehest status` in its place.\n", string(out))
}

package main

import (
	"cmp"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rogpeppe/go-internal/testscript"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// blockProbe is the shortest run that reaches what one builtin reads: the lines before the call, and the call.
// A round builtin runs only in a round item. stops is the text with which the builtin stops the run by itself.
type blockProbe struct{ before, call, item, stops string }

const (
	probeHead   = "gate(run = [\"true\"])\n    head = command(run = [\"git\", \"rev-parse\", \"HEAD\"]).stdout.strip()"
	probeRound  = "round/main"
	probeBare   = `head = "0123456789012345678901234567890123456789"`
	probeSpawn  = `runs = spawn(items = ["child-1"])`
	probeMember = `struct(item = item.id, head = "0123456789012345678901234567890123456789", closes = [])`
	probeTip    = `struct(commit = "0123456789012345678901234567890123456789", tree = "0123456789012345678901234567890123456789")`
)

// blockProbes holds a probe for each builtin. A builtin with no probe fails the test, so a new builtin gets one.
func blockProbes() map[string]blockProbe {
	return map[string]blockProbe{
		"agent": {call: `agent(prompt = "p.md", model = "sonnet", edits = False)`, stops: "claude is not installed"}, "command": {call: `command(run = ["true"])`},
		"gate": {call: `gate(run = ["true"])`}, "write": {call: `write(run = ["true"])`}, "sandbox": {call: `sandbox()`},
		"host_up": {call: `host_up()`}, "host_teardown": {call: `host_teardown()`},
		"wait": {call: `wait(question = "go on?", timeout = "1s")`}, "sleep": {call: `sleep(duration = "1s")`},
		"send": {call: `send(to = "item:" + item.id, topic = "t", value = 1)`}, "recv": {call: `recv(topic = "t", timeout = "1s")`},
		"publish": {call: `publish(key = "k", value = 1)`}, "progress": {probeSpawn, `progress(runs = runs.runs, key = "k")`, "", ""},
		"stream": {probeSpawn, `stream(run = runs.runs[0], timeout = "1s")`, "", ""}, "spawn": {call: `spawn(items = ["child-1"])`},
		"gather": {probeSpawn, `gather(runs = runs)`, "", ""}, "first_of": {call: `first_of(timeout = "1s")`},
		"cancel": {probeSpawn, `cancel(run = runs.runs[0])`, "", ""}, "run_read": {call: `run_read(items = ["child-1"])`},
		"lease_take":    {call: `lease_take(lease = "one")`},
		"lease_release": {`lease_take(lease = "one")`, `lease_release(lease = "one")`, "", ""},
		"push":          {probeHead, `push(branch = "probe-push", head = head, expect = "")`, "", ""},
		"push_tag":      {probeHead, `push_tag(tag = "probe-tag", head = head)`, "", ""},
		"pr_open":       {call: `pr_open(title = "t", base = "main")`},
		"pr_review":     {probeBare, `pr_review(head = head, event = "comment", text = "t", key = "k")`, "", ""},
		"merge":         {call: `merge(base = "main", repo = "o/r", name = "m", members = [` + probeMember + `])`},
		"pr_checks":     {call: `pr_checks()`}, "pr_feedback": {call: `pr_feedback()`},
		"pr_thread_resolve": {call: `pr_thread_resolve(thread = "t")`}, "pr_comment": {call: `pr_comment(text = "t", key = "k")`},
		"pr_edit": {call: `pr_edit(title = "t")`}, "pr_read": {call: `pr_read()`}, "pr_state": {call: `pr_state(pr = 1)`},
		"pr_fetch": {call: `pr_fetch(pr = 1)`}, "pr_list": {call: `pr_list()`}, "pr_merged": {call: `pr_merged(base = "main")`},
		"pr_history": {call: `pr_history()`}, "pr_closing": {call: `pr_closing()`}, "remote_branch": {call: `remote_branch()`},
		"pr_take":   {call: `pr_take(pr = 1, me = "me", idle = "24", grace = "24", step = "apply")`},
		"preflight": {call: `preflight()`}, "ci_sweep": {call: `ci_sweep(branch = "x", kind = "lane")`},
		"hand_off":      {call: `hand_off(prs = [` + probeMember + `], base = "main", repo = "o/r", own = {"logins": ["me"], "emails": ["me@example.com"]}, name = "h")`},
		"landing_proof": {call: `landing_proof(base = "main", start = ` + probeTip + `, end = ` + probeTip + `, landed = [` + probeMember + `])`},
		"base_fetch":    {call: `base_fetch(base = "main")`},
		"base_tip":      {call: `base_tip(base = "main", members = [])`},
		"item_read":     {call: `item_read()`}, "item_list": {call: `item_list()`},
		"item_create":  {call: `item_create(title = "t", key = "k")`},
		"item_comment": {call: `item_comment(id = item.id, text = "t", key = "k")`},
		"item_status":  {call: `item_status(id = item.id, status = "hold")`},
		"item_stop":    {call: `item_stop(step = "s", code = 1, reason = "stopped by the probe")`, stops: "stopped by the probe"},
		"issue_state":  {call: `issue_state(number = 1)`}, "issue_edit": {call: `issue_edit(number = 1, add = ["x"])`},
		"issue_assignees": {call: `issue_assignees(number = 1)`}, "keep_issues": {call: `keep_issues(text = "keep #1")`},
		"closing_references": {call: `closing_references(text = "fixes #1")`},
		"round_pass":         {call: `round_pass()`, item: probeRound}, "next_pass": {call: `next_pass()`, item: probeRound},
		"round_cut":        {call: `round_cut(old = "round-i", new = "round-ii", pr = 1, trunk = "main")`},
		"round_sync":       {call: `round_sync(base = "round-i", trunk = "main")`},
		"round_land":       {probeBare, `round_land(pr = 1, head = head, base_tip = head)`, "", ""},
		"integration_pull": {call: `integration_pull(base = "round-i", into = "main")`},
		"facts":            {call: `facts()`}, "env": {call: `env(name = "HOME")`}, "now": {call: `now()`},
		"earlier_calls": {call: `earlier_calls(call = "command")`},
		"earlier_reads": {call: `earlier_reads(kind = "wait", name = "wait")`},
		"patched":       {call: `patched(name = "p")`}, "struct": {call: `struct(a = 1)`},
		"paths_outside":      {call: `paths_outside(allow = ["*.go"], paths = ["a.go"])`},
		"forbidden_patterns": {call: `forbidden_patterns(text = "t", forbid_text = ["x"])`},
	}
}

// probeScript is the script of one builtin in one project. A builtin that needs a forge stops the run with the words "no forge"; any other builtin lets it finish.
func probeScript(probe blockProbe, project string, needsForge bool) string {
	item := cmp.Or(probe.item, "probe-1")
	add := "exec beehestreal item add p " + item + " --title t --body-file body.txt\n"

	outcome := []string{"exec", "says 'item " + item + " finished'", "! says 'no forge'"}
	if probe.stops != "" {
		outcome = []string{"! exec", "says '" + probe.stops + "'", "! says 'no forge'"}
	}

	if needsForge {
		outcome = []string{"! exec", "says 'no forge'"}
	}

	body := []string{`    if item.id != "` + item + `":`, `        return`}
	if probe.before != "" {
		body = append(body, "    "+probe.before)
	}

	body = append(body, "    "+probe.call)

	setup := []string{
		"isolate", "env HOME=$WORK/home", "exec git init -q -b main origin",
		"exec git -C origin -c user.name=e2e -c user.email=e2e@example.com commit -q --allow-empty -m start",
		"cp project.star config/projects/p.star",
	}
	if strings.Contains(project, "ORIGIN") {
		setup = append(setup, "replace config/projects/p.star ORIGIN $WORK/origin")
	}

	return strings.Join(setup, "\n") + "\n" + add +
		"exec beehestreal item add p child-1 --title t --body-file body.txt\n" +
		outcome[0] + " beehestreal run " + item + " p --workflow workflow.star\n" +
		strings.Join(outcome[1:], "\n") + "\n" +
		"-- body.txt --\nDo it.\n" +
		"-- p.md --\nSay ok.\n" +
		"-- home/.gitconfig --\n[user]\n\tname = e2e\n\temail = e2e@example.com\n" +
		"-- project.star --\n" + project +
		"-- workflow.star --\ndef main(item):\n" + strings.Join(body, "\n") + "\n"
}

// cmdSays is "says <text>": the last command wrote the text to one of its two outputs. A run prints a stop on the first and an error on the second.
func cmdSays(ts *testscript.TestScript, neg bool, args []string) {
	if len(args) != 1 {
		ts.Fatalf("usage: says <text>")
	}

	output := ts.ReadFile("stdout") + ts.ReadFile("stderr")
	if strings.Contains(output, args[0]) == neg {
		ts.Fatalf("says %q is %t for this output:\n%s", args[0], !neg, output)
	}
}

// TestBuildingBlocks_TheNeedOfEachBlockHolds runs each builtin in a project with no forge. The documents show "a forge" for a builtin that stops there,
// "a repository" for one that runs with a source, and nothing for one that also runs with no source.
func TestBuildingBlocks_TheNeedOfEachBlockHolds(t *testing.T) {
	t.Parallel()

	const (
		rest    = `sandbox = "off", gate = "true", test_report = "r.xml")` + "\n"
		sourced = `project(source = "ORIGIN", base_branch = "main", ` + rest
		bare    = `project(` + rest
	)

	probes, dir := blockProbes(), t.TempDir()

	var files []string

	write := func(name, script string) {
		file := filepath.Join(dir, name+".txt")
		require.NoError(t, os.WriteFile(file, []byte(script), e2eFileMode))
		files = append(files, file)
	}

	for _, module := range stepModules() {
		for _, builtin := range module.Builtins {
			probe, found := probes[builtin.Name]
			if !assert.True(t, found, "give %s a probe in blockProbes", builtin.Name) {
				continue
			}

			write(builtin.Name, probeScript(probe, sourced, builtin.NeedsForge))

			// A call with its own program is exempt from the repository that the builtin else needs.
			if !builtin.NeedsForge && (!builtin.NeedsRepository || builtin.ExemptKeyword != "") {
				write(builtin.Name+"_bare", probeScript(probe, bare, false))
			}
		}
	}

	tools := writeTools(t)

	testscript.Run(t, testscript.Params{
		Files:     files,
		Setup:     e2eSetup,
		Cmds:      map[string]func(*testscript.TestScript, bool, []string){"isolate": isolateFunc(tools), "replace": cmdReplace, "says": cmdSays},
		Condition: e2eCondition,
	})
}

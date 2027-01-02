package flow

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"text/template"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"go.starlark.net/starlark"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/fstree"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/workflow"
)

const (
	outputsFolder = "outputs"
	outputsMode   = 0o700
	// inputsFolder holds the data files of the agent calls, beside the output files. dataMode is the mode of a data file.
	inputsFolder = "inputs"
	dataMode     = 0o600
	// refusalLimit is the most characters of the reason of a refused output file that beehest shows and gives to an agent.
	refusalLimit = 2000
)

// agentArgs are the arguments of an agent call, and the folder and output file of its step.
type agentArgs struct {
	prompt string
	data   map[string]any
	runner string
	// label is the label keyword: a free text that the ledger and the status line show. It picks no behavior.
	label       string
	model       string
	timeout     time.Duration
	idleTimeout time.Duration
	// maxBudget is the max_budget_usd of the step: the most dollars that the agent may spend. 0 means the step sets no cap.
	maxBudget float64
	// maxContext is the max_context_percent of the step: the share of the context window, in percent, at which the step stops with the stop reason context. 0 means no limit.
	maxContext int
	// timeoutAsStop is the timeout_as_stop of the step: true gives a run that a timeout ended as a result with the stop timeout, and false fails the step.
	timeoutAsStop bool
	pin           string
	// at is the fetched head that a step with no edits reads in its checkout. It is empty for the head of the item.
	at string
	// atGiven is true for a call that writes the at keyword, also as an empty text.
	atGiven bool
	scope   scope
	start   startMark
	// committed lists for the scope the paths that the commits of the item changed.
	committed committedPaths
	// plain is true when the project has no repository: the item folder is a plain folder, and no step reads git there.
	plain bool
	// startHead is the commit of the item folder when the render step ran, which is before the agent starts. It is the baseline of the whole call, not of one try. It is empty for a record made before the render step kept it.
	startHead string
	// identity is the name and the email of the clone that the first render step of the run recorded, or nil for a record that holds none. readIdentity reads those of the clone now.
	// identityFile is the config file of the clone, or empty when the engine has no record of the folder.
	identity     *agent.GitIdentity
	readIdentity func(ctx context.Context) agent.GitIdentity
	identityFile string
	// base is the base branch of the round of the item, or empty. step is the name of the step of the call.
	base string
	step string
	// declared are the outputs of the call, each with the schema of its value when the call gave one.
	declared []workflow.Output
	// soleOutput is the declared output that may stand alone: when it holds a text, the agent may leave out the others. Empty means that every declared output is required.
	soleOutput string
	resume     string
	// place is where the call is. A call finds by it the runs that a resume kept.
	place callPlace
	// fallback is the fallback keyword: the free model and runner that the call runs on while its own usage window is spent. The zero value means none.
	fallback workflow.Fallback
	// onFallback is true for a call that runs on the free fallback: the pick of its login said so, or it resumes a session that a fallback made.
	onFallback bool
	// skill is the skill keyword: the skill that the CLI loads before the first turn. Empty means none. The render step records it, so an edit of the file does not change it.
	skill string
	// login is the runner that the call has before its prompt is rendered: the one that it names, that owns its session or that the run picked. It is empty for a call that chooses at its start.
	login string
	// edits is the edits argument: false starts the step so that Claude Code refuses each file edit.
	edits bool
	// subagents is the subagents argument: false starts the step with no tool that starts a subagent.
	subagents bool
	tries     int
	dir       string
	// git is the runner of the engine for git in dir.
	git  proc.Runner
	file string
	// own is the folder where the engine keeps its own files for the call. Each replay computes it again, and no plan opens it.
	own string
	// sandbox is the sandbox keyword as written. box is the sandbox the step runs with, which the render step records, or nil for no sandbox.
	sandbox sandboxChoice
	box     *model.Sandbox
	// skills are the skills that the prompt declares through the template function skill, which the render step records. The step gets these skills.
	skills []string
	// record is the JSON text of the data keyword, and dataFile the file that the prompt names for it. Both are empty for a call with no data.
	record   string
	dataFile string
	// outputCheck is the output_check keyword, or nil. judge runs it on the outputs that the step read, and is nil when the call has none.
	outputCheck starlark.Callable
	judge       func(outputs map[string]any) (string, error)
}

// agentCall unpacks the arguments of the agent builtin. The second result is the label of the call.
func agentCall(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (agentArgs, string, error) {
	a := agentArgs{tries: 1, edits: true, atGiven: gave(kwargs, atKeyword)}
	raw := agentRaw{}

	err := unpack(b, args, kwargs, map[string]any{
		"prompt": &a.prompt, "model": &a.model, "runner": &a.runner, "inputs": &raw.inputs, "outputs": &raw.outputs, "pin": &a.pin,
		"resume": &a.resume, "skill": &a.skill, "allow_paths": &raw.allow, "output_tries": &a.tries, "sole_output": &a.soleOutput,
		"edits": &a.edits, "subagents": &a.subagents, workflow.LabelKeyword: &a.label, timeoutKeyword: &raw.timeout, "idle_timeout": &raw.idle, "timeout_as_stop": &a.timeoutAsStop, "max_budget_usd": &raw.budget, "max_context_percent": &a.maxContext, string(sandboxKeyword): &raw.sandbox, nameKeyword: &raw.name,
		"data": &raw.data, atKeyword: &a.at, workflow.FallbackKeyword: &raw.fallback, workflow.OutputCheckKeyword: &raw.check,
	})
	if err == nil && a.model == "" {
		err = errors.New("an agent call needs a model. Add model = \"sonnet\" or the name of another model")
	}

	if err != nil {
		return a, "", err
	}

	return a, raw.name, a.read(raw)
}

// agentRaw are the arguments of an agent call that need a check before they are used. name is the name keyword, the suffix of the step name.
type agentRaw struct {
	name, timeout, idle    string
	inputs, outputs        starlark.Value
	allow, sandbox, budget starlark.Value
	data                   starlark.Value
	fallback, check        starlark.Value
}

// read checks the raw arguments of an agent call and keeps the result in a.
func (a *agentArgs) read(raw agentRaw) (err error) {
	if err = workflow.OutputTries(a.tries); err != nil {
		return err
	}

	if err = a.limits(raw); err != nil {
		return err
	}

	if err = a.values(raw); err != nil {
		return err
	}

	if a.sandbox, err = readSandbox(raw.sandbox); err != nil {
		return err
	}

	return a.lists(raw)
}

// values reads the inputs of the prompt, the data of the data file, the fallback and the output_check of an agent call.
func (a *agentArgs) values(raw agentRaw) (err error) {
	if a.data, err = workflow.InputMap(raw.inputs); err != nil {
		return err
	}

	if err = a.fallbackOf(raw); err != nil {
		return err
	}

	if a.outputCheck, err = workflow.ReadOutputCheck(raw.check); err != nil {
		return err
	}

	a.record, err = workflow.DataRecord(raw.data)

	return err
}

// fallbackOf reads the fallback keyword of an agent call. Its runner must differ from the runner that the call names.
func (a *agentArgs) fallbackOf(raw agentRaw) (err error) {
	if a.fallback, err = workflow.ReadFallback(raw.fallback); err != nil {
		return err
	}

	if a.runner != "" && a.runner == a.fallback.Runner {
		return fmt.Errorf("%s.%s is the same runner as the call, %s. Name another runner for the fallback", workflow.FallbackKeyword, workflow.FallbackRunner, a.runner)
	}

	return nil
}

// limits reads the timeout, the idle timeout, the dollar cap and the context limit of an agent call.
func (a *agentArgs) limits(raw agentRaw) (err error) {
	if err = workflow.ContextPercent(a.maxContext); err != nil {
		return err
	}

	if a.timeout, err = workflow.Duration("timeout", raw.timeout); err != nil {
		return err
	}

	if a.idleTimeout, err = workflow.Duration("idle_timeout", raw.idle); err != nil {
		return err
	}

	if raw.budget == nil { // the keyword is left out: the step sets no cap
		return nil
	}

	a.maxBudget, err = workflow.Dollars("max_budget_usd", raw.budget)

	return err
}

// lists reads the list arguments of an agent call.
func (a *agentArgs) lists(raw agentRaw) (err error) {
	if a.declared, err = workflow.Outputs(raw.outputs); err != nil {
		return err
	}

	if err = workflow.SoleOutput(a.soleOutput, a.declared); err != nil {
		return err
	}

	if a.outputCheck != nil && len(a.declared) == 0 {
		return errors.New("output_check needs outputs, because it reads the outputs of the step. Declare them, or remove output_check")
	}

	a.scope, err = readScope(raw.allow)

	return err
}

// outputFile is the path where the agent of a step writes its declared outputs: the one file of a folder of its own in the outputs folder of the state
// folder, so the file never dirties the worktree of the item and the sandbox can name that folder as a working directory and open no other output file.
func outputFile(state, item, step string) string {
	return filepath.Join(callFolder(state, outputsFolder, item, step), "output.json")
}

// OutputsFolder returns the folder of the state folder that holds the output files of the agent steps.
func OutputsFolder(state string) string { return filepath.Join(state, outputsFolder) }

// dataFile is the path where the phase of a step writes the data of the call: the one file of a folder of its own in the inputs folder of the state folder,
// so the sandbox can name that folder as a working directory and open no other file.
func dataFile(state, item, step string) string {
	return filepath.Join(callFolder(state, inputsFolder, item, step), "data.json")
}

// callFolder is the folder of one item and step in a folder of the state folder. A dot or a separator in a name is escaped, so two pairs of item and step
// never share a folder.
func callFolder(state, folder, item, step string) string {
	return filepath.Join(state, folder, model.SafeName(item)+"."+model.SafeName(step))
}

// dataFileOf is the data file of the call, or "" for a call with no data.
func (a agentArgs) dataFileOf(state, item, step string) string {
	if a.record == "" {
		return ""
	}

	return dataFile(state, item, step)
}

// agent runs an agent call. The prompt is rendered once and recorded as the note of the first step, so a replay never reads the prompt file again.
// Each run of the agent is a phase on the agents queue, keyed by login. After each run a second step reads the output file and checks the skills.
func (s *script) agent(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	a, label, err := agentCall(b, args, kwargs)
	if err != nil {
		return nil, err
	}

	if err = s.checkAt(a); err != nil {
		return nil, err
	}

	name, login, prompt, err := s.ready(&a, label)
	if err != nil {
		return nil, err
	}

	outputs, err := s.agentAndCommit(name, a, a.phase(s.in, login, prompt, s.treeStart, a.place))
	if err != nil {
		return nil, err
	}

	return result(withZeros(outputs, agentZeros()))
}

// checkAt refuses the at keyword on a step that may edit, which works in the item folder, and with a commit that no pr_fetch of this run returned.
// After a pr_fetch it also refuses a step with no edits and no at, because that step reads the item folder and not the pull request. An empty at says that this is meant.
// pr_fetch judges who wrote the pull request, so a run gets a checkout of no code that it was not allowed to fetch.
func (s *script) checkAt(a agentArgs) error {
	switch {
	case !a.atGiven && !a.edits && len(s.fetched) > 0:
		return errors.New("this run fetched a pull request, and an agent call with edits = False and no at reads the item folder, not the pull request. Pass at = <the result of pr_fetch>.head to read the pull request, or at = \"\" to read the item folder on purpose")
	case a.at == "":
		return nil
	case a.edits:
		return errors.New("agent keyword at needs edits = False, because the step reads the pull request in a read-only checkout. Add edits = False, or remove at")
	default:
		return s.checkFetched("agent", a.at)
	}
}

// checkFetched refuses a commit that no pr_fetch of this run returned, for the at keyword of builtin.
func (s *script) checkFetched(builtin, at string) error {
	if slices.Contains(s.fetched, at) {
		return nil
	}

	return fmt.Errorf("%s keyword at names the commit %s, which no pr_fetch of this run returned. Pass the head of a pr_fetch call, such as at = fetched.head", builtin, at)
}

// ready returns the step name, the login and the rendered prompt of an agent call. The login comes first, so a call that waits for a usage cap holds no start mark.
func (s *script) ready(a *agentArgs, label string) (name, login, prompt string, err error) {
	if name, err = s.name("agent", label); err != nil {
		return "", "", "", err
	}

	a.box, a.judge = a.sandbox.effective(s.runMode()), s.judge(a.outputCheck)
	a.place = s.nextPlace(label)

	if login, err = s.loginFor(a); err != nil {
		return "", "", "", err
	}

	a.login = login

	if err = s.checkRunners(a, login); err != nil {
		return "", "", "", err
	}

	prompt, err = s.promptOf(a, name, login)

	return name, login, prompt, err
}

// checkSkillLines refuses the skill, before the render step and any agent start, when one of the runners that are known then has no line that loads it.
func (s *script) checkSkillLines(skill string, runners ...string) error {
	for _, runner := range runners {
		if skill == "" || runner == "" {
			continue
		}

		if _, err := s.skillLineOn(runner, skill); err != nil {
			return err
		}
	}

	return nil
}

// skillLineOn is the line that loads the skill on the runner.
func (s *script) skillLineOn(runner, skill string) (string, error) {
	line := s.e.skillLine(runner, skill)
	if line == "" {
		return "", fmt.Errorf("runner %s has no line that loads a skill before the first turn, so the step cannot start with the skill %s. The step did not start. Run it on a runner of an agent that has one", runner, skill)
	}

	return line, nil
}

// promptOf finds the folder and the output file of the call, then renders the prompt in a step and returns it. login is the runner that the call runs on.
func (s *script) promptOf(a *agentArgs, name, login string) (string, error) {
	if err := s.prepare(a, name); err != nil {
		return "", err
	}

	if err := s.markStart(a, name); err != nil {
		return "", err
	}

	// The sandbox is recorded with the prompt, in the same step, so a replay reads the sandbox of the first run and never the current default of the project.
	a.identity = s.identity

	rendered, err := runStep(s.e, s.ctx, name+renderSub, s.renderStep(*a, login))
	if err != nil {
		return "", err
	}

	err = a.recall(rendered.Outputs)
	s.identity = cmp.Or(s.identity, a.identity)

	return rendered.Note, err
}

// recall reads the sandbox and the output file that the render step recorded. A replay keeps the recorded path.
// A call that really starts and declares outputs stops before the step that makes the empty file when the recorded path is not the one file of the folder of its call.
// A finished call replays from its record and never runs that check.
// A record made before the path was pinned keeps the computed path. A recorded prompt that names a data file other than
// the file that the phase writes for this item and step stops the call, because the agent would read a file that the engine did not write.
func (a *agentArgs) recall(outputs map[string]any) (err error) {
	a.file = recalledOutputFile(outputs, a.file)
	a.startHead, _ = outputs[recordedStartHead].(string) //nolint:errcheck // a record made before the start head was kept has none
	a.identity = recalledIdentity(outputs)
	given, err := recalledData(outputs)
	if err != nil {
		return err
	}

	if given.File != "" && given.File != a.dataFile {
		return fmt.Errorf("the recorded prompt names the data file %s, and the data file of this item and step is %s. The step did not start. Start a new run", given.File, a.dataFile)
	}

	a.record = given.Text

	if err = a.makeOutputFolder(); err != nil {
		return err
	}

	return a.recallLimits(outputs)
}

// recallLimits reads the sandbox, the skill keyword and the skills that the render step recorded. A record that holds none of them replays with none.
func (a *agentArgs) recallLimits(outputs map[string]any) (err error) {
	if a.box, err = recalledSandbox(outputs); err != nil {
		return err
	}

	a.skill, _ = outputs[recordedSkill].(string) //nolint:errcheck // a call with no skill keyword records none
	a.skills, err = recalledSkills(outputs)

	return err
}

// renderSub ends the name of the step that renders the prompt of an agent call and records its model.
const renderSub = "/render"

// renderStep returns the step that renders the prompt of an agent call, records the sandbox, the lane kind, the login and the model of the call and marks its start commit.
func (s *script) renderStep(a agentArgs, login string) func(context.Context) (stepResult, error) {
	return func(ctx context.Context) (stepResult, error) {
		prompt, skills, err := s.render(ctx, a)
		if err != nil {
			return stepResult{Note: prompt}, err
		}

		if err := s.recordedOrReadIdentity(ctx, &a); err != nil {
			return stepResult{Note: prompt}, err
		}

		head, err := a.writeStartMark(ctx)
		if err != nil {
			return stepResult{Note: prompt}, err
		}

		a.skills = skills

		return stepResult{Note: prompt, Outputs: a.recordOutputs(head, login)}, nil
	}
}

// recordedOrReadIdentity keeps the identity that the record of the run holds. With none, it reads the clone and stops as requireIdentity does.
func (s *script) recordedOrReadIdentity(ctx context.Context, a *agentArgs) error {
	if a.plain || a.identity != nil {
		return nil
	}

	identity := a.readIdentity(ctx)
	if err := s.requireIdentity(*a, identity); err != nil {
		return err
	}

	a.identity = &identity

	return nil
}

// requireIdentity stops a project with a forge whose clone has no user.name or no user.email, before the first agent of the run starts.
// A commit of beehest in such a clone names an address with no account. A run whose record already holds an identity is not read again, so it goes on.
func (s *script) requireIdentity(a agentArgs, identity agent.GitIdentity) error {
	if s.e.facts(s.in.Project).Forge == "" || identity.Name != "" && identity.Email != "" {
		return nil
	}

	next := afterFailure(workflowID(s.ctx), s.in.Item, s.in.Project)
	if identity.Err != nil {
		return fmt.Errorf("%w. The agent did not start. Repair the git config of %s. %s", identity.Err, a.dir, next)
	}

	return fmt.Errorf("the clone %s has no user.name or no user.email, so a commit would have an address with no account and the merge refuses it. "+
		"The agent did not start. Run `git config --global user.name 'Your Name'` and `git config --global user.email you@example.com` in your home folder, with your own name and address.%s %s",
		a.dir, agent.CloneIdentityNote(a.identityFile), next)
}

// recordOutputs is the record of the render step: the output file, the start commit, the login, the label and model when set, the sandbox, the skill keyword and the skills of the prompt, and the data and its file.
func (a agentArgs) recordOutputs(head, login string) map[string]any {
	outputs := map[string]any{recordedOutputFile: a.file, recordedStartHead: head, recordedLogin: login}
	for name, text := range map[string]string{recordedLabel: a.label, recordedModel: a.model, recordedSkill: a.skill} {
		if text != "" {
			outputs[name] = text
		}
	}

	if a.fallback.Runner != "" {
		outputs[recordedFallback] = a.fallback.Runner + "/" + a.fallback.Model
	}

	maps.Copy(outputs, recordIdentity(a.identity))
	maps.Copy(outputs, recordSandbox(a.box))
	maps.Copy(outputs, recordSkills(a.skills))
	maps.Copy(outputs, recordData(promptData{File: a.dataFile, Text: a.record}))

	return outputs
}

// prepare finds the folder and the output file of an agent call.
func (s *script) prepare(a *agentArgs, name string) (err error) {
	if a.dir, err = s.tree(s.ctx); err != nil {
		return fmt.Errorf("find the folder of item %s: %w", s.in.Item, err)
	}

	if a.dir == "" {
		return fmt.Errorf("item %s of project %s has no folder for the agent", s.in.Item, s.in.Project)
	}

	a.git, a.identityFile, a.plain = s.e.deps.Trees.Git(a.dir), s.e.deps.Trees.IdentityFile(a.dir), !s.hasRepository()
	a.base, a.step, a.own, a.committed = s.in.Base, name, engineFolder(s.e.dir, s.in.Item, name), s.committed()
	dir := a.dir
	a.readIdentity = func(ctx context.Context) agent.GitIdentity { return s.e.deps.Trees.Identity(ctx, dir) }

	if err = a.refusePlain(s.in.Project); err != nil {
		return err
	}

	a.file, a.dataFile = outputFile(s.e.dir, s.in.Item, name), a.dataFileOf(s.e.dir, s.in.Item, name)

	return a.makeOutputFolder()
}

// makeOutputFolder makes the folder of the output file of a call that declares outputs or commits. A call with neither gets no folder.
func (a agentArgs) makeOutputFolder() error {
	if len(a.wanted()) == 0 {
		return nil
	}

	if err := os.MkdirAll(filepath.Dir(a.file), outputsMode); err != nil {
		return fmt.Errorf("make the folder of the output file: %w", err)
	}

	return nil
}

// refusePlain refuses the keywords that read git in an item folder of a project with no repository: the pin and the allowed paths.
// It accepts every call of a project with a repository.
func (a agentArgs) refusePlain(project string) error {
	if !a.plain {
		return nil
	}

	for keyword, set := range map[string]bool{"pin": a.pin != "", "allow_paths": a.scope.active()} {
		if set {
			return fmt.Errorf("agent keyword %s reads git, and project %s has no repository. Set `source` or `forge` in the project file, or remove %s", keyword, project, keyword)
		}
	}

	return nil
}

// phase makes the input of the phase that runs the agent. treeStart is the commit of the worktree of a round item that the run made, and place is where the call is.
func (a agentArgs) phase(in ItemInput, login, prompt, treeStart string, place callPlace) PhaseInput {
	input := PhaseInput{
		Item: in.Item, Project: in.Project, Login: login, Prompt: prompt,
		Resume: a.resume, Model: a.model, Timeout: a.timeout, IdleTimeout: a.idleTimeout, MaxBudget: a.maxBudget, MaxContextPercent: a.maxContext,
		TimeoutAsStop: a.timeoutAsStop, NoEdits: !a.edits, At: a.at, Subagents: a.subagents, OutputFile: a.file, Outputs: a.wanted(), Shapes: a.shapes(), Sandbox: a.box, Skills: a.skills, StartHead: a.startHead, TreeStart: treeStart, Base: in.Base,
		Data: a.record, Place: place,
	}

	if a.fallbackActive() || a.onFallback {
		input.FallbackRunner, input.OnFallback = a.fallback.Runner, a.onFallback
	}

	return input
}

// fallbackActive says whether the call may move to its fallback. A call that resumes a session never moves: the session belongs to one CLI.
func (a agentArgs) fallbackActive() bool {
	return a.fallback.Runner != "" && a.resume == ""
}

// render checks the pin, reads the prompt file and fills it. The data are the inputs, output_file and data_file.
// It returns the prompt and the skills of the step: those that the prompt declares and the one of the skill keyword. The start puts the line that loads that one in front, because the line belongs to the runner.
func (s *script) render(ctx context.Context, a agentArgs) (string, []string, error) {
	if err := checkPin(ctx, a.git, a.pin); err != nil {
		return "", nil, err
	}

	path, text, err := s.promptFile(a.prompt)
	if err != nil {
		return "", nil, err
	}

	filled, skills, err := FillPrompt(string(text), templateData(a))
	if err != nil {
		return "", nil, fmt.Errorf("prompt file %s: %w", path, err)
	}

	if a.skill != "" {
		skills = withSkill(skills, a.skill)
	}

	return filled, skills, nil
}

// templateData is the data that fills the template of the prompt of a step: the inputs, output_file and data_file.
func templateData(a agentArgs) map[string]any {
	data := maps.Clone(a.data)
	data["output_file"] = a.file
	data["data_file"] = a.dataFile

	return data
}

// withSkill returns the skills with the name added at the end, once.
func withSkill(skills []string, name string) []string {
	if slices.Contains(skills, name) {
		return skills
	}

	return append(skills, name)
}

// promptFile reads the prompt file. A relative path starts at the folder of the workflow file.
func (s *script) promptFile(path string) (string, []byte, error) {
	if !filepath.IsAbs(path) {
		path = filepath.Join(filepath.Dir(s.in.File), path)
	}

	text, err := fs.ReadFile(os.DirFS(filepath.Dir(path)), filepath.Base(path))
	if err != nil {
		return "", nil, fmt.Errorf("read the prompt file: %w", err)
	}

	return path, text, nil
}

// FillPrompt executes a prompt template and returns the text with the skills that the template declares. A name that the data lacks is an error.
func FillPrompt(text string, data map[string]any) (string, []string, error) {
	var declared skillDeclarations

	tmpl, err := template.New("prompt").Option("missingkey=error").Funcs(declared.funcs()).Parse(text)
	if err != nil {
		return "", nil, err
	}

	var out bytes.Buffer

	err = tmpl.Execute(&out, data)

	return out.String(), declared.names, err
}

// checkPin refuses a folder whose HEAD is not the pin. An empty pin accepts any HEAD.
func checkPin(ctx context.Context, tree proc.Runner, pin string) error {
	if pin == "" {
		return nil
	}

	head, err := folderHead(ctx, tree)
	if err != nil {
		return err
	}

	if head != pin {
		return fmt.Errorf("the pin is %s and HEAD of the item folder is %s. Check out the pinned commit, or change the pin", pin, head)
	}

	return nil
}

// attempts runs the agent up to a.tries times in all. The try after a bad output file corrects the file: it goes on with the session of the run that left it, and
// its prompt says what is wrong. A resume of a run that a bad output file ended adds one try.
func (s *script) attempts(name string, a agentArgs, in PhaseInput) (stepResult, error) {
	var skills []string

	for try := 1; ; try++ {
		done, err := s.attempt(name, a, &in, &skills, try)
		if err != nil || done.Note == "" {
			return done, err
		}

		if (try >= a.tries || done.Final) && !s.keptAgents[done.run].Retry {
			return stepResult{}, errors.New(done.Note)
		}
	}
}

// attempt removes the old output file in a recorded step, runs the agent and reads what it left. A correction keeps the refused file, so the agent can edit it.
// skills holds the skills of the tries so far, which the result of the call lists. A refused run leaves its correction in in.
// The removal is recorded, so a replay after the agent finished never removes the file again.
// A run that a provider limit stopped is followed by a wait for the reset and a rerun inside the same try: a limit spends no output try and no lane.
// Each phase looks at the caps first, because the limited run can have spent money before the limit stopped it.
// The first try that reads the start of the tracked files leaves it in in, so each later try carries it and the end check compares with the start of the call.
func (s *script) attempt(name string, a agentArgs, in *PhaseInput, skills *[]string, try int) (stepResult, error) {
	in.Severity, in.Call, in.Rerun = string(s.severity), name, try > 1

	if err := s.clearOutput(name, a, *in, try); err != nil {
		return stepResult{}, err
	}

	start, ended, err := s.runPastLimits(name, a, *in, try)
	if err != nil {
		return stepResult{}, err
	}

	in.carry(&ended, skills)

	done, err := s.read(name, a, ended, try)
	in.takeRefusal(a.file, start, ended, done)

	return done, err
}

// carry keeps in in the start of the tracked files that the first try read, and gives the run the skills of each try so far.
func (in *PhaseInput) carry(ended *PhaseOutput, skills *[]string) {
	if in.StartTracked == nil {
		in.StartTracked = ended.StartTracked
	}

	*skills = withSkills(*skills, ended.Skills)
	ended.Skills = *skills
}

// takeRefusal leaves in in the correction of a run whose output file beehest refused, for the next try.
func (in *PhaseInput) takeRefusal(file string, start PhaseInput, ended PhaseOutput, done stepResult) {
	// Refused edits end the corrections: the run that follows them starts again with the prompt of the step.
	if done.Final {
		in.Refused = nil
	}

	if done.Note == "" || done.Final {
		return
	}

	// The login makes a start on another runner drop the session, which that runner does not hold.
	in.Login, in.Refused = start.Login, correction(file, done.Note, cmp.Or(ended.Session, ended.ResumeOf))
}

// withSkills adds to the skills of the earlier tries each skill of the last run that they lack.
func withSkills(earlier, last []string) []string {
	if len(earlier) == 0 {
		return last
	}

	all := slices.Clone(earlier)

	for _, skill := range last {
		if !slices.Contains(all, skill) {
			all = append(all, skill)
		}
	}

	return all
}

// correction is what the next try gets after beehest refused the output file of a run. session is empty when the run named none.
func correction(file, problem, session string) *LostRun {
	told := "beehest refused the output file of this step: " + strings.TrimSuffix(problem, ".") + ". Read `git status`, `git diff` and " + file +
		" first. If the work of the step is complete, correct the file only. If it is not, complete the work, then write the file." +
		" An empty diff does not show that the work is complete."

	return &LostRun{Session: session, Note: "An earlier run of this step left no correct output file. " + told, Continue: told}
}

// runPastLimits runs a new phase of one try after each cap stop and each provider limit, and returns the first run that neither stopped.
// base is the input that each limit rerun starts from. It also returns the input that this run started with.
// A rerun after a limit carries the start of the tracked files that the run before it read, so it does not read the folder that run changed.
func (s *script) runPastLimits(name string, a agentArgs, base PhaseInput, try int) (PhaseInput, PhaseOutput, error) {
	look, in, counts := 0, base, limitCounts{}

	for {
		start, ended, err := s.startOnce(name, a, in)
		base.StartTracked = cmp.Or(base.StartTracked, ended.StartTracked)

		switch {
		case err != nil || (ended.CapStop == nil && ended.Limit == nil):
			return start, ended, err
		case ended.CapStop != nil:
			err = s.holdAtCap(name, try, look, ended.CapStop)
			look++
		default:
			in, err = s.waitOutLimit(name, a, base, start, ended, try, &counts)
		}

		if err != nil {
			return PhaseInput{}, PhaseOutput{}, err
		}
	}
}

// startOnce chooses the runner of the next start of the call and runs the agent there. It returns the input that the agent started with.
func (s *script) startOnce(name string, a agentArgs, in PhaseInput) (PhaseInput, PhaseOutput, error) {
	start, err := s.chooseRunner(name, a, in)
	if err != nil {
		return in, PhaseOutput{}, err
	}

	ended, err := s.runOnce(name, start)

	return start, ended, err
}

// sessionOwner is the runner that holds a session: its login, the model of its run, and whether it is the free fallback of its call.
type sessionOwner struct {
	login, model string
	free         bool
}

// keepSession notes the runner of a session of a call with a fallback, and of each session that resumes one. Such a call picks its runner
// at its own start and the run keeps no login for it, so a later call that resumes the session finds the runner here. A replay notes it again from the records.
func (s *script) keepSession(in PhaseInput, session string) {
	_, resumed := s.sessions[in.Resume]
	if session == "" || in.FallbackRunner == "" && !resumed {
		return
	}

	if s.sessions == nil {
		s.sessions = map[string]sessionOwner{}
	}

	s.sessions[session] = sessionOwner{login: in.Login, model: in.Model, free: in.OnFallback}
}

// runOnce runs the agent once as a phase. The cost of a run that failed goes to the stream of failed runs, which a resume keeps, so every total
// and the run cap count it after a resume too. The write and its step record are one transaction, so a replay appends nothing.
// The error of the failed run stays the error of the step, so a failure to write the cost is not reported over it.
func (s *script) runOnce(name string, in PhaseInput) (PhaseOutput, error) {
	tree, err := rootRun(s.e.store(), workflowID(s.ctx))
	if err != nil {
		return PhaseOutput{}, fmt.Errorf("find the item tree of item %s: %w", s.in.Item, err)
	}

	run := workflowID(s.ctx)
	in.Tree, in.taken = tree, s.takenAgents
	in.finished = s.keptAgents.endedRuns(run, in.Place, s.takenAgents)
	in.moved = s.fileChanged && !in.Rerun && s.keptAgents.elsewhere(run, in.Place, s.takenAgents)

	ended, err := s.queueChecked(in)
	s.takenAgents = append(s.takenAgents, ended.run)
	s.past.take(in, ended.run)

	if err != nil && s.running() {
		s.keepFailedRun(failedRunOf(name, ended))
	}

	return ended, err
}

// queueChecked runs the phase and refuses a run on a free fallback that reported a cost.
func (s *script) queueChecked(in PhaseInput) (PhaseOutput, error) {
	ended, err := s.e.queuePhase(s.ctx, in)
	refusal := refuseCostOnFree(in, ended)

	switch {
	case err != nil && refusal != nil:
		return ended, errors.Join(refusal, err)
	case err != nil:
		return ended, err
	}

	s.keepSession(in, ended.Session)

	return ended, refusal
}

// refuseCostOnFree refuses a run on the fallback of a call that reported a cost: the call declared the fallback free, and the engine checks the promise.
func refuseCostOnFree(in PhaseInput, ended PhaseOutput) error {
	paid := ended.PaidOnFree
	if paid == nil {
		return nil
	}

	return fmt.Errorf("REFUSE: the fallback runner %s with model %s is declared free, and the step %s of item %s reported a cost of %g dollars. Fix the fallback or remove it. %s",
		paid.Login, paid.Model, in.Call, in.Item, paid.Dollars, startOverStep(in.Run, in.Item, in.Project))
}

// keepFailedRun writes the cost of a failed agent run to the stream of failed runs.
func (s *script) keepFailedRun(failed failedRun) {
	if err := dbos.WriteStream(s.ctx, failedRunsStream, failed); err != nil {
		s.e.logger.Warn("cannot keep the cost of the failed agent run; the totals leave it out", "item", s.in.Item, "step", failed.Call, "error", err)
	}
}

// running is false once the run is stopped. A stopped wait leaves its reading goroutine running, and it shares the step counter of the run:
// a stopped run records no step.
func (s *script) running() bool {
	return s.ctx.Err() == nil
}

// read reads what a finished run left, in a recorded step. The run cap counts the cost from the record.
func (s *script) read(name string, a agentArgs, ended PhaseOutput, try int) (stepResult, error) {
	done, err := runStep(s.e, s.ctx, name+readSub+strconv.Itoa(try), func(ctx context.Context) (stepResult, error) {
		return keptOr(s.keptAgents[ended.run].Record, func() (stepResult, error) {
			done, err := readAgent(ctx, a, ended)
			if err == nil && done.Note != "" && !done.Final {
				s.e.warnOf(workflowID(s.ctx))(ctx, fmt.Sprintf("step %s, try %d: beehest refused the output file: %s", name, try, done.Note))
			}

			return done, err
		})
	})
	done.run = ended.run

	return done, err
}

// countFailedRun records the cost of a run whose limit step failed, in a step of its own, so the totals count it. The error of the limit step
// stays the error of the step, so a failure to record the cost is not reported over it. The caller records it only while the run is running.
// Only the failure of the limit step writes this record.
func (s *script) countFailedRun(name string, try int, spend agent.Spend) {
	_, err := runStep(s.e, s.ctx, name+spentSub+strconv.Itoa(try), func(context.Context) (stepResult, error) {
		return stepResult{Outputs: spendOutputs(spend)}, nil
	})
	if err != nil {
		s.e.logger.Warn("cannot record the cost of the limited agent run; the totals leave it out", "item", s.in.Item, "step", name, "error", err)
	}
}

// clearOutput makes the output file of an agent call empty in a recorded step: it removes the old file, and a call that declares outputs gets a new empty one.
// A call whose output file is not the one file of its own folder stops first, in the same step, so the stop makes no file and a replay of a finished step does not run it.
func (s *script) clearOutput(name string, a agentArgs, in PhaseInput, try int) error {
	_, err := runStep(s.e, s.ctx, name+clearSub+strconv.Itoa(try), func(context.Context) (stepResult, error) {
		if checkErr := s.e.checkOutputFile(in); checkErr != nil {
			return stepResult{}, checkErr
		}

		return stepResult{}, a.emptyOutput(in.Refused != nil)
	})

	return err
}

// emptyOutput removes what is at the name of the output file, a folder with its content too, and makes a new empty file. It fails when another entry, a link
// included, is at that name by then.
// A call that declares no outputs and does not commit has no output file and no folder, so it touches nothing.
// The step stays recorded for such a call, so the step numbers of a run recorded before this rule still replay.
// With keep, the new file holds the content of a regular old file within the limit, for the run that corrects it.
func (a agentArgs) emptyOutput(keep bool) error {
	if len(a.wanted()) == 0 {
		return nil
	}

	kept := a.refusedContent(keep)

	if err := os.RemoveAll(a.file); err != nil {
		return fmt.Errorf("remove the old output file: %w", err)
	}

	file, err := os.OpenFile(a.file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, dataMode)
	if err != nil {
		return fmt.Errorf("make the empty output file: %w", err)
	}

	_, err = file.Write(kept)

	return errors.Join(err, file.Close())
}

// refusedContent is the content of the refused file, read before the file is removed. It is empty without keep, and for a file that is no plain file or is too large.
func (a agentArgs) refusedContent(keep bool) []byte {
	if !keep {
		return nil
	}

	content, _ := readOutputFile(a.file)

	return content
}

// dollars writes an amount of dollars with at most four decimals and no trailing zero.
func dollars(amount float64) string {
	return strings.TrimSuffix(strings.TrimRight(strconv.FormatFloat(amount, 'f', 4, floatBits), "0"), ".")
}

// readAgent records the violations and the skills of a finished run and reads its declared outputs.
// A violation does not fail the step: the workflow reads `violations` and decides. A problem with the output file is the Note of the result,
// so the caller can run the agent again.
func readAgent(ctx context.Context, a agentArgs, ended PhaseOutput) (stepResult, error) {
	head, rewrote, violations, err := a.endState(ctx, ended.Violations, ended.StartTracked.files())
	if err != nil {
		return stepResult{}, err
	}

	// The checks above read the commits of the agent as it made them. The head that the step records is the head of the commits of the engine.
	if !a.plain {
		if head, err = a.writeCommits(ctx, head, a.startHead); err != nil {
			return stepResult{}, err
		}
	}

	outputs := agentOutputs(ended.Text, ended.Session, ended.Transcript, head, strings.Join(violations, "\n"), agentStopOf(ended.Outcome, a.timeoutAsStop), ended.Spend, rewrote, a.startHead != "" && head != a.startHead, ended.Skills)

	// A run that left a bad output file still cost money, so its outputs stay in the result and the run cap counts them.
	if problem := a.refusedEdits(ended); problem != "" {
		return stepResult{Note: problem, Final: true, Outputs: spendOutputs(ended.Spend)}, nil
	}

	return a.readAll(ctx, outputs, ended)
}

// readAll reads the declared outputs and then the commit message from the output file. The first problem is the Note of the result, and the run still
// costs what it cost.
func (a agentArgs) readAll(ctx context.Context, outputs map[string]any, ended PhaseOutput) (stepResult, error) {
	problem, err := a.problemIn(ctx, outputs, ended.Denials)
	if err != nil {
		return stepResult{}, err
	}

	if problem != "" {
		// The session says which cost the run holds for it, so a correction in a session that reports its total counts that cost once.
		spent := spendOutputs(ended.Spend)
		spent["session"] = cmp.Or(ended.Session, ended.ResumeOf)

		return stepResult{Note: model.Clip(problem, refusalLimit, " … (cut)"), Outputs: spent}, nil
	}

	return stepResult{Outputs: outputs}, nil
}

// problemIn reads the outputs of the step into outputs and returns what is wrong with them: with the file, then with the commit, then by the output_check.
func (a agentArgs) problemIn(ctx context.Context, outputs map[string]any, denials []agent.Denial) (string, error) {
	if problem := a.readOutputs(outputs, denials); problem != "" {
		return problem, nil
	}

	problem, err := a.readCommit(ctx, outputs)
	if err != nil || problem != "" {
		return problem, err
	}

	return a.judged(outputs)
}

// agentStopOf names the stop of a run: the cap that ended it, or timeout for a run that a timeout ended when the step asks for it. It returns "" for any other run.
func agentStopOf(outcome agent.Outcome, timeoutAsStop bool) string {
	if timeoutAsStop && endedByTimeout(outcome) {
		return string(agent.StopTimeout)
	}

	if outcome == agent.OutcomeTurnCap {
		return string(agent.StopTurns)
	}

	if outcome == agent.OutcomeBudgetCap {
		return string(agent.StopBudget)
	}

	if outcome == agent.OutcomeContextCap {
		return string(agent.StopContext)
	}

	return ""
}

// readOutputs reads the output file when the call declares outputs and adds them to outputs. It returns what is wrong with the file, or an empty text.
// A missing file names each call to it that the permission check of the agent CLI refused.
func (a agentArgs) readOutputs(outputs map[string]any, denials []agent.Denial) string {
	// A run that a cap stopped returns its stop with no declared outputs: the workflow guard names the cap, and a missing output file would hide it.
	if len(a.declared) == 0 || outputs["stop"] != "" {
		return ""
	}

	written, problem := writtenObject(a.file, denials)
	if problem != "" {
		return problem
	}

	return a.addDeclared(outputs, written)
}

// addDeclared adds each declared output from the JSON object the agent wrote to outputs. It returns what is wrong with the object, or an empty text.
func (a agentArgs) addDeclared(outputs map[string]any, written map[string]json.RawMessage) string {
	if problem := a.fillLeftOut(written); problem != "" {
		return problem
	}

	for _, declared := range a.declared {
		value, problem := declaredValue(written, declared)
		if problem != "" {
			return problem
		}

		outputs[declared.Name] = value
	}

	return ""
}

// fillLeftOut writes an empty text for each declared output that the agent left out, when the sole output of the call holds a text that is not blank.
// It returns what is wrong with the sole output, or an empty text, so a bad one is named before an output that it would have made optional.
func (a agentArgs) fillLeftOut(written map[string]json.RawMessage) string {
	if a.soleOutput == "" {
		return ""
	}

	value, problem := declaredValue(written, workflow.Output{Name: a.soleOutput})
	if text, isText := value.(string); !isText || strings.TrimSpace(text) == "" {
		return problem
	}

	for _, declared := range a.declared {
		if leftOut(written, declared) {
			written[declared.Name] = json.RawMessage(`""`)
		}
	}

	return ""
}

// leftOut says whether the output file has no value for a declared output. A null is no value for an output of the list form.
func leftOut(written map[string]json.RawMessage, declared workflow.Output) bool {
	raw, found := written[declared.Name]

	return !found || (declared.Schema == nil && string(raw) == "null")
}

// readOutputFile reads the output file of a step. The step can write its folder, so only a regular file of at most maxStreamBytes is read. The second result
// says that the file is of another kind or too large. A file that is missing or that cannot be opened reads as empty.
func readOutputFile(file string) ([]byte, string) {
	raw, err := fstree.ReadRegular(file, maxStreamBytes)

	switch {
	case errors.Is(err, fstree.ErrNotRegular):
		return nil, "the output file " + file + " is not a regular file. Write the JSON object to a regular file at that path, with no link"
	case errors.Is(err, fstree.ErrTooLarge):
		return nil, "the output file " + file + " " + fileLimitText
	}

	return raw, ""
}

// writtenObject reads the JSON object in the output file. The second result says what is wrong with the file. A missing or empty file names the tools whose
// calls to write it the permission check of the agent CLI refused.
func writtenObject(file string, denials []agent.Denial) (map[string]json.RawMessage, string) {
	raw, problem := readOutputFile(file)
	if problem != "" {
		return nil, problem
	}

	if len(raw) == 0 {
		return nil, "the agent wrote no output file at " + file + refusedWrites(file, denials)
	}

	var written map[string]json.RawMessage
	if err := json.Unmarshal(raw, &written); err != nil {
		return nil, fmt.Sprintf("the output file %s is not a JSON object: %v", file, err)
	}

	return written, ""
}

// refusedWrites says which calls on file the permission check of the agent CLI refused, each by what it does to the file, or returns "".
func refusedWrites(file string, denials []agent.Denial) string {
	var calls []string

	for _, denial := range denials {
		if call := refusedCall(file, denial); call != "" {
			calls = append(calls, call)
		}
	}

	if len(calls) == 0 {
		return ""
	}

	slices.Sort(calls)

	return ": the permission check of the agent CLI refused the " + strings.Join(slices.Compact(calls), " and the ")
}

// refusedCall names a refused call by what it does to file: a write, a read, or a command that names it. A call that does not touch file has no name.
func refusedCall(file string, denial agent.Denial) string {
	switch {
	case samePath(denial.Target, file) && denial.Edit:
		return denial.Tool + " call that writes it"
	case samePath(denial.Target, file):
		return denial.Tool + " call that reads it"
	case namesPath(denial.Target, file):
		return denial.Tool + " call whose command names it"
	}

	return ""
}

// commandBounds are the characters on each side of a word of a shell command: a blank, a quote, a backtick, a redirect, an operator or the = of a flag.
const commandBounds = " \t\n'\"`<>;&|()="

// namesPath reports whether a shell command holds path as a whole word, so the command names that file and not a longer path that starts or ends with it.
func namesPath(command, path string) bool {
	for at := strings.Index(command, path); at >= 0; at = nextIndex(command, path, at) {
		end := at + len(path)
		before, after := at == 0 || strings.ContainsRune(commandBounds, rune(command[at-1])), end == len(command) || strings.ContainsRune(commandBounds, rune(command[end]))

		if before && after {
			return true
		}
	}

	return false
}

// nextIndex returns the index of the next path in command after the one at at, or -1.
func nextIndex(command, path string, at int) int {
	next := strings.Index(command[at+1:], path)
	if next < 0 {
		return -1
	}

	return at + 1 + next
}

// refusedEdits says which files of the work folder the agent CLI refused to edit, though the step may edit them and no deny rule covers them, with what the CLI
// wrote on its error stream, or returns "" when it refused none.
func (a agentArgs) refusedEdits(ended PhaseOutput) string {
	files := a.refusedWorkFiles(ended.Denials)
	if len(files) == 0 {
		return ""
	}

	note := fmt.Sprintf("the agent CLI refused the edits of %s, files of the work folder that the step may edit, and no deny rule covers them, "+
		"so the step stopped with no other try", strings.Join(slices.Compact(files), " and "))

	if stderr := strings.TrimSpace(ended.Stderr); stderr != "" {
		note += ". The agent CLI wrote on its error stream: " + stderr
	}

	return note
}

// refusedWorkFiles returns the files of the work folder whose edits the permission check refused and no deny rule covers, sorted, for a step that may
// edit, or none.
func (a agentArgs) refusedWorkFiles(denials []agent.Denial) []string {
	var files []string

	for _, denial := range denials {
		if a.edits && denial.Edit && !denial.Closed && insideFolder(a.dir, denial.Target) {
			files = append(files, denial.Target)
		}
	}

	slices.Sort(files)

	return files
}

// insideFolder says whether path is in the folder dir or below it.
func insideFolder(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)

	return err == nil && filepath.IsLocal(rel)
}

// samePath says whether two paths name the same file. It cleans both and resolves the links of their folders, so the file need not exist.
func samePath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if a == b {
		return true
	}

	folderA, errA := filepath.EvalSymlinks(filepath.Dir(a))
	folderB, errB := filepath.EvalSymlinks(filepath.Dir(b))

	return errA == nil && errB == nil && folderA == folderB && filepath.Base(a) == filepath.Base(b)
}

// declaredValue returns one declared output of the output file. The second result says what is wrong with it. A name that the file lacks is missing.
// A typed output must fit its schema, null included, and keeps its JSON text, so the workflow reads it with its JSON type. An output of the list form is text,
// and a null is missing.
func declaredValue(written map[string]json.RawMessage, declared workflow.Output) (any, string) {
	if leftOut(written, declared) {
		return nil, fmt.Sprintf("the agent did not write the output %q", declared.Name)
	}

	raw := written[declared.Name]

	if declared.Schema != nil {
		if err := declared.Schema.Check(raw); err != nil {
			return nil, fmt.Sprintf("the output %q does not fit its schema: %v", declared.Name, err)
		}

		return raw, ""
	}

	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return nil, fmt.Sprintf("the output %q must be a string. Put a list or an object into the string as JSON text. Where the step asks for an empty text when you have nothing, write an empty text", declared.Name)
	}

	return text, ""
}

// writeStartMark writes the commits that hold an attribution line again, then writes the commit at HEAD of the item folder to the start mark of
// the call. A plain folder has no commit, so it reads and writes nothing and returns an empty head.
func (a agentArgs) writeStartMark(ctx context.Context) (string, error) {
	if a.plain {
		return "", nil
	}

	head, err := folderHead(ctx, a.git)
	if err != nil {
		return "", err
	}

	if head, err = a.writeCommits(ctx, head, head); err != nil {
		return "", err
	}

	if _, err = git(ctx, a.git, updateRef, callStartRef, head); err != nil {
		return "", fmt.Errorf("write the start mark of the item folder: %w", err)
	}

	return head, nil
}

// checkEnd reads the head of the folder, checks the paths the agent changed against the scope and tells whether it rewrote the history.
// A plain folder has no history: the head is empty, nothing is checked, and rewrote is false.
func (a agentArgs) checkEnd(ctx context.Context) (head string, rewrote bool, err error) {
	if a.plain {
		return "", false, nil
	}

	if head, err = folderHead(ctx, a.git); err != nil {
		return "", false, err
	}

	if err = a.scope.check(ctx, a.git, a.start, head, a.committed); err != nil {
		return "", false, err
	}

	rewrote, err = rewroteHistory(ctx, a.git, a.startHead, head)

	return head, rewrote, err
}

// endState reads the folder after a run: its head, whether the run rewrote history, and the violations of the run with one more line
// when a call with edits = False changed the folder. start is the tracked files that differed from HEAD when the agent started.
func (a agentArgs) endState(ctx context.Context, violations []string, start map[string]string) (head string, rewrote bool, all []string, err error) {
	head, rewrote, err = a.checkEnd(ctx)
	if err != nil {
		return "", false, nil, err
	}

	changed, err := a.changedReadOnly(ctx, head, start)
	if err != nil {
		return "", false, nil, err
	}

	if changed {
		violations = append(slices.Clone(violations), "a step with edits = False changed the item folder: a tracked file or the commit moved")
	}

	return head, rewrote, violations, nil
}

// changedReadOnly is true when a call with edits = False left the folder other than it found it: HEAD moved, or the tracked files that differ from HEAD are
// not the files that differed when the agent started (start, by content and mode). A file that differed before the call counts only when the call changed it further.
// A file that the call changed back to HEAD counts too. A call with no start, such as a record made before the engine kept it, is compared with HEAD.
// The permission mode refuses the file tools only, so a shell write passes it. Untracked files do not count: a reviewer may build tables there.
// A change of the index alone, with the content of each file as it was, is not read. A plain folder, and a record made before the render step kept the start head, are not checked.
func (a agentArgs) changedReadOnly(ctx context.Context, head string, start map[string]string) (bool, error) {
	if a.edits || a.plain || a.startHead == "" {
		return false, nil
	}

	if head != a.startHead {
		return true, nil
	}

	now, err := dirtyTracked(ctx, a.git)
	if err != nil {
		return false, fmt.Errorf("read the tracked changes of the item folder: %w", err)
	}

	return !maps.Equal(now, start), nil
}

// rewroteHistory is true when the commit the agent started on is not in the history of the commit it ended on: the agent amended, squashed or reset.
// The ancestor test of git answers with exit code 1 for "not an ancestor"; any other failure is an error.
func rewroteHistory(ctx context.Context, tree proc.Runner, start, head string) (bool, error) {
	if start == "" || start == head {
		return false, nil
	}

	_, err := gitRead(ctx, tree, "merge-base", "--is-ancestor", start, head)

	var exit *gitExit
	if errors.As(err, &exit) && exit.code == 1 {
		return true, nil
	}

	if err != nil {
		return false, fmt.Errorf("compare the start of the agent with HEAD of the item folder: %w", err)
	}

	return false, nil
}

// folderHead returns the commit at HEAD of the item folder.
func folderHead(ctx context.Context, tree proc.Runner) (string, error) {
	out, err := gitRead(ctx, tree, revParse, "HEAD")
	if err != nil {
		return "", fmt.Errorf("read HEAD of the item folder: %w", err)
	}

	return strings.TrimSpace(out), nil
}

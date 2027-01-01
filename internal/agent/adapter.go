// Package agent starts coding-agent CLIs. An Adapter supplies the profile of one CLI and reads its output stream.
package agent

import (
	"context"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/tobocop2/beehest/internal/model"
)

// Profile is the command line and the login variables of one agent CLI. The launch says how the prompt reaches it (Launch.Prompt).
// ModelFlag is the flag that takes a model name. An empty flag means the CLI has no such option.
type Profile struct {
	Binary string
	Args   []string
	// EditArgs follow Args unless the spec sets NoEdits. They let the CLI edit files in the work folder.
	EditArgs []string
	// NoEditArgs are for a CLI that edits files unless an argument tells it not to. The runner adds them after Args when the spec sets NoEdits.
	// A CLI that reads this from its config gets it from the launch (LaunchInput.Edits).
	NoEditArgs []string
	// SubagentsEdit is true for a CLI whose subagent takes its permission to edit from its own config, so a subagent can edit files in a run that may not.
	// The runner refuses a spec with NoEdits and Subagents for such a CLI.
	SubagentsEdit bool
	ConfigVars    []string
	// ConfigHome is the folder under the home folder where the CLI keeps its config when the runner sets no config folder. Empty means the CLI has none.
	ConfigHome string
	// LoginDir is the folder below the config folder that holds the login, for a CLI whose config folder holds other files of the owner too. Empty means the whole config folder.
	// A sandboxed step denies that folder as a credential path.
	LoginDir  string
	TokenVar  string
	ModelFlag string
	// Resume returns the arguments that resume the session with the given id. A nil Resume means the CLI has no such option.
	// ResumeLast is true when those arguments open a subcommand, so the runner puts them after every other argument.
	Resume     func(id string) []string
	ResumeLast bool
	// SessionTotal returns the token total of a session from its transcript file, for a CLI that reports the total of the whole session (Seen.Thread). The run of a
	// resumed session counts its tokens from that total. A nil SessionTotal means the CLI reports the tokens of one run.
	SessionTotal func(transcript string) Tokens
	// Answers counts the answers of the session from since on, from what the CLI writes in the config folder configDir. A run that ends with no cost
	// on its output is priced from this count. A nil Answers means the CLI leaves no count of each answer.
	Answers func(configDir, session string, since time.Time) Answers
	// Configs returns the config files of the user that the CLI of a run can read, from the environment of the engine and the config folder of the runner, and
	// WorkConfigs those of the work folder, each relative to it. The result of a run leaves out of its error output the values of their secret keys.
	Configs     func(env map[string]string, configDir string) []string
	WorkConfigs []string
	// Echo marks where the CLI starts to print its config in its error output. A result keeps nothing from there on. A nil Echo means the CLI prints no config.
	Echo *Echo
	// Holds asks the CLI whether the session with the given id is stored for the login folder configDir and the work folder dir. env is the environment of the
	// engine: the question runs with the same allow-listed environment as a run of the step. A start that follows a lost run resumes the session only when
	// Holds says yes. A nil Holds means the check is that the file at TranscriptPath exists. Every call that Holds makes to the CLI goes through ask, which
	// runs it under the enforcer of the step when the step has one (AskerOf).
	Holds func(ctx context.Context, ask Asker, env map[string]string, configDir, dir, session string) bool
	// TurnsFlag and BudgetFlag are the flags that cap the turns and the dollars of one run. An empty flag means the CLI has no such option.
	// A set turn cap on a profile without TurnsFlag is enforced by the runner, which counts the shell calls of the run (the tool steps) as turns.
	// A set cost cap on a profile without BudgetFlag refuses the run, because the runner learns the cost of a run too late to stop it,
	// unless StreamsCost is true: the CLI then reports the dollars of each step on its output (Seen.Spent), and the runner ends the run with OutcomeBudgetCap
	// when their sum passes the cap. The step in flight is not counted yet, so a run can pass the cap by the cost of one step.
	// A capped run of such a CLI that reports no dollars at all ends as OutcomeBudgetCap when it exits, because the cap was not checked; it never counts as zero.
	TurnsFlag   string
	BudgetFlag  string
	StreamsCost bool
	// Sandbox is true when a run of the CLI with a sandbox can start: the CLI has a sandbox that the adapter maps a SandboxPlan to, or Confine is true.
	// A run with a sandbox on an adapter without it does not start.
	// MinVersion is the oldest version of the CLI that knows every setting of that mapping; an older CLI ignores a setting it does not know.
	Sandbox    bool
	MinVersion string
	// Binds lists the paths below the work folder, relative to it, that the CLI binds into its sandbox on every launch.
	Binds []string
	// Confine is true for a CLI that has no sandbox of its own. For a run with a sandbox the runner starts the whole CLI under Spec.Enforcer, so every
	// process of the CLI, its shell included, has the limits of the plan. A CLI with a sandbox of its own keeps Confine false: the runner does not replace it.
	Confine bool
	// OuterOS is the system, as a GOOS value, on which the sandbox of the CLI does not keep the writes of a run inside the plan, or "" for a CLI that needs no
	// outer layer. When the spec of a run with a sandbox of such a CLI names an enforcer, the runner starts the whole CLI under it with the write paths of the
	// plan and the config folder of the runner, and the sandbox of the CLI still runs inside.
	OuterOS string
	// Shell is the shell that the CLI starts every command with, or "" for a CLI that takes the SHELL of the owner.
	Shell string
	// Seed lists the files of the login folder, by path inside it, that a confined run copies when the runner holds them. The shared login folder is read only to a confined run. The runner makes a folder
	// for the run (loginFolder), copies each file of Seed that exists into it, and gives that folder to the CLI as its config folder, so the CLI keeps its session state there.
	// A file the runner does not hold is skipped; a file that exists and cannot be read ends the start.
	Seed []string
	// SupportedFrom and SupportedBefore bound the versions of the CLI that the adapter has a recording of: a run on an older version, on SupportedBefore or on a
	// later one does not start, whatever the spec sets, and neither does a run whose version cannot be read. Both are full versions such as "1.19.5", or both are
	// empty and the profile sets no range.
	SupportedFrom   string
	SupportedBefore string
	// Windows are the usage windows that ReadUsage reports, from the shortest to the longest, each with the default cap of a pool. A reading holds these windows only, in this order.
	// A profile of a CLI that cannot report usage has none. Two agents that declare one name declare one default.
	Windows []model.WindowSpec
	// Server is the server of its own that a CLI of the version Server.From() or later runs each step through, or nil. The runner picks a free loopback port, starts the
	// server on it under the enforcer of the step, adds the arguments of Attach after Args and before the model, and stops the server after the run. A
	// confined run first learns the provider host of its model from the server (Server.Models). A profile with a Server sets the supported range, so the version is always read.
	Server Server
	// Provider is how a confined run (Confine) of a version that runs with no Server learns the provider of its model, or nil for a CLI that cannot say. The
	// runner opens the port of a provider on a loopback address to the run, and no other port of the machine.
	Provider *ProviderQuery
	// ModelServer returns the arguments and the variables that make the CLI call the model server at base in place of its hosted service. keyVar is the
	// variable that holds the key of the server, and key is its value; both are empty for a server that takes no key. The key goes into a variable only,
	// never into an argument. A nil ModelServer means that the CLI takes no address from beehest, and a runner of it takes no base_url.
	ModelServer func(base, keyVar, key string) (args []string, env map[string]string)
	// ServerNeedsSandbox is true for a CLI that calls the model server of a runner only with a login method that beehest can set in a sandbox alone.
	ServerNeedsSandbox bool
	// SkillLine returns the line that makes the CLI load the skill of the given name before the first turn of the model, when it is the first line of the prompt.
	// A nil SkillLine means the CLI has no such line, so a step with the skill keyword does not start on it.
	SkillLine func(name string) string
	// DefaultTimeout is the total limit of a run whose spec sets no Timeout and no IdleTimeout. Zero means no limit.
	DefaultTimeout time.Duration
	// Input is how the CLI takes messages on its standard input while it runs. A nil Input means that it takes none: a message then goes into the prompt of a later run.
	Input *Input
}

// CapsCost says whether beehest can cap the dollars of one run of the CLI: the CLI has an option for it, or it reports the dollars of each step.
func (p Profile) CapsCost() bool {
	return p.BudgetFlag != "" || p.StreamsCost
}

// LoginVars returns the variables that hold a login of the CLI: its token, and the password of its server.
func (p Profile) LoginVars() []string {
	var names []string

	if p.TokenVar != "" {
		names = append(names, p.TokenVar)
	}

	if p.Server != nil {
		names = append(names, p.Server.Password())
	}

	return names
}

// MovedCall is the limit of a resume that keeps the finished steps and runs a changed workflow file.
const MovedCall = "But an agent call whose line or column moved runs again and costs again"

// StepCapResume ends StepCapAdvice. It is the one command after the refusal, with <item> for the id of the item.
const StepCapResume = "Then run beehest resume <item> --on-this-file. The finished steps stay. " + MovedCall

// StepCapAdvice says how to go on after the refusal of a step cap.
const StepCapAdvice = "Set agents.max_budget_usd to 0. If the agent() call sets max_budget_usd, also remove it. " + StepCapResume

// NoUsage returns the reading of an agent that cannot report usage. The pool picks such a runner only when no runner of the config reports usage.
func NoUsage(name model.Agent) model.Reading {
	return model.Unknown("the " + string(name) + " agent cannot report usage")
}

// Stop names the cap that ended a run.
type Stop string

// The caps that end a run.
const (
	StopTurns  Stop = "turns"
	StopBudget Stop = "budget"
	// StopContext is the stop of a run that the runner ended at the context limit of the step. The CLI never reports it.
	StopContext Stop = "context"
	// StopTimeout is the stop of a run that a timeout ended, for a step that asks for it with timeout_as_stop. The CLI never reports it.
	StopTimeout Stop = "timeout"
)

// LimitKind names the provider limit that refused more work.
type LimitKind string

// The provider limits that stop a run.
const (
	// LimitRate is a usage window of the plan, such as five hours or seven days.
	LimitRate LimitKind = "rate"
	// LimitSpend is a cap on the dollars that the account spends past its plan.
	LimitSpend LimitKind = "spend"
	// LimitOverload is a provider that is too busy to serve the request. It has no reset time, and a short wait cures it.
	LimitOverload LimitKind = "overload"
	// LimitProvider is a limit that a model provider sets on the key or the account that the CLI calls it with. Only some providers give its reset time.
	LimitProvider LimitKind = "provider"
)

// Limit is a provider limit that refused more work. Window is the name that the CLI gives the limit, such as five_hour, or empty when it names none.
// ResetsAt is the time when the provider takes work again, or the zero time when the line gives none.
// Said is what the provider wrote about the limit, or empty. It is foreign text: ProviderText cleans it, and Words quotes it.
// The JSON form is the form that the engine records.
type Limit struct {
	Kind     LimitKind `json:"kind"`
	Window   string    `json:"window,omitempty"`
	ResetsAt time.Time `json:"resets_at,omitzero"`
	Said     string    `json:"said,omitempty"`
}

// BacksOff reports whether a run that the limit stopped waits a backoff: no reset time is known, and a short wait can cure the limit.
func (l Limit) BacksOff() bool {
	return l.Kind == LimitOverload || l.Kind == LimitProvider && l.ResetsAt.IsZero()
}

// Words ends a message on the limit and quotes the provider after it, or is empty when the provider said nothing.
func (l Limit) Words() string {
	if l.Said == "" {
		return ""
	}

	return ". The provider said " + strconv.Quote(l.Said)
}

// ForeignText puts a text that beehest did not write on one line. It removes the login of each address, and each character that does not print, because a terminal
// code can start a new line too. Each function of hide removes secrets, and it gets the text that a reader sees. A nil function removes nothing.
func ForeignText(text string, hide ...func(string) string) string {
	shown := strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) || unicode.IsSpace(r) {
			return r
		}

		return -1
	}, text)

	for _, remove := range hide {
		if remove != nil {
			shown = remove(shown)
		}
	}

	return model.OneLine(addressLogin.ReplaceAllString(shown, "$1"+redacted+"@"))
}

// ProviderText is the ForeignText of a provider, cut at providerTextLimit characters. Remove the secrets of the run first: a cut secret no longer matches.
func ProviderText(text string) string {
	return model.Clip(ForeignText(text), providerTextLimit, "…")
}

// Name names the limit for a message, such as "rate limit five_hour", "rate limit" when the CLI names no window, or "overload".
func (l Limit) Name() string {
	if l.Kind == LimitOverload {
		return string(l.Kind)
	}

	return strings.TrimSpace(string(l.Kind) + " limit " + l.Window)
}

// PromptMode is the way that the prompt reaches the CLI.
type PromptMode int

// The ways that the prompt reaches the CLI. The zero value is PromptStdin.
const (
	// PromptStdin sends the prompt on standard input.
	PromptStdin PromptMode = iota
	// PromptArgument puts the prompt in one argument, the last one. The prompt shows in the process list of the machine, and the argument limit of the system bounds it.
	PromptArgument
	// PromptFile writes the prompt to a file in the run folder and puts the path of the file in the last argument.
	PromptFile
)

// Launch is what an adapter adds to the start of one run, beyond the arguments of its profile.
// Prompt says how the prompt reaches the CLI. For PromptArgument and PromptFile the runner appends one argument after every other argument, so a flag that
// names the prompt goes last in Args. The file of PromptFile is beehest-prompt.txt in the run folder, has mode 0600 and is removed with the folder when the run ends. A launch file of that name is replaced.
// Prefix is a list of words that the runner puts before the CLI on the command line, such as a wrapper that sets up an environment. The first word is looked
// up on PATH, and the runner does not look up the CLI itself: the program of the prefix finds it by name. Each word is one argument and no shell reads the line.
// The probe of the version of the CLI runs the prefix, then the CLI, then --version.
// Args are appended to the command line. Env is added to the environment after the allow-list; it never replaces a login variable or the token.
// Files maps a path inside the run folder to its content. The runner writes them before the CLI starts, with mode 0600 in a folder of mode 0700.
// A path must be local: no absolute path and no "..". The runner removes the folder when the run ends.
// Copies maps a local path inside the run folder to a folder that the runner copies there, with its files, before the CLI starts.
// LoginCopies does the same for the login folder of a confined run (SandboxPlan.LoginFolder), for a CLI that reads a folder from there only. The launch of a run with no sandbox leaves it empty.
// LoginFiles is Files for the login folder of a confined run.
// PromptEnd is text that the runner puts after the prompt of the step, such as an instruction that only this CLI needs. The recorded prompt does not hold it.
// AnswerFile is the output file that the last line of the answer fills, for a CLI that cannot write it, or "" (WithAnswer).
// Refusal, when set, says why the CLI cannot start with what the step asks. The runner starts nothing and puts it in the note of the result.
type Launch struct {
	Args        []string
	Env         map[string]string
	Files       map[string]string
	Copies      map[string]string
	LoginCopies map[string]string
	LoginFiles  map[string]string
	Prompt      PromptMode
	PromptEnd   string
	AnswerFile  string
	Prefix      []string
	Refusal     string
}

// LaunchInput is what one step asks of the launch of its CLI.
// RunDir is the folder of the run: a path in Launch.Files is relative to it, and the arguments or the variables of the launch can name a file in it.
// Dir is the work folder of the run (Spec.Dir), and ConfigDir the config folder that the CLI reads (Spec.ConfigFolder).
// Write lists the files that the file tools of the run may read and write, each by its exact path (Spec.Write): the launch opens each one, and in a sandbox to the shell too.
// OpenCode has no write tool in a run that may not edit, so there the shell writes the file, and the launch says so in PromptEnd.
// Skills lists the folder of each skill that the run loads (Spec.Skills): the launch copies each one into the run folder and loads it, if the CLI has a way to load it.
// Edits is true for a run that may edit the files of the work folder with the file tools. The runner sets it from Spec.NoEdits.
// Subagents is true for a run that may start subagents (Spec.Subagents). For any other run the launch takes the subagent tools of the CLI away, or refuses.
type LaunchInput struct {
	RunDir    string
	Dir       string
	ConfigDir string
	Write     []string
	Skills    []string
	Edits     bool
	Subagents bool
	// ModelServer is true for a runner that names a model server.
	ModelServer bool
}

// Tokens counts the tokens of a run. Input holds every input token, the cached ones included; Output holds every output token, the reasoning ones included.
// CachedInput and Reasoning say how much of Input and Output they are.
type Tokens struct {
	Input       int64 `json:"input_tokens,omitempty"`
	CachedInput int64 `json:"cached_input_tokens,omitempty"`
	Output      int64 `json:"output_tokens,omitempty"`
	Reasoning   int64 `json:"reasoning_tokens,omitempty"`
}

// Add returns the sum of two counts.
func (t Tokens) Add(o Tokens) Tokens {
	return Tokens{t.Input + o.Input, t.CachedInput + o.CachedInput, t.Output + o.Output, t.Reasoning + o.Reasoning}
}

// Less returns the count less o, with each field at least 0.
func (t Tokens) Less(o Tokens) Tokens {
	return Tokens{max(t.Input-o.Input, 0), max(t.CachedInput-o.CachedInput, 0), max(t.Output-o.Output, 0), max(t.Reasoning-o.Reasoning, 0)}
}

// Call is one shell call: the id that the CLI gave the call, and its command. The id is empty when the line has none.
type Call struct {
	ID   string
	Text string
}

// Denial is one tool call that the permission check of the CLI refused, by a rule or by the permission mode: the name of the tool and its target, the file path of a file tool or the
// command of a shell call. Edit is true for a call of a file tool that writes its target. Closed is true for an Edit whose target a deny rule of the
// sandbox covers, so the refusal is that rule at work.
type Denial struct {
	Tool   string `json:"tool"`
	Target string `json:"target"`
	Edit   bool   `json:"edit,omitempty"`
	Closed bool   `json:"closed,omitempty"`
}

// Seen is what one output line holds.
// Denials lists the tool calls that the CLI reports on its result line as refused by its permission check, or nil when the line reports none.
// Refused lists the ids of calls that the CLI refused before they ran, so those calls never ran.
// Skills lists the skill calls of the line with their ids. Succeeded lists the ids of the calls whose result the line reports with no error; a skill
// counts as loaded only when its call id is in the Succeeded of a later line.
// Result is true for the line that ends a run. Invalid is true for a line that the adapter cannot read; an empty line is not invalid.
// Stop is the cap that the CLI reports on its result line: StopTurns, StopBudget, or empty when the line reports no cap.
// Failed is the error subtype of a result line that reports an error and no cap, or empty when the line reports none.
// Cost is the total cost in dollars that the CLI reports on its result line, or 0 when the line reports none.
// Turn is the part of Cost that the turn which the line closes cost, and TurnPriced is true when the line reports it, even when it is 0. The Cost of a CLI that
// resumes a session can hold the earlier runs of the session too. A caller takes the recorded cost of those runs away only when each line with a Cost has TurnPriced true.
// Spent is the dollars that the line reports for the part of the run that it closes, or 0 when it reports none; the runner adds the Spent of all lines
// (Result.Streamed), and it is the only reader of Spent. A value that is not above 0 adds nothing. A line past the length limit of the runner is dropped
// before any reader sees it, so its dollars are lost.
// Priced is true when the line carries a cost field, even when the cost is 0, so a free run (a local model) differs from a CLI that reports no cost at all.
// A line with Spent above 0 counts as priced without it. A capped run of a profile with StreamsCost ends as a budget cap only when no line was priced.
// A CLI that reports a run total in Cost does not also set Spent for the same dollars.
// Usage is the tokens that the line reports for the part of the run that it closes, or zero when it reports none; the caller adds the Usage of all lines, except that
// a line with Total set replaces the sum, as the last Cost of a run replaces the earlier ones.
// Total is true when Usage is the total of the run so far, so the caller keeps it in place of the tokens that earlier lines gave.
// Thread is true when Usage is the total of the whole session, so the run counts as Usage less the session total that the transcript file held when the run started.
// Counted is true when the line carries a token count, even a count of 0, so a CLI that reports 0 tokens differs from a CLI that reports none.
// Limit is the provider limit that the line reports as the reason the CLI refused more work, or nil when it reports none. A line that only warns that
// a limit is near reports none.
// Denied is the reason why the provider refused more work in a way that no wait cures, such as usage credits that the account does not have or a pause of
// the organization, or empty when the line reports none. A line with Denied reports no Limit.
// Context is the tokens in the context window after the turn that the line closes: the input tokens plus the cache read and cache creation tokens of that turn.
// It is 0 when the line reports none, and for a CLI that cannot report it; the context limit of a step then never fires. A line of a sub-agent reports none.
// Said is the message texts and the tool calls of an assistant line, for the stream that a reader follows. A tool call reads "<tool>: <target>".
// Told lists the ids of the messages from the standard input (Input) that the line says are in the session.
// Behind is the shell command that the line says went to the background and still runs, or nil.
// Begins is true when the line starts a model call, so a turn that ended before it is not the last one.
type Seen struct {
	// Model is the model that the CLI names at the start of the run, or "" for any other line.
	Model      string
	Cost       float64
	Turn       float64
	TurnPriced bool
	Spent      float64
	Usage      Tokens
	Counted    bool
	Total      bool
	Thread     bool
	Context    int64
	Stop       Stop
	Failed     string
	Shell      []Call
	Skills     []Call
	Succeeded  []string
	Refused    []string
	Denials    []Denial
	Result     bool
	Invalid    bool
	Priced     bool
	// ReportsOnInterrupt is true for a line that says the CLI writes the cost of the whole run when it gets SIGINT.
	ReportsOnInterrupt bool
	Limit              *Limit
	Denied             string
	Said               []Said
	Told               []string
	Behind             *Behind
	Begins             bool
}

// Behind is a shell command in the background: the id that the CLI gave it, and the time at which it went there.
type Behind struct {
	ID string
	At time.Time
}

// Said is one thing the agent said on an output line: the text of a message, or a tool call with its target. A line lists them in the order of the message.
type Said struct {
	Call bool
	Text string
}

// Adapter is one agent CLI. The runner calls Profile and then Plain or Sandbox before it starts a run.
// Call order for one run: Profile, then Plain or Sandbox, before the CLI starts, then Line and Calls for each output line while it runs, then TranscriptPath after it ends.
// Line and Calls never see a line of an earlier run, and TranscriptPath needs the session id that Line returned. A start that follows a lost run also
// calls TranscriptPath before the CLI starts, with the session that Line returned in the lost run.
// ReadUsage runs outside a run, when the pool or the doctor asks for the usage of one runner of this agent.
type Adapter interface {
	// Profile returns the command line and the login variables of the CLI.
	Profile() Profile
	// ReadUsage returns the usage of one runner of this agent, or a reading that says the agent cannot report it.
	ReadUsage(ctx context.Context, runner model.Runner) model.Reading
	// Plain returns the launch of a run with no sandbox.
	// The launch adds nothing for a file or a skill when in lists none. It can still carry the settings that keep the commits of the run free of an attribution trailer.
	Plain(in LaunchInput) Launch
	// Sandbox returns the launch that confines the shell of one run to the plan, and nothing else the CLI reads can widen it: no settings file and no MCP server.
	// Only a profile with Sandbox true is asked. in is the same as for Plain.
	Sandbox(plan SandboxPlan, in LaunchInput) Launch
	// Line reads one line of the output of the CLI. It returns the session id and the message text that the line holds, or empty strings.
	Line(line string) (session, text string)
	// Calls reads one line of the output of the CLI and returns what it holds. More than one reader asks for the same line (the runner for the turn cap and
	// the dollars, the caller for the calls), so a call that keeps state for a line must not change what a later reader gets for it in any field but
	// Seen.Spent. The runner reads Seen.Spent once for each line; no other reader does, so a dedupe of the dollars by message id is allowed.
	Calls(line string) Seen
	// TranscriptPath returns where the CLI keeps the transcript of a session that ran in dir with the login folder configDir. Before a start that follows
	// a lost run, the agents resume the session of that run only when the file exists (or when Holds says yes), and they do not read it. A CLI that keeps
	// no file for one session (it keeps every session in one database) sets Holds and returns a distinct path inside configDir that no file holds.
	// A CLI that keeps one file for each session in a folder by date looks the file up by session id, and returns that placeholder path when none exists.
	TranscriptPath(configDir, dir, session string) string
}

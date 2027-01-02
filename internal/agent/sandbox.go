package agent

import (
	"cmp"
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"golang.org/x/mod/semver"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/sandbox"
)

// SandboxPlan is what an adapter needs to confine the shell of one run. Every path is absolute, except that an adapter may write the home folder as "~/".
// Work is the work folder, GitDirs the shared git directories that a linked work tree needs, and Read the extra paths the shell may read.
// Deny lists the credential paths: the adapter denies them for read and write, and for the file tools. Network lists the domains the shell may reach.
// DenyPatterns lists absolute glob patterns that the adapter denies in the same way, so that the CLI matches them when a file is used and
// a file that does not exist yet is covered too. DenyPatternsExcept lists whole file names, in any case: an enforcer that cannot close a single file need not
// count a regular file with one of these names as a match of DenyPatterns, and an enforcer may keep every match closed. DenyWrite lists absolute paths that stay readable but that the adapter denies for write, in the
// sandbox and in the file tools. DenyWritePatterns lists absolute glob patterns that stay readable and that the adapter denies for write in the same
// way as DenyWrite, so that the CLI matches them when a file is used and a path that does not exist yet is covered too.
// ReadDirs lists the folders outside the work folder that the run may read, as working directories that the adapter passes to the CLI. An allow rule does not open a path to the file tools when
// the CLI blocks reads outside the working directories, so each folder here holds only the files that the run may read.
// ReadFolders lists each folder of Read that the project names, by the path that the project lists, by each link that it leads through and by its real path. A CLI that blocks reads outside its
// working directories takes each one as a working directory, and denies it for write.
// Identity is the git identity of the engine at the work folder, which the commits of the shell carry.
// Temp is the short temporary folder of the run, which the runner makes before the launch and removes after it.
// ModuleCache is the Go module cache that the engine filled for the project, which the run reads with no network and never writes, or "" for none.
// Developer is the developer folder of Xcode or the Command Line Tools, which the git of Apple in /usr/bin needs, or "" for none. Only a run that the runner confines reads the field.
type SandboxPlan struct {
	Temp               string
	Work               string
	ModuleCache        string
	Developer          string
	GitDirs            []string
	Read               []string
	ReadDirs           []string
	ReadFolders        []string
	Deny               []string
	DenyPatterns       []string
	DenyPatternsExcept []string
	DenyWrite          []string
	DenyWritePatterns  []string
	Network            []string
	Identity           GitIdentity
}

// Opened returns the paths that the plan opens to the shell inside the closed home folder: the work folder, the shared git folders and the read paths.
// Every sandbox of a run starts from this list, the one that the runner makes and the one that a CLI makes itself.
func (p SandboxPlan) Opened() []string {
	return slices.Concat([]string{p.Work}, p.GitDirs, p.Read)
}

// LoginFolder returns the login folder of a confined run: a folder in the temporary folder of the plan, where the runner copies the login files of the profile.
func (p SandboxPlan) LoginFolder() string {
	return filepath.Join(p.Temp, "login")
}

// GoEnv returns the Go variables that make the go command read the module cache with no network, or none for a plan with no cache.
// GOFLAGS is empty, so a -mod of the owner does not reach the shell.
func (p SandboxPlan) GoEnv() map[string]string {
	if p.ModuleCache == "" {
		return nil
	}

	return map[string]string{"GOMODCACHE": p.ModuleCache, "GOPROXY": "off", "GOTOOLCHAIN": "local", "GOFLAGS": ""}
}

// ConfinedGoEnv returns GoEnv with the build cache in the temporary folder of the plan, for a CLI that the runner confines: its shell keeps the home folder
// of the owner, where the go command cannot write its build cache.
func (p SandboxPlan) ConfinedGoEnv() map[string]string {
	env := p.GoEnv()
	if env != nil {
		env["GOCACHE"] = filepath.Join(p.Temp, "go-build")
	}

	return env
}

// GitIdentity is the user.name and the user.email of a git commit.
type GitIdentity struct {
	Name  string
	Email string
	// Err says that git could not read one of the two. An unset value is empty with no error.
	Err error
}

// CloneIdentityNote says in words how to drop a name or an email that the config file of a clone holds, or returns "" for no file.
// Git reads that file after the global one, so its value goes first, also an empty one.
func CloneIdentityNote(file string) string {
	if file == "" {
		return ""
	}

	return fmt.Sprintf(" A name or an email in the config file of the clone goes before the global one, also when it is empty. If the file %s holds one, remove it there with a text editor.", file)
}

// versionOf reads the version that the CLI prints for --version.
type versionOf func(ctx context.Context, command, env []string) (string, error)

var versionNumber = regexp.MustCompile(`(\d+)\.(\d+)\.(\d+)`)

// sandboxProblem says why a run with a sandbox cannot start, or returns "" when it can. It does not start the CLI.
func sandboxProblem(spec Spec, p Profile, goos string) string {
	if spec.Sandbox == nil {
		return ""
	}

	switch {
	case !p.Sandbox:
		return p.Binary + " has no sandbox, so a step with the sandbox on does not start. Set sandbox = \"off\" in the project, or use a Claude runner for the step."
	case goos == "windows":
		return p.Binary + " runs commands with no sandbox on Windows, so a step with the sandbox on does not start. Set sandbox = \"off\" in the project to run it with no sandbox."
	case p.Confine && spec.Enforcer == nil:
		return p.Binary + " has no sandbox of its own, and the step names no enforcer to run it under, so the step does not start. Set sandbox = \"off\" in the project to run it with no sandbox."
	}

	return ""
}

// SandboxRefusal says why a run does not start for the sandbox of the spec, or for the sandbox that it lacks, or returns "" when neither stops it.
// It reads only the sandbox, the enforcer and the runner of the spec. It does not start the CLI, so it does not judge the version of the CLI.
// The dry run of a workflow asks it. A run asks the two checks that it joins, each at its own place.
func SandboxRefusal(spec Spec, p Profile, goos string) string {
	return cmp.Or(sandboxProblem(spec, p, goos), serverSandboxProblem(spec, p))
}

// versionNeed is one reason to read the version of the CLI: the oldest version that the reason needs, what stops when the version is not enough, and how
// the step author turns the reason off.
type versionNeed struct{ least, subject, stop, off string }

// versionNeeds lists what the spec needs from the version of the CLI. A sandbox of the CLI needs MinVersion. A CLI that the runner confines has no sandbox settings to know.
func versionNeeds(spec Spec, p Profile) []versionNeed {
	var needs []versionNeed

	if spec.Sandbox != nil && !p.Confine {
		needs = append(needs, versionNeed{p.MinVersion, "the sandbox", "the sandbox is not started", `set sandbox = "off" in the project to run it with no sandbox`})
	}

	return needs
}

// rangeText names the versions of the CLI that the adapter supports, such as "1.19.5 up to but not including 2.0.0".
func rangeText(p Profile) string {
	return p.SupportedFrom + " up to but not including " + p.SupportedBefore
}

// versionProblem runs the CLI with --version and says why the run cannot start, or returns "" when the version is in the supported range of the profile and
// new enough for the sandbox. A CLI that ignores a sandbox setting it does not know runs with no sandbox and exits with code 0, and a
// CLI of a line that the adapter has no recording of can print a shape that the adapter reads wrong, so an old, new or unreadable version stops the run.
// It also returns what the CLI printed, which is "" when the version was not read.
func versionProblem(ctx context.Context, spec Spec, p Profile, command, env []string, version versionOf) (string, string) {
	needs := versionNeeds(spec, p)
	ranged := p.SupportedFrom != ""

	if len(needs) == 0 && !ranged {
		return "", ""
	}

	out, err := version(ctx, command, env)
	if err != nil {
		return unreadable(p, err, needs, ranged), ""
	}

	problems := []string{rangeProblem(p, out)}

	for _, need := range needs {
		problems = append(problems, versionText(p, out, need))
	}

	return cmp.Or(problems...), out
}

// VersionReaches says whether the version that out holds is at or above from, and whether out holds a version at all.
func VersionReaches(out, from string) (reaches, readable bool) {
	found := versionNumber.FindStringSubmatch(out)
	if found == nil {
		return false, false
	}

	return semver.Compare(semverOf(found), "v"+from) >= 0, true
}

// unreadable says why a run does not start when the version of the CLI cannot be read.
func unreadable(p Profile, err error, needs []versionNeed, ranged bool) string {
	if ranged {
		return fmt.Sprintf("cannot read the version of %s (%v), so the step is not started. Install a version in the range that beehest supports: %s.", p.Binary, err, rangeText(p))
	}

	return fmt.Sprintf("cannot read the version of %s (%v), so %s. To go on, %s.", p.Binary, err, needs[0].stop, needs[0].off)
}

// rangeProblem says why the version that the CLI printed is outside the supported range of the profile, or returns "" when it is inside.
func rangeProblem(p Profile, out string) string {
	if p.SupportedFrom == "" {
		return ""
	}

	found := versionNumber.FindStringSubmatch(out)
	if found == nil {
		return fmt.Sprintf("the version of %s is not readable from %q, so the step is not started. Install a version in the range that beehest supports: %s.", p.Binary, out, rangeText(p))
	}

	got := semverOf(found)

	if semver.Compare(got, "v"+p.SupportedFrom) < 0 || semver.Compare(got, "v"+p.SupportedBefore) >= 0 {
		return fmt.Sprintf("%s is at version %s.%s.%s, which beehest does not support. It supports %s, so the step is not started. Install a version in that range.",
			p.Binary, found[1], found[2], found[3], rangeText(p))
	}

	return ""
}

// versionText says why the version that the CLI printed is not enough for the need, or returns "" when it is enough.
func versionText(p Profile, out string, need versionNeed) string {
	found := versionNumber.FindStringSubmatch(out)
	if found == nil {
		return fmt.Sprintf("the version of %s is not readable from %q, so %s. Update it to %s or later.", p.Binary, out, need.stop, need.least)
	}

	least := versionNumber.FindStringSubmatch(need.least)
	if least == nil {
		return fmt.Sprintf("the profile of %s names the minimum version %q, which is not a version number, so %s.", p.Binary, need.least, need.stop)
	}

	if semver.Compare(semverOf(found), semverOf(least)) < 0 {
		return fmt.Sprintf("%s is at version %s.%s.%s and %s needs %s or later, so %s. Update it, or %s.", p.Binary, found[1], found[2], found[3], need.subject, need.least, need.stop, need.off)
	}

	return ""
}

// semverOf writes the three numbers of a match as a semantic version. The leading zeros go, because semver refuses a number with one.
func semverOf(found []string) string {
	var numbers []string
	for _, digits := range found[1:] {
		numbers = append(numbers, cmp.Or(strings.TrimLeft(digits, "0"), "0"))
	}

	return "v" + strings.Join(numbers, ".")
}

// runVersion starts the command with --version in the environment of the run and returns what it prints. The first word of the command is the program.
func runVersion(ctx context.Context, command, env []string) (string, error) {
	result := proc.ExecRunner{Binary: command[0], Only: env}.Run(ctx, append(slices.Clone(command[1:]), "--version"))
	if result.ExitCode != 0 {
		return "", fmt.Errorf("%s --version exited with code %d: %s", strings.Join(command, " "), result.ExitCode, strings.TrimSpace(result.Stderr))
	}

	return result.Stdout, nil
}

// versionReader returns the reader that the runner sets, or when it sets none, the reader that runs the CLI under the enforcer of the step when the run has one, else as it is.
// The enforcer of the step is the one that confinedBy picks, so no CLI runs for the version outside the confinement that its step has.
func versionReader(set versionOf, spec Spec, p Profile, program, runDir string) versionOf {
	if set != nil {
		return set
	}

	c, confined := confinedBy(spec, p, program, runDir)
	if !confined {
		return runVersion
	}

	c.plan = versionPlan(c.plan, spec.Sandbox.Temp, runDir)

	return func(ctx context.Context, command, env []string) (string, error) {
		return confinedVersion(ctx, c, spec.Dir, command, env)
	}
}

// versionPlan returns the plan of the read of the version: the read paths and the deny list of the plan of the step, and the closed plan of closedPlan with the
// temporary folder and the run folder as the only write paths beside the system ones. The read of the version needs no more.
func versionPlan(plan sandbox.Plan, temp, runDir string) sandbox.Plan {
	return closedPlan(plan, temp, runDir)
}

// closedPlan returns the plan with no network, also under an enforcer that leaves the network open for a plan with none, and with the system write paths and write
// as the only write paths. The read paths and the deny list stay as they are.
func closedPlan(plan sandbox.Plan, write ...string) sandbox.Plan {
	plan.Network, plan.Domains, plan.CloseNetwork = false, nil, true
	plan.Write = slices.Concat(sandbox.SystemWrite(), write)

	return plan
}

// confinedVersion starts the command with --version in dir under the confinement c and returns what it prints. The login folder of the run is the one of the step, so a file
// that the CLI writes there for --version stays for the step.
func confinedVersion(ctx context.Context, c confinement, dir string, command, env []string) (string, error) {
	stdout, stderr, err := runConfined(ctx, c, dir, append(slices.Clone(command), "--version"), env)
	if err != nil {
		return "", fmt.Errorf("%s --version: %w: %s", strings.Join(command, " "), err, cmp.Or(strings.TrimSpace(stderr), "nothing on stderr"))
	}

	return stdout, nil
}

// runConfined starts argv in dir under the confinement c, waits for it, and returns what it printed. The error is not nil when the command could not start
// or did not exit with code 0, or printed more on stdout than model.OutputLimit. Each stream holds at most that. Nothing that the command started outlives the call.
func runConfined(ctx context.Context, c confinement, dir string, argv, env []string) (string, string, error) {
	return runStarted(ctx, c.start, dir, argv, env)
}

// runStarted is runConfined for a command that start starts.
func runStarted(ctx context.Context, start starter, dir string, argv, env []string) (string, string, error) {
	cmd := proc.GroupCommand(ctx, argv[0], argv[1:], dir)
	cmd.Env = env

	out, errs := proc.NewTail(model.OutputLimit), proc.NewTail(model.OutputLimit)

	child, stop, err := start(ctx, cmd, out, errs)
	if err == nil {
		err = child.Wait()
	}

	killLeftovers(ctx, child)
	stop()

	if err == nil && out.Cut() {
		err = errOutputTooLong
	}

	return out.Text(), errs.Text(), err
}

// errOutputTooLong is the error of a confined command whose output beehest does not hold whole.
var errOutputTooLong = fmt.Errorf("printed more than %d MiB", model.OutputLimit/model.MiB)

// hostOS is the operating system of this process.
func hostOS() string { return runtime.GOOS }

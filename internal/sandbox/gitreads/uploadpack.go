// Package gitreads builds the read set of the copy of a head: the upload-pack helper, the developer folder of Apple and the libraries of git.
package gitreads

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
	"github.com/tobocop2/beehest/internal/sandbox"
	"github.com/tobocop2/beehest/internal/sandbox/enforcers"
)

// UploadPackArg is the first argument that makes beehest run git upload-pack under a sandbox enforcer, for the copy of a head into the push repository.
const UploadPackArg = "--beehest-upload-pack"

// uploadPackWords is the number of words of a helper call: beehest, UploadPackArg, the enforcer, the folder that upload-pack may read, and the path
// that git appends.
const uploadPackWords = 5

// uploadPackFailed is the exit code of the helper when upload-pack could not start under the enforcer. Upload-pack then ran no code.
const uploadPackFailed = 125

// noSystemConfig makes git read no system config file, which lies outside the read set of the copy.
const noSystemConfig = "GIT_CONFIG_NOSYSTEM=1"

// ChooseEnforcer returns the enforcer that the sandbox_enforcer value name asks for, or an error that wraps sandbox.ErrUnavailable and says why none runs.
func ChooseEnforcer(name string) (sandbox.Enforcer, error) { //nolint:ireturn // the table holds each enforcer by the interface
	return chooseFrom(enforcers.Table(), enforcers.Order(), name)
}

// chooseFrom is ChooseEnforcer for the table and the order that the caller gives.
func chooseFrom(table map[string]sandbox.Enforcer, order []string, name string) (sandbox.Enforcer, error) { //nolint:ireturn // the table holds each enforcer by the interface
	key, err := sandbox.Choose(table, order, name)
	if err != nil {
		return nil, err
	}

	return table[key], nil
}

// GitProgram is the git that upload-pack runs as: the program with its links resolved, and each path that it reads to start and to run pack-objects.
// Shared lists the folders that only other commands of git read: its templates and its system config.
type GitProgram struct {
	Binary string
	Reads  []string
	Shared []string
}

// findGit returns the git behind the one that the search path paths finds, with the program, its exec path and the libraries that it loads as the paths it reads. Any
// of them that cannot be found is an error, so the copy never runs with a read set that is unknown.
func findGit(ctx context.Context, paths string) (GitProgram, error) {
	binary, err := lookGit(paths)
	if err != nil {
		return GitProgram{}, fmt.Errorf("find git: %w", err)
	}

	execPath, err := gitExecPath(ctx, binary, paths)
	if err != nil {
		return GitProgram{}, fmt.Errorf("find the exec path of %s: %w", binary, err)
	}

	binary = behind(binary, execPath)

	libraries, err := gitLibraries(ctx, binary)
	if err != nil {
		return GitProgram{}, fmt.Errorf("find the libraries of %s: %w", binary, err)
	}

	return GitProgram{Binary: binary, Reads: append([]string{binary, execPath}, libraries...), Shared: sharedOf(execPath)}, nil
}

// lookGit returns the git that the search path paths finds, with its links resolved.
func lookGit(paths string) (string, error) {
	binary, err := proc.LookPath(model.ToolGit, paths)
	if err != nil {
		return "", err
	}

	return filepath.EvalSymlinks(binary)
}

// sharedOf returns the folders share/git-core and etc of the installation whose exec path is libexec/git-core or lib/git-core.
func sharedOf(execPath string) []string {
	prefix := filepath.Dir(filepath.Dir(execPath))

	return []string{filepath.Join(prefix, "share", "git-core"), filepath.Join(prefix, "etc")}
}

// behind returns the git in execPath, or binary when execPath holds none. The git of a search path can be a script or a shim that starts the one in its
// exec path, and an enforcer needs the program itself.
func behind(binary, execPath string) string {
	found, err := filepath.EvalSymlinks(filepath.Join(execPath, model.ToolGit))
	if err != nil {
		return binary
	}

	return found
}

// gitExecPath returns the folder of the git programs that binary runs, such as pack-objects, with its links resolved.
func gitExecPath(ctx context.Context, binary, paths string) (string, error) {
	command := exec.CommandContext(ctx, binary, "--exec-path")
	command.Env = []string{"PATH=" + paths, noSystemConfig}
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	out, err := command.Output()
	if err != nil {
		return "", err
	}

	return filepath.EvalSymlinks(strings.TrimSpace(string(out)))
}

// CopyTools are what the helper needs: the enforcer that a sandbox_enforcer value names, and the git on a search path with what it reads.
type CopyTools struct {
	Choose func(name string) (sandbox.Enforcer, error)
	Git    func(ctx context.Context, paths string) (GitProgram, error)
}

// MachineTools returns the enforcers of this machine and the git that findGit finds.
func MachineTools() CopyTools { return CopyTools{Choose: ChooseEnforcer, Git: findGit} }

// UploadPackProgram returns the --upload-pack value of the copy: beehest in the helper mode, with the enforcer and the folder that upload-pack may read,
// each word quoted for the shell that git starts it with.
func UploadPackProgram(self, enforcer, folder string) string {
	words := []string{self, UploadPackArg, enforcer, folder}
	for i, word := range words {
		words[i] = model.ShellQuote(word)
	}

	return strings.Join(words, " ")
}

// uploadPackPlan is the plan of upload-pack: read on the folder and on the paths that git reads, write on the null device only, which git opens at start,
// and no network. No system folder is read whole, so a path that a project denies to the agent stays out of reach.
func uploadPackPlan(git GitProgram, folder string) sandbox.Plan {
	return sandbox.Plan{Read: append(append([]string{}, git.Reads...), folder), Write: []string{os.DevNull}}
}

// HelperIO is the standard input and output of the helper, which upload-pack gets as they are.
type HelperIO struct {
	Stdin          io.Reader
	Stdout, Stderr io.Writer
}

// RunUploadPack is called first in main. When args are a helper call, it runs git upload-pack on the path that git appended, under the enforcer that
// tools choose for the name in args and the plan of the folder in args, and returns the exit code and true. Git is the one that the PATH of env finds.
// When args are not a helper call, it returns 0 and false at once.
func RunUploadPack(ctx context.Context, args []string, env map[string]string, tools CopyTools, std HelperIO) (int, bool) {
	if len(args) != uploadPackWords || args[1] != UploadPackArg {
		return 0, false
	}

	code, err := uploadPack(ctx, args[2], args[3], args[4], env, tools, std)
	if err != nil {
		fmt.Fprintf(std.Stderr, "beehest upload-pack: %v. The copy of the head did not start.\n", err)

		return uploadPackFailed, true
	}

	return code, true
}

// uploadPack runs git upload-pack on path under the enforcer that tools choose for name, with the plan of folder, and returns its exit code.
// Any wanted object is served: the plan, not a ref, limits what upload-pack can read.
func uploadPack(ctx context.Context, name, folder, path string, env map[string]string, tools CopyTools, std HelperIO) (int, error) {
	enforcer, err := tools.Choose(name)
	if err != nil {
		return 0, err
	}

	git, err := tools.Git(ctx, env["PATH"])
	if err != nil {
		return 0, err
	}

	return sandbox.Execute(ctx, enforcer, uploadPackPlan(git, folder), sandbox.Command{
		Argv: []string{git.Binary, "-c", "uploadpack.allowAnySHA1InWant=true", "upload-pack", path}, Dir: folder, Env: []string{"PATH=" + env["PATH"], noSystemConfig},
		Stdin: std.Stdin, Stdout: std.Stdout, Stderr: std.Stderr,
	})
}

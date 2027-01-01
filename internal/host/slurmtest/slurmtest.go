// Package slurmtest is a fake Slurm cluster behind an ssh command line, for the tests of every adapter that queues jobs through the slurm package.
// It prints the forms that the research file lists.
package slurmtest

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/tobocop2/beehest/internal/host/hosttest"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc"
)

const (
	// Target is the name of the head node in the ssh config.
	Target    = "beehest-test"
	sshFailed = 255 // the exit status of ssh for a link that dropped
	sshPrefix = 3   // the words before the remote command: -o BatchMode=yes <cluster>
)

// DF is the answer of `df -P -k .` on a node with free space.
const DF = hosttest.DF

// Job is one job in the fake Slurm. Polls counts the squeue calls, so the first answer is a live state and the later ones are the empty answer of a forgotten job.
type Job struct {
	Command  string
	Name     string // the job name that sbatch got
	Forgot   bool   // the controller forgot the job: squeue by name does not list it, and sacct does
	Final    string // the end state that a read by name reports in place of RUNNING (FAILED, COMPLETED); it ends the job, so squeue by name does not list it
	Canceled bool
	Polls    int
	Live     int   // the number of squeue calls that answer RUNNING; zero means one
	Vanished bool  // the scheduler holds no record of the job
	LogSizes []int // the size of the log at each stat call; the last size repeats
	Stats    int
	Blank    int // the number of sacct calls that answer nothing before the record appears
	Lingers  int // the number of squeue calls after scancel that still answer RUNNING
}

// Cluster is the state of a fake Slurm cluster. A test sets the fields to plan a failure. Mu guards them while a runner answers.
type Cluster struct {
	Mu       sync.Mutex
	Broken   bool
	BadDisk  bool
	Up       bool
	Draining bool
	Jobs     map[string]*Job
	Next     int
	Files    map[string]bool // the files in the login folder
	Slots    []string        // the marker each slot job waits for, in the order the jobs started
	ReuseID  bool            // sbatch gives the last job id again, as Slurm does after a restart
	Drops    int             // the number of ssh calls that fail with the ssh exit code before the link comes back
	Sbatches int             // the number of jobs submitted
	DropOn   string          // the first word of a command whose ssh call drops once
	NoStop   bool            // scancel fails
	NoFlock  bool            // the head node has no flock command
	Scancels int             // the number of scancel calls that took
	DropAll  string          // the first word of a command whose ssh call always drops
	// BadLookup is the command (squeue or sacct) whose read by job name fails with exit 1.
	BadLookup string
}

// New returns a cluster that is down. A test sets Up before it calls the ssh runner.
func New(mode hosttest.Mode) *Cluster {
	return &Cluster{
		Broken: mode == hosttest.Broken, BadDisk: mode == hosttest.UnreadableDisk,
		Jobs: map[string]*Job{}, Next: 41, Files: map[string]bool{},
	}
}

// WaitingSlots is the number of slot jobs whose marker is not in the login folder.
func (f *Cluster) WaitingSlots() int {
	f.Mu.Lock()
	defer f.Mu.Unlock()

	waiting := 0

	for _, marker := range f.Slots {
		if !f.Files[marker] {
			waiting++
		}
	}

	return waiting
}

// slotMarker returns the marker that a slot command waits for.

func (f *Cluster) SSH() proc.Runner {
	return fakeRunner{run: f.runSSH}
}

type fakeRunner struct {
	run func(args []string) model.CommandResult
}

func (r fakeRunner) Run(_ context.Context, args []string) model.CommandResult { return r.run(args) }

func failure(text string) model.CommandResult { return model.CommandResult{ExitCode: 1, Stderr: text} }

func ok(out string) model.CommandResult { return model.CommandResult{Stdout: out} }

func (f *Cluster) runSSH(args []string) model.CommandResult {
	f.Mu.Lock()
	defer f.Mu.Unlock()

	if !f.Up {
		return model.CommandResult{ExitCode: sshFailed, Stderr: "ssh: no route"}
	}

	if f.Broken {
		return failure("remote command failed")
	}

	line := strings.Join(args[commandStart(args):], " ")
	words := strings.Fields(line)

	if f.dropped(words[0]) {
		return model.CommandResult{ExitCode: sshFailed, Stderr: "ssh: connection reset"}
	}

	switch words[0] {
	case "df":
		return f.df()
	case "sinfo":
		return f.sinfo(words)
	case "scontrol":
		f.Draining = words[3] == "State=DRAIN"

		return ok("")
	case "sbatch":
		return f.sbatch(line)
	case "squeue", "sacct":
		return f.query(words)
	}

	return f.other(words)
}

// commandStart is the index of the first word of the remote command. A link to a machine puts its options, then "--", then the target before it;
// a link whose ssh config entry holds the options sends only -o BatchMode=yes and the target.
func commandStart(args []string) int {
	for i, arg := range args {
		if arg == "--" {
			return i + 2
		}
	}

	return sshPrefix
}

// dropped reports whether the ssh link drops for this call: a planned number of calls (a negative number is every call), or one call of a command.
func (f *Cluster) dropped(command string) bool {
	switch {
	case f.Drops < 0:
		return true
	case f.Drops > 0:
		f.Drops--

		return true
	case f.DropAll != "" && command == f.DropAll:
		return true
	case command == f.DropOn:
		f.DropOn = ""

		return true
	}

	return false
}

// other runs the commands that change no state of the host beyond a job.
func (f *Cluster) other(words []string) model.CommandResult {
	switch words[0] {
	case "scancel":
		return f.scancel(words[1])
	case "touch":
		f.Files[words[1]] = true

		return ok("")
	case "test":
		if f.Files[words[2]] {
			return ok("")
		}

		return model.CommandResult{ExitCode: 1}
	case "flock":
		if f.NoFlock {
			return model.CommandResult{ExitCode: 127, Stderr: "flock: command not found"}
		}

		return ok("flock from util-linux 2.39.3\n")
	case "stat":
		return f.stat(words[len(words)-1])
	case "sh":
		return f.running(words[len(words)-2], words[len(words)-1])
	case "pwd":
		return ok("/home/lane\n")
	}

	return failure("ssh: unknown command")
}

// scancel cancels one job, unless the test denies the call or the job is not known.
func (f *Cluster) scancel(id string) model.CommandResult {
	if f.NoStop {
		return failure("scancel: denied")
	}

	job := f.Jobs[id]
	if job == nil {
		return failure("scancel: invalid job id " + id)
	}

	f.Scancels++
	job.Canceled = true

	return ok("")
}

// stat prints the size of the log of a job, from the sizes the test planned. A job with none has no log.
func (f *Cluster) stat(log string) model.CommandResult {
	job := f.Jobs[strings.TrimSuffix(strings.TrimPrefix(log, "slurm-"), ".out")]
	if job == nil || len(job.LogSizes) == 0 {
		return failure("stat: cannot stat " + log)
	}

	size := job.LogSizes[min(job.Stats, len(job.LogSizes)-1)]
	job.Stats++

	return ok(strconv.Itoa(size) + "\n")
}

// running answers the one read of a running job, sh -c <script> sh <marker> <log>: a waiting line when the marker exists, then the size of the log or -1.
func (f *Cluster) running(marker, log string) model.CommandResult {
	size := "-1"
	if result := f.stat(log); result.ExitCode == 0 {
		size = strings.TrimSpace(result.Stdout)
	}

	if f.Files[marker] {
		return ok("beehest-waiting\n" + size + "\n")
	}

	return ok(size + "\n")
}

func (f *Cluster) df() model.CommandResult {
	if f.BadDisk {
		return ok("df: cannot read the disk\n")
	}

	return ok(DF)
}

func (f *Cluster) sinfo(words []string) model.CommandResult {
	if words[len(words)-1] == "%N" {
		return ok("node1\nnode2\n")
	}

	if f.Draining {
		return ok("drained\ndraining*\n")
	}

	return ok("idle\nmixed\n")
}

func (f *Cluster) sbatch(rest string) model.CommandResult {
	command := rest[strings.Index(rest, "--wrap=")+len("--wrap="):]
	if !f.ReuseID {
		f.Next++
	}

	f.Sbatches++

	id := strconv.Itoa(f.Next)
	f.Jobs[id] = &Job{Command: strings.ReplaceAll(strings.TrimSuffix(command, "'"), `'\''`, "'"), Name: nameOf(strings.Fields(rest))}

	return ok(id + "\n")
}

const (
	namePrefix  = "--name="     // the filter of squeue and sacct by job name
	jobNameFlag = "--job-name=" // the name that sbatch gives the job
)

// nameOf returns the job name that a squeue, sacct or sbatch line carries, or an empty text for a line with none.
func nameOf(words []string) string {
	for _, word := range words {
		for _, prefix := range []string{namePrefix, jobNameFlag} {
			if name, found := strings.CutPrefix(word, prefix); found {
				return name
			}
		}
	}

	return ""
}

// row is one job as squeue and sacct print it.
type row struct{ id, name, state, exit string }

// row returns the row of the job with this id in a state. Slurm ends a failed job with exit code 1 and every other job with 0.
func (j *Job) row(id, state string) row {
	if state == "FAILED" {
		return row{id: id, name: j.Name, state: state, exit: "1:0"}
	}

	return row{id: id, name: j.Name, state: state, exit: "0:0"}
}

// column is the cell of a sacct column name as sacct reads it: any prefix of a field name in any letter case, and an optional width suffix (%20, %-20, or text that reads as width 0).
// It reports false for a name that no field the fake knows starts with.
func (r row) column(name string) (string, bool) {
	name, _, _ = strings.Cut(name, "%")

	for _, field := range []struct{ name, cell string }{{"JobID", r.id}, {"JobName", r.name}, {"State", r.state}, {"ExitCode", r.exit}} {
		if name != "" && len(name) <= len(field.name) && strings.EqualFold(field.name[:len(name)], name) {
			return field.cell, true
		}
	}

	return "", false
}

// render prints the row in the order that the format of the command asks for: the %i, %j and %T codes of squeue, or the comma list of the sacct -P columns JobID, JobName, State and ExitCode.
// sacct skips white space before a column and an empty element, such as the one after a trailing comma.
// It reports false for a format with a field that the fake does not know, such as the squeue code %t that Slurm accepts and the fake does not print.
func (r row) render(command, format string) (string, bool) {
	if command == "squeue" {
		line := strings.NewReplacer("%i", r.id, "%j", r.name, "%T", r.state).Replace(format)

		return line, !strings.Contains(line, "%")
	}

	var cells []string

	for _, name := range strings.Split(format, ",") {
		if name = strings.TrimLeft(name, " \t"); name == "" {
			continue
		}

		cell, known := r.column(name)
		if !known {
			return "", false
		}

		cells = append(cells, cell)
	}

	return strings.Join(cells, "|"), true
}

// answer prints the rows in the format, one line each in the order of the id numbers, or fails as Slurm does for a format it does not know.
func answer(command, format string, rows []row) model.CommandResult {
	lines := make([]string, 0, len(rows))

	slices.SortFunc(rows, func(a, b row) int {
		return cmp.Or(cmp.Compare(len(a.id), len(b.id)), cmp.Compare(a.id, b.id))
	})

	for _, r := range rows {
		line, known := r.render(command, format)
		if !known {
			return failure(command + ": invalid format " + format)
		}

		lines = append(lines, line)
	}

	return ok(strings.Join(lines, "\n") + "\n")
}

// flagValue returns the value of an option as getopt reads it: the word after the short or long name, the text joined to the short name (-ojobid), or the text after the long name and an equals sign (--format=jobid).
// It returns an empty text when the line has no such option or no value.
func flagValue(words []string, short, long string) string {
	for i, word := range words {
		switch {
		case word == short || word == long:
			if i+1 < len(words) {
				return words[i+1]
			}

			return ""
		case strings.HasPrefix(word, short):
			return strings.TrimPrefix(word, short)
		case strings.HasPrefix(word, long+"="):
			return strings.TrimPrefix(word, long+"=")
		}
	}

	return ""
}

// query answers a squeue or sacct line: a read by job name, or a read of one job id. A line with no -o format fails, as the adapter always names its columns, and so does a read with no id or, for squeue, an id that no job has.
func (f *Cluster) query(words []string) model.CommandResult {
	words = dequote(words)
	format := flagValue(words, "-o", "--format")
	if format == "" {
		return failure(words[0] + ": no output format")
	}

	if name := nameOf(words); name != "" {
		return f.byName(words[0], name, format)
	}

	id := flagValue(words, "-j", "--jobs")
	if f.Jobs[id] == nil {
		return unknownJob(words[0], id)
	}

	if words[0] == "squeue" {
		return f.squeue(id, format)
	}

	return f.sacct(id, format)
}

// dequote removes the single quotes around a whole word, as the shell on the head node does for the words that the adapter quotes.
func dequote(words []string) []string {
	plain := make([]string, len(words))

	for i, word := range words {
		plain[i] = word

		if len(word) >= 2 && strings.HasPrefix(word, "'") && strings.HasSuffix(word, "'") {
			plain[i] = word[1 : len(word)-1]
		}
	}

	return plain
}

// unknownJob answers a read of an id that no job has: sacct prints nothing and succeeds, and squeue fails. A read with no id fails for both.
func unknownJob(command, id string) model.CommandResult {
	if command == "sacct" && id != "" {
		return ok("")
	}

	return failure(command + ": no job to read: pass -j with the id of a job that sbatch printed")
}

// byName answers squeue or sacct for a job name. squeue lists the jobs the controller still knows, and sacct lists every job of the name that accounting holds.
// BadLookup makes the read of that command fail.
func (f *Cluster) byName(command, name, format string) model.CommandResult {
	if f.BadLookup == command {
		return failure("slurm_load_jobs error")
	}

	rows := make([]row, 0, len(f.Jobs))

	for id, job := range f.Jobs {
		if job.Name != name || job.Vanished || (command == "squeue" && (job.Forgot || job.Final != "")) {
			continue
		}

		state := "RUNNING"
		if job.Final != "" {
			state = job.Final
		}

		if job.Canceled {
			state = "CANCELLED by 1000" //nolint:misspell // Slurm's spelling
		}

		rows = append(rows, job.row(id, state))
	}

	return answer(command, format, rows)
}

func (f *Cluster) squeue(id, format string) model.CommandResult {
	job := f.Jobs[id]
	job.Polls++

	if job.Command == hosttest.UnknownCommand {
		return answer("squeue", format, []row{job.row(id, "MYSTERY")})
	}

	if job.Vanished {
		return model.CommandResult{ExitCode: 1, Stderr: "slurm_load_jobs error: Invalid job id specified"}
	}

	if job.Canceled && job.Lingers > 0 {
		job.Lingers--

		return answer("squeue", format, []row{job.row(id, "RUNNING")})
	}

	if job.Polls <= max(job.Live, 1) && !job.Canceled {
		return answer("squeue", format, []row{job.row(id, "RUNNING")})
	}

	return model.CommandResult{ExitCode: 1, Stderr: "slurm_load_jobs error: Invalid job id specified"}
}

func (f *Cluster) sacct(id, format string) model.CommandResult {
	job := f.Jobs[id]

	switch {
	case job.Vanished:
		return ok("")
	case job.Blank > 0:
		job.Blank--

		return ok("")
	case job.Canceled:
		return answer("sacct", format, []row{job.row(id, "CANCELLED by 1000")}) //nolint:misspell // Slurm's spelling
	case job.Command == hosttest.FailingCommand, hosttest.Mangled(job.Command):
		return answer("sacct", format, []row{job.row(id, "FAILED")})
	}

	return answer("sacct", format, []row{job.row(id, "COMPLETED")})
}

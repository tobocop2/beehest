package cli

import (
	"cmp"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/model"
)

const (
	// underusedText is the text that stands for the verdict underused: it tells the owner what to change.
	underusedText = "underused: jobs wait and the load is low; raise slots"
	// gibShift turns a count of bytes into a count of GiB.
	gibShift = 30
	// hostColumns separates the columns of a host line.
	hostColumns = "  "
)

// printHosts writes the hosts section: one line for each host, then one line for each job that holds a slot. It writes nothing when no project declares a host.
func printHosts(stdout io.Writer, hosts []host.Reading) {
	if len(hosts) == 0 {
		return
	}

	// A failed write to stdout has no recovery.
	_, _ = fmt.Fprintln(stdout, "\nhosts")

	for _, reading := range hosts {
		_, _ = fmt.Fprintln(stdout, hostLine(reading))

		if reading.Figures != nil {
			printJobs(stdout, reading.Figures)
		}
	}
}

// printJobs writes the lines below a host: who keeps jobs off it, then each job that holds a slot.
func printJobs(stdout io.Writer, figures *host.Figures) {
	for _, line := range closedLines(figures) {
		_, _ = fmt.Fprintf(stdout, "  %s\n", line)
	}

	for _, use := range figures.Slots {
		for _, job := range use.Jobs {
			_, _ = fmt.Fprintf(stdout, "  %s%s%s\n", use.Class, hostColumns, job)
		}
	}

	for _, wait := range figures.Waits {
		who := "job " + wait.Job
		if wait.Run != "" {
			who += " of run " + wait.Run
		}

		_, _ = fmt.Fprintf(stdout, "  %s %s\n", who, wait.Text)
	}
}

// closedLines says what keeps jobs off the host: the person of a drain, the disk floor, and the job that has the whole host or waits for it.
func closedLines(figures *host.Figures) []string {
	var lines []string

	if figures.Drain != nil {
		lines = append(lines, figures.Drain.Text)
	}

	if figures.DiskLow != nil {
		lines = append(lines, lowLine(figures.DiskLow))
	}

	if whole := figures.WholeHost; whole != nil && !cleans(figures.DiskLow) {
		job := cmp.Or(whole.Job, "a job with no name on record")
		if whole.Waiting {
			lines = append(lines, job+" waits for the whole host, so no other job starts")
		} else {
			lines = append(lines, job+" has the whole host")
		}
	}

	return lines
}

// cleans says whether the cleanup of a host under its floor runs. It then has the whole host, and the line of the floor says so.
func cleans(low *host.DiskLow) bool { return low != nil && low.Cleanup == model.CleanupRunning }

// lowLine says that the host is under its floor and what its cleanup does or did.
func lowLine(low *host.DiskLow) string {
	head := fmt.Sprintf("under the floor of %dG. ", low.FloorGB)
	if low.NoInodes {
		head = "the work folder has no free inode. Delete files there. "
	}

	return head + tempText(low) + cleanupText(low)
}

// tempText names the file system of the temporary folder when it is under the floor, and is empty otherwise.
func tempText(low *host.DiskLow) string {
	if low.TempFreeBytes == nil {
		return ""
	}

	if low.TempNoInodes {
		return fmt.Sprintf("The temporary folder is on %s, which has no free inode. Delete files there. ", low.TempFolder)
	}

	return fmt.Sprintf("The temporary folder is on %s with %dG free. Free space there, or lower `host.disk_floor_gb`. ", low.TempFolder, *low.TempFreeBytes>>gibShift)
}

// cleanupText says what the cleanup of a host under its floor does or did. Only a recent run is the reason that the host is low now.
func cleanupText(low *host.DiskLow) string {
	switch {
	case !low.Command:
		return "The project sets no cleanup_command"
	case low.Cleanup == model.CleanupRunning:
		return "The cleanup runs since " + clockOf(low.Started)
	case waitText(low.Cleanup) != "":
		return waitText(low.Cleanup)
	case low.Started == nil:
		return "No run of the cleanup is on record. The next job starts it"
	case !low.Recent:
		return "The last cleanup " + pastRun(low) + nextRun(low.ClockBack)
	case low.Exit == nil:
		return "The cleanup that started at " + clockOf(low.Started) + " was stopped and did not free enough"
	default:
		return fmt.Sprintf("The cleanup ended at %s with exit %d and did not free enough", clockOf(low.Ended), *low.Exit)
	}
}

// waitText is the text of a state of the cleanup that has no times, and empty for each other state.
func waitText(state model.CleanupState) string {
	switch state {
	case model.CleanupBusy:
		return "The cleanup waits until the jobs end"
	case model.CleanupUnreadable:
		return "The record of the last cleanup cannot be read. The next job starts the cleanup"
	case "", model.CleanupRunning, model.CleanupEnded, model.CleanupStopped, model.CleanupDrained, model.CleanupUnrecorded:
	}

	return ""
}

// nextRun says when the cleanup starts again after a run that is no longer the reason that the host is low.
func nextRun(clockBack bool) string {
	const again = ". It starts again with the next job"

	if clockBack {
		return ". The clock of the host went back since then" + again
	}

	return again
}

// pastRun says how a run ended that is no longer recent, with its date.
func pastRun(low *host.DiskLow) string {
	const dated = "2006-01-02 15:04 UTC"

	if low.Ended == nil || low.Exit == nil {
		return "started at " + low.Started.UTC().Format(dated) + " and was stopped"
	}

	return fmt.Sprintf("ended at %s with exit %d", low.Ended.UTC().Format(dated), *low.Exit)
}

// clockOf is the time of day as the text of the status shows it.
func clockOf(at *time.Time) string {
	if at == nil {
		return "an unknown time"
	}

	return at.UTC().Format("15:04 UTC")
}

// hostLine is the line of one host: its name, provider and verdict, then its figures. A host that did not answer shows why, and a host with no reading shows no more.
func hostLine(reading host.Reading) string {
	verdict := string(reading.Verdict)
	if reading.Verdict == host.VerdictUnderused {
		verdict = underusedText
	}

	columns := []string{reading.Name, string(reading.Provider), verdict}

	switch {
	case reading.Verdict == host.VerdictNotApplicable:
		// A provider with no reading owns its slots, so the line ends at the verdict.
	case reading.Figures == nil:
		columns = append(columns, cmp.Or(reading.Error, "the host is "+reading.State))
	default:
		columns = append(columns, figureColumns(reading.Figures)...)
	}

	return strings.Join(columns, hostColumns)
}

// figureColumns lists the columns of an answered read: the load, the slot use of each class, the waiting jobs and the free disk.
func figureColumns(figures *host.Figures) []string {
	columns := []string{fmt.Sprintf("load %.2f %.2f %.2f on %d cores", figures.Load.One, figures.Load.Five, figures.Load.Fifteen, figures.Cores)}

	for _, use := range figures.Slots {
		columns = append(columns, slotColumn(use))
	}

	return append(columns, fmt.Sprintf("waiting %d", figures.Waiting), fmt.Sprintf("disk %dG free", figures.DiskFreeBytes>>gibShift))
}

// slotColumn is the use of one slot class. A class that the host refuses is off.
func slotColumn(use host.SlotUse) string {
	if use.Cap == 0 {
		return use.Class + " off"
	}

	return fmt.Sprintf("%s %d/%d", use.Class, use.Taken, use.Cap)
}

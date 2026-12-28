package cli

import (
	"cmp"
	"fmt"
	"io"
	"strings"

	"github.com/tobocop2/beehest/internal/host"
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
}

// closedLines says who keeps jobs off the host: the person of a drain, and the job that has the whole host or waits for it.
func closedLines(figures *host.Figures) []string {
	var lines []string

	if figures.Drain != nil {
		lines = append(lines, figures.Drain.Text)
	}

	if whole := figures.WholeHost; whole != nil {
		job := cmp.Or(whole.Job, "a job with no name on record")
		if whole.Waiting {
			lines = append(lines, job+" waits for the whole host, so no other job starts")
		} else {
			lines = append(lines, job+" has the whole host")
		}
	}

	return lines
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

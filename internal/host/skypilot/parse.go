package skypilot

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/tobocop2/beehest/internal/model"
)

// The refusals of the parsers. Each wraps the text that was not recognized.
var (
	errClusterList = errors.New("sky status gave an answer that is not a list of clusters with a name and a status")
	errClusterUp   = errors.New("the cluster is not up")
)

const (
	// jsonFormat is the value of `-o` of each sky call that beehest reads.
	jsonFormat = "json"

	clusterUp    = "UP"
	statusPrefix = "ClusterStatus."

	// refreshFailed starts the note that sky status prints when it cannot read a cluster from the cloud.
	refreshFailed = "Failed to refresh status for "
)

var (
	// colorCodes matches the color codes that SkyPilot writes around a name.
	colorCodes = regexp.MustCompile("\x1b\\[[0-9;]*m")
	// removalNote matches the start of a note on a cluster that SkyPilot has no record of: one that does not exist, one that it deleted when idle, and one that is gone from the cloud.
	removalNote = regexp.MustCompile(`^(Cluster\(s\) not found|Autodowned clusters?: |Clusters? terminated on the cloud: )`)
)

// clusterRecord is one element of the answer of `sky status -o json`.
type clusterRecord struct {
	Name   *string `json:"name"`
	Status *string `json:"status"`
	// Hash is the cluster_hash of the launch. It is empty when the answer has none.
	Hash string `json:"cluster_hash"`
}

// parseCluster reads the answer of `sky status -r -o json`. It returns false when the cluster is not in the list, and an error when the answer is not a list of records or the cluster is not up.
func parseCluster(out, cluster string) (bool, error) {
	records, err := decodeClusters(out)
	if err != nil {
		return false, err
	}

	found := false

	for _, record := range records {
		if *record.Name != cluster {
			continue
		}

		found = true

		if status := strings.TrimPrefix(*record.Status, statusPrefix); status != clusterUp {
			return false, fmt.Errorf("%w: cluster %s is %q", errClusterUp, cluster, status)
		}
	}

	return found, nil
}

// onlyRemovalNotes reports whether every line of the lead is blank or a note that SkyPilot prints for a cluster that it has no record of. These are the only texts that can stand before an empty list.
func onlyRemovalNotes(lead string) bool {
	for _, line := range strings.Split(colorCodes.ReplaceAllString(lead, ""), "\n") {
		if line = strings.TrimSuffix(line, "\r"); line != "" && !removalNote.MatchString(line) {
			return false
		}
	}

	return true
}

// strayLine reports whether text is one line of plain text: it has no line break, no space at either end, and it neither opens a JSON value nor is one.
func strayLine(text string) bool {
	return text == strings.TrimSpace(text) &&
		!strings.Contains(text, "\n") &&
		!strings.HasPrefix(text, "[") &&
		!strings.HasPrefix(text, "{") &&
		!json.Valid([]byte(text))
}

// strayAfter reports whether the text after the list is a line break and one stray line.
func strayAfter(trail string) bool {
	line, found := strings.CutPrefix(trail, "\n")

	return found && strayLine(line)
}

// clusterList is the answer of `sky status -o json` cut in three: the notes before the list, the list with its records, and the text after it.
type clusterList struct {
	lead, list, trail string
	records           []clusterRecord
}

// decodeClusters reads the list. SkyPilot prints its notes before the list, and listPlacedWell says which of them are accepted. Every record must have a name and a status.
func decodeClusters(out string) ([]clusterRecord, error) {
	answer, found := findList(strings.TrimSpace(out))
	if !found || !listPlacedWell(answer) || !namedAndStated(answer.records) {
		return nil, fmt.Errorf("%w: %q", errClusterList, model.FirstLine(out))
	}

	return answer.records, nil
}

// findList returns the first list of records that starts a line. A line that starts with "[" and opens no such list is part of a note.
func findList(body string) (clusterList, bool) {
	for start := 0; ; {
		if strings.HasPrefix(body[start:], "[") {
			var records []clusterRecord

			decoder := json.NewDecoder(strings.NewReader(body[start:]))
			if decoder.Decode(&records) == nil {
				end := start + int(decoder.InputOffset())

				return clusterList{lead: strings.TrimSuffix(body[:start], "\n"), list: body[start:end], trail: body[end:], records: records}, true
			}
		}

		next := strings.IndexByte(body[start:], '\n')
		if next < 0 {
			return clusterList{}, false
		}

		start += next + 1
	}
}

// listPlacedWell reports whether the text around the list is allowed. No text is allowed after a refresh that failed, because the list then holds the state from before. An empty list stands last, after removal notes only: an error line beside it must not read as an absent cluster. A list with a record stands last after any notes, or is one line with one stray line after it.
func listPlacedWell(answer clusterList) bool {
	switch {
	case strings.Contains(answer.lead, refreshFailed):
		return false
	case len(answer.records) == 0:
		return answer.trail == "" && onlyRemovalNotes(answer.lead)
	case answer.trail == "":
		return true
	}

	return !strings.Contains(answer.list, "\n") && strayLine(answer.lead) && strayAfter(answer.trail)
}

// namedAndStated reports whether every record has a name and a status.
func namedAndStated(records []clusterRecord) bool {
	for _, record := range records {
		if record.Name == nil || record.Status == nil {
			return false
		}
	}

	return true
}

// clusterRemnants returns one instance remnant for each record named cluster, with the status of the record.
func clusterRemnants(records []clusterRecord, cluster string) []model.Remnant {
	var remnants []model.Remnant

	for _, record := range records {
		if *record.Name == cluster {
			remnants = append(remnants, model.Remnant{Kind: model.RemnantInstance, Name: cluster, State: strings.TrimPrefix(*record.Status, statusPrefix)})
		}
	}

	return remnants
}

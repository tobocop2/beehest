package skypilot

import (
	"encoding/json"
	"errors"
	"fmt"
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

	// notFoundText starts the line that sky status prints for a cluster that does not exist.
	notFoundText = "Cluster(s) not found"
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

// onlyNotFound reports whether every line of the lead is the line that SkyPilot prints for a cluster that does not exist. An empty lead has no such line to refuse.
func onlyNotFound(lead string) bool {
	if lead == "" {
		return true
	}

	for _, line := range strings.Split(lead, "\n") {
		if !strings.HasPrefix(line, notFoundText) {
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

// strayAfter reports whether the text after the list is empty or a line break and one stray line.
func strayAfter(trail string) bool {
	if trail == "" {
		return true
	}

	line, found := strings.CutPrefix(trail, "\n")

	return found && strayLine(line)
}

// decodeClusters reads the list. Text before or after the list is accepted only when the list holds a record: an error or warning line beside an empty list must not read as an absent cluster. An empty list may follow only the line that SkyPilot prints for a cluster that does not exist. Every record must have a name and a status.
func decodeClusters(out string) ([]clusterRecord, error) {
	var records []clusterRecord

	lead, body, _ := valueOf(out, "[")
	decoder := json.NewDecoder(strings.NewReader(body))

	if decoder.Decode(&records) != nil || records == nil {
		return nil, fmt.Errorf("%w: %q", errClusterList, model.FirstLine(out))
	}

	list, trail := body[:decoder.InputOffset()], body[decoder.InputOffset():]
	if !listPlacedWell(lead, list, trail, records) || !namedAndStated(records) {
		return nil, fmt.Errorf("%w: %q", errClusterList, model.FirstLine(out))
	}

	return records, nil
}

// listPlacedWell reports whether the text around a decoded list is allowed: a not-found line before a list with nothing after it, or one stray line before or after a one-line list that holds a record.
func listPlacedWell(lead, list, trail string, records []clusterRecord) bool {
	if onlyNotFound(lead) && trail == "" {
		return true
	}

	return len(records) > 0 && !strings.Contains(list, "\n") && strayLine(lead) && strayAfter(trail)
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

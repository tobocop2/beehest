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

// decodeClusters reads the list. The only text that may come before it is the line that SkyPilot prints for a cluster that does not exist. Every record must have a name and a status.
func decodeClusters(out string) ([]clusterRecord, error) {
	var records []clusterRecord

	lead, body, _ := valueOf(out, "[")
	if !onlyNotFound(lead) || json.Unmarshal([]byte(body), &records) != nil || records == nil {
		return nil, fmt.Errorf("%w: %q", errClusterList, model.FirstLine(out))
	}

	for _, record := range records {
		if record.Name == nil || record.Status == nil {
			return nil, fmt.Errorf("%w: %q", errClusterList, model.FirstLine(out))
		}
	}

	return records, nil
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

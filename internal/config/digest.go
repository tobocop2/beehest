package config

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
)

// Digest returns the SHA-256 of the settings of a loaded config, as hex text.
// It leaves out the config folder and the project file paths, so a comment-only edit and a move of the folder keep it, and a changed value changes it.
func Digest(cfg Config) (string, error) {
	cfg.Dir = ""
	cfg.Projects = withoutPaths(cfg.Projects)

	// A max_waiting that the config leaves out has the digest of the value that it stands for.
	waiting := cfg.Agents.Waiting()
	cfg.Agents.MaxWaiting = &waiting

	text, err := json.Marshal(cfg)
	if err != nil {
		return "", fmt.Errorf("digest the config: %w", err)
	}

	sum := sha256.Sum256(text)

	return hex.EncodeToString(sum[:]), nil
}

// withoutPaths copies the projects with an empty file path.
func withoutPaths(projects map[string]Project) map[string]Project {
	bare := make(map[string]Project, len(projects))

	for name, project := range projects {
		project.Path = ""
		bare[name] = project
	}

	return bare
}

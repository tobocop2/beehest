package gemini

import (
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/tailscale/hujson"

	"github.com/tobocop2/beehest/internal/model"
)

// ownerAuth is the part of a settings file that names the auth type that the owner selected.
type ownerAuth struct {
	Security struct {
		Auth struct {
			SelectedType string `json:"selectedType"`
		} `json:"auth"`
	} `json:"security"`
}

// carryAuth returns the files of a launch with the auth type that the owner selected, taken from the settings file in the shared login folder, added to the settings file of the launch.
// A guarded run gets a private config folder, and Gemini exits with "Please set an Auth method" when that folder names no type and the environment names none. Nothing else of the owner file is copied:
// it can hold hooks and other settings that the guarded run must not read. A shared folder with no settings file, or one that names no type, leaves the files as they are.
// It returns why it cannot read the file, or "".
func carryAuth(shared string, files map[string]string) (map[string]string, string) {
	name := filepath.Join(settingsFolder, settingsName)
	if shared == "" || files[name] == "" {
		return files, ""
	}

	path := filepath.Join(shared, name)

	raw, err := fs.ReadFile(os.DirFS(shared), filepath.ToSlash(name))
	if errors.Is(err, fs.ErrNotExist) {
		return files, ""
	}

	if err != nil {
		return files, "the file " + path + " cannot be read, so the auth type of the owner is not known: " + err.Error()
	}

	selected, err := selectedType(raw)
	if err != nil {
		return files, "the file " + path + " cannot be decoded, so the auth type of the owner is not known: " + err.Error()
	}

	if selected == "" {
		return files, ""
	}

	carried := maps.Clone(files)
	carried[name] = withSelectedType(files[name], selected)

	return carried, ""
}

// selectedType returns the auth type that the settings text names, or "". Gemini removes the comments of the file before it reads it, so hujson removes them here.
func selectedType(raw []byte) (string, error) {
	standard, err := hujson.Standardize(slices.Concat(raw, []byte{'\n'}))
	if err != nil {
		return "", err
	}

	file, err := model.Decode[ownerAuth](settingsName, string(standard))
	if err != nil {
		return "", err
	}

	return file.Security.Auth.SelectedType, nil
}

// withSelectedType returns the settings text of the guard (settingsOf) with security.auth.selectedType set to selected.
func withSelectedType(text, selected string) string {
	var settings map[string]any

	_ = json.Unmarshal([]byte(text), &settings) //nolint:errcheck // the text is the output of settingsOf, which is always an object

	settings["security"] = map[string]any{"auth": map[string]any{"selectedType": selected}}

	raw, _ := json.Marshal(settings) //nolint:errcheck,errchkjson // a map of strings and the decoded settings of the guard always encodes

	return string(raw)
}

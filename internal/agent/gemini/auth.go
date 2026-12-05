package gemini

import (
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
	Security securitySettings `json:"security"`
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

	selected, problem := ownerType(filepath.Join(shared, name))
	if selected == "" {
		return files, problem
	}

	text, problem := withSelectedType(files[name], selected)
	if problem != "" {
		return files, problem
	}

	carried := maps.Clone(files)
	carried[name] = text

	return carried, ""
}

// withSelectedType returns the settings text of the guard with the auth type added, or why the text cannot be decoded.
func withSelectedType(text, selected string) (string, string) {
	settings, err := model.Decode[hookSettings](settingsName, text)
	if err != nil {
		return "", "the settings of the guard cannot be decoded, so the auth type of the owner cannot be added: " + err.Error()
	}

	settings.Security = &securitySettings{}
	settings.Security.Auth.SelectedType = selected

	return settings.text(), ""
}

// ownerType returns the auth type that the settings file at path names, or "" when the file is missing or names none. It returns why it cannot read or decode the file, or "".
func ownerType(path string) (string, string) {
	raw, err := fs.ReadFile(os.DirFS(filepath.Dir(path)), settingsName)
	if errors.Is(err, fs.ErrNotExist) {
		return "", ""
	}

	if err != nil {
		return "", "the file " + path + " cannot be read, so the auth type of the owner is not known: " + err.Error()
	}

	selected, err := selectedType(raw)
	if err != nil {
		return "", "the file " + path + " cannot be decoded, so the auth type of the owner is not known: " + err.Error()
	}

	return selected, ""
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

package trello

import (
	"strings"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/store"
)

// The block of the project file that holds the settings of the tracker, and its keys.
const (
	BlockName     = "trello"
	KeyBoard      = "board"
	KeyClosedList = "closed_list"
	KeyKeyFile    = "key_file"
	KeyTokenFile  = "token_file"
)

// Block returns the schema of the trello block: the board, the list that a closed card moves to, and the two files that hold the key and the token of the API.
func Block() config.Block {
	return config.Block{Name: BlockName, Args: []config.Arg{{Key: KeyBoard}, {Key: KeyClosedList}, {Key: KeyKeyFile}, {Key: KeyTokenFile}}}
}

// Loader reads the text of a credential file and returns it trimmed.
type Loader func(file string) (string, error)

// settings are the board and the closed list of a project.
type settings struct {
	board      string
	closedList string
}

// required returns the text of a key of the block, or a refusal when the key is missing or blank.
func required(block *model.Block, key string) (string, error) {
	text, given := block.Text(key)
	if !given || strings.TrimSpace(text) == "" {
		return "", store.Refuse("REFUSE: the %s block needs a value for %s", BlockName, key)
	}

	return text, nil
}

func readSettings(block *model.Block) (settings, error) {
	board, err := required(block, KeyBoard)
	if err != nil {
		return settings{}, err
	}

	closed, err := required(block, KeyClosedList)
	if err != nil {
		return settings{}, err
	}

	return settings{board: board, closedList: closed}, nil
}

// secret reads the credential file that a key of the block names. The refusal names the key and never the content.
func secret(block *model.Block, key string, load Loader) (string, error) {
	file, err := required(block, key)
	if err != nil {
		return "", err
	}

	text, err := load(file)
	if err != nil {
		return "", store.Refuse("REFUSE: the %s block cannot use %s: %v", BlockName, key, err)
	}

	if strings.TrimSpace(text) == "" {
		return "", store.Refuse("REFUSE: the file of %s in the %s block is empty", key, BlockName)
	}

	return strings.TrimSpace(text), nil
}

func readCredentials(block *model.Block, load Loader) (key, token string, err error) {
	if key, err = secret(block, KeyKeyFile, load); err != nil {
		return "", "", err
	}

	if token, err = secret(block, KeyTokenFile, load); err != nil {
		return "", "", err
	}

	return key, token, nil
}

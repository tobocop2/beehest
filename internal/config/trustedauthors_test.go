package config_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/model"
)

// onGithub is a project file whose tracker reads authors by account, with the extra arguments.
func onGithub(extra string) string {
	return call(`repo = "your-org/your-repo", tracker = "github", ` + extra + `, ` + blockTail)
}

func TestTrustedAuthors_AreTheAccountsOfTheProjectFile(t *testing.T) {
	t.Parallel()

	project, problems := loadProjectText(t, onGithub(`trusted_authors = {"your-login": 1234567, "Helper[bot]": 9}`))
	require.Empty(t, problems)
	assert.Equal(t, model.TrustedAuthors{"your-login": 1234567, "Helper[bot]": 9}, project.TrustedAuthors)

	project, problems = loadProjectText(t, call(goodProject))
	require.Empty(t, problems)
	assert.Nil(t, project.TrustedAuthors, "a project with no key lists nobody")
}

func TestTrustedAuthors_AnEntryThatIsNoExactAccountIsRefused(t *testing.T) {
	t.Parallel()

	for value, want := range map[string]string{
		`["ana"]`:                   `want a dict from each login to the number of its account`,
		`"ana"`:                     `want a dict from each login to the number of its account`,
		`{}`:                        `the dict is empty`,
		`{"": 7}`:                   `"" is no login`,
		`{"*": 7}`:                  `"*" is no login`,
		`{"ana*": 7}`:               `"ana*" is no login`,
		`{"@ana": 7}`:               `"@ana" is no login`,
		`{" ana": 7}`:               `" ana" is no login`,
		`{"ana dev": 7}`:            `"ana dev" is no login`,
		`{"your-org/team": 7}`:      `"your-org/team" is no login`,
		`{7: 7}`:                    `7 is no login`,
		`{"ana": "7"}`:              `the login "ana" has string, and its account number must be a whole number from 1`,
		`{"ana": True}`:             `the login "ana" has bool, and its account number must be a whole number from 1`,
		`{"ana": 7.5}`:              `the login "ana" has float, and its account number must be a whole number from 1`,
		`{"ana": None}`:             `the login "ana" has NoneType, and its account number must be a whole number from 1`,
		`{"ana": 0}`:                `the login "ana" has the account number 0, want a whole number from 1`,
		`{"ana": -1}`:               `the login "ana" has the account number -1, want a whole number from 1`,
		`{"ana": 1 << 80}`:          `want a whole number from 1`,
		`{"ana": 7, "ANA": 8}`:      `the login "ANA" is there twice`,
		`{"ana": 7, "ana[bot]": 8}`: `the login "ana[bot]" is there twice`,
		`{"ana": 7, "ben": 7}`:      `the logins "ana" and "ben" have one account number, 7`,
	} {
		t.Run(value, func(t *testing.T) {
			t.Parallel()

			_, problems := loadProjectText(t, onGithub("trusted_authors = "+value))

			require.Len(t, problems, 1)
			require.ErrorContains(t, problems[0], "trusted_authors")
			require.ErrorContains(t, problems[0], want)
		})
	}
}

func TestTrustedAuthors_AProjectWhoseAdaptersReadNoAccountCannotSetThem(t *testing.T) {
	t.Parallel()

	_, problems := loadProjectText(t, call(localProject+`, trusted_authors = {"ana": 7}`))

	require.Len(t, problems, 1)
	require.ErrorContains(t, problems[0], "read no author by account")
	require.ErrorContains(t, problems[0], "tracker `local`")
}

func TestTrustedAuthors_AProjectWithTheAccountsOfTwoSystemsCannotSetThem(t *testing.T) {
	t.Parallel()

	adapters := registry()
	adapters.Forges["other"] = &config.Entry{Keys: []string{"repo"}, Accounts: "other"}

	load := func(extra string) config.Problems {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "projects", "p.star"), onGithub(`forge = "other"`+extra))
		_, problems := config.LoadFolder(dir, nil, adapters)

		return problems
	}

	require.Empty(t, load(""), "two systems with no list are fine")

	problems := load(`, trusted_authors = {"ana": 7}`)
	require.Len(t, problems, 1)
	require.ErrorContains(t, problems[0], "read the accounts of two systems (github and other)")
}

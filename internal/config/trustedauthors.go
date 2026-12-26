package config

import (
	"fmt"
	"maps"
	"slices"

	"go.starlark.net/starlark"

	"github.com/tobocop2/beehest/internal/model"
)

// trustedAuthorsShape says how trusted_authors is written.
const trustedAuthorsShape = `want a dict from each login to the number of its account, such as {"your-login": 1234567}`

// trustedAuthors is the trusted_authors argument: the number of each account by its login.
type trustedAuthors model.TrustedAuthors

// Unpack stores the dict. It refuses any other value, an empty dict, a name that is no login, a number that is no account, and two entries for one login or one number.
func (t *trustedAuthors) Unpack(v starlark.Value) error {
	dict, ok := v.(*starlark.Dict)
	if !ok {
		return fmt.Errorf("got %s, %s. The number shows that a login did not go to another person", describe(v), trustedAuthorsShape)
	}

	if dict.Len() == 0 {
		return fmt.Errorf("the dict is empty, %s, or leave the key out", trustedAuthorsShape)
	}

	found := trustedAuthors{}

	for _, item := range dict.Items() {
		if err := found.add(item[0], item[1]); err != nil {
			return err
		}
	}

	*t = found

	return nil
}

// add stores one entry of the dict. It refuses a login or a number that the list holds already.
func (t trustedAuthors) add(key, value starlark.Value) error {
	login, number, err := trustedAuthor(key, value)
	if err != nil {
		return err
	}

	if _, twice := model.TrustedAuthors(t).NumberOf(login); twice {
		return fmt.Errorf("the login %q is there twice: the case of the letters and a [bot] at the end do not count", login)
	}

	if other := model.TrustedAuthors(t).LoginOf(number); other != "" {
		return fmt.Errorf("the logins %q and %q have one account number, %d. Keep the login that the account has now", other, login, number)
	}

	t[login] = number

	return nil
}

// trustedAuthor reads one entry of the dict.
func trustedAuthor(key, value starlark.Value) (string, int64, error) {
	login, ok := starlark.AsString(key)
	if !ok || !model.ValidLogin(login) {
		return "", 0, fmt.Errorf("%s is no login: write one exact login, with no @, no space and no wildcard", key.String())
	}

	whole, ok := value.(starlark.Int)
	if !ok {
		return "", 0, fmt.Errorf("the login %q has %s, and its account number must be a whole number from 1", login, describe(value))
	}

	number, ok := whole.Int64()
	if !ok || number < 1 {
		return "", 0, fmt.Errorf("the login %q has the account number %s, want a whole number from 1", login, whole.String())
	}

	return login, number, nil
}

// oneAccountSystem refuses trusted_authors on a project whose adapters read no author by account, and on one whose adapters read the accounts of two systems:
// there, one login and one number can name two different people.
func oneAccountSystem(raw rawProject, names adapters) error {
	if len(raw.TrustedAuthors) == 0 {
		return nil
	}

	systems := names.union(func(entry *Entry) []string { return []string{entry.Accounts} })
	delete(systems, "")

	switch len(systems) {
	case 0:
		return refuseAt(raw.At, "`trusted_authors` is set, and the adapters of the project (%s) read no author by account. Remove `trusted_authors`, or name a forge that has accounts.", names)
	case 1:
		return nil
	}

	return refuseAt(raw.At, "`trusted_authors` is set, and the adapters of the project (%s) read the accounts of two systems (%s and %s). One login and one number can name two people there. Remove `trusted_authors`, or keep the items and the pull requests on one system.",
		names, slices.Sorted(maps.Keys(systems))[0], slices.Sorted(maps.Keys(systems))[1])
}

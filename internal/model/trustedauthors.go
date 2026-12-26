package model

import "regexp"

// AccountFields is the GraphQL selection of an author: the login, and the number of an account that is a person or a bot.
const AccountFields = "login ... on User{databaseId} ... on Bot{databaseId}"

// loginForm is the form of a login on GitHub and Forgejo, with the [bot] that GitHub puts after the name of a bot.
var loginForm = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]{0,99}(\[bot\])?$`)

// ValidLogin reports whether text has the form of a login, so it holds no space, no @ and no wildcard.
func ValidLogin(text string) bool { return loginForm.MatchString(text) }

// Known reports whether the account has a login and a number that a project can list.
func (a Account) Known() bool { return a.ID > 0 && ValidLogin(a.Login) }

// TrustedAuthors is the accounts whose items count as the owner's: the number of each account by its login, as the project file writes it.
type TrustedAuthors map[string]int64

// Lists reports whether the project lists the account. The login and the number must both agree with one entry. An account with no login or no number is never listed.
func (t TrustedAuthors) Lists(account Account) bool {
	if !account.Known() {
		return false
	}

	number, found := t.NumberOf(account.Login)

	return found && number == account.ID
}

// NumberOf returns the number that the list gives the login. The case of the letters does not count.
func (t TrustedAuthors) NumberOf(login string) (int64, bool) {
	for name, number := range t {
		if LoginKey(name) == LoginKey(login) {
			return number, true
		}
	}

	return 0, false
}

// LoginOf returns the login that the list gives the number, or an empty text.
func (t TrustedAuthors) LoginOf(number int64) string {
	for name, listed := range t {
		if listed == number {
			return name
		}
	}

	return ""
}

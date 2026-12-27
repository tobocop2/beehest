package flow

import (
	"fmt"

	"github.com/tobocop2/beehest/internal/model"
)

// writtenBy is the author in a refusal: the association, and the login and the number of an account that a project can list.
// A login is text that another account chose, so one that has not the form of a login is left out.
func writtenBy(author model.Authored) string {
	if !author.Account.Known() {
		return string(author.Association)
	}

	return fmt.Sprintf("%s, login %s, account number %d", author.Association, author.Account.Login, author.Account.ID)
}

// listHint says how the user makes the items of the account count as their own: the setting, the file and the text to copy.
// When the project lists only the login or only the number of the account, it says which of the two changed. An account that a project cannot list gives an empty text.
func (e *Engine) listHint(project string, who model.Account) string {
	if !who.Known() {
		return ""
	}

	list, file := e.facts(project).TrustedAuthors, "projects/"+project+".star in the config folder"

	if number, found := list.NumberOf(who.Login); found {
		return fmt.Sprintf(". trusted_authors in %s lists the login %s with the account number %d, and this account has the number %d. A login can go to another person, so find out who holds it now before you change the number",
			file, who.Login, number, who.ID)
	}

	if login := list.LoginOf(who.ID); login != "" {
		return fmt.Sprintf(". trusted_authors in %s lists the account number %d with the login %s, and the login of this account is %s. If the account has a new login, write the new login there", file, who.ID, login, who.Login)
	}

	return fmt.Sprintf(". If %s is your own account, or one that you trust as you trust yourself, %s %s", who.Login, newEntry(list, who), file)
}

// newEntry is the change of the project file that lists the account: the whole setting when the project has none, or one more entry.
func newEntry(list model.TrustedAuthors, who model.Account) string {
	if len(list) == 0 {
		return fmt.Sprintf("set trusted_authors = {%q: %d} in", who.Login, who.ID)
	}

	return fmt.Sprintf("add %q: %d to trusted_authors in", who.Login, who.ID)
}

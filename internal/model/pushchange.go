package model

// PushAsk is one push of the commit Head to Branch. Expect is its lease, or empty for none. Bases are the base branches of the run: a commit that one of them holds is not lost when it leaves Branch.
type PushAsk struct {
	Branch string
	Head   string
	Expect string
	Bases  []string
}

// PushChange is what a push changes on its branch. Old is the commit that it replaces, or empty for a new branch. Made are the commits that it adds to the remote and that its run made.
// Lost are the commits of Old that the branch no longer holds. Both lists start with the newest commit.
type PushChange struct {
	Old  string
	Made []string
	Lost []string
}

package flow

// gitFolders reads and keeps the git folder outside the folder of an item of a project with no repository. GitFolder returns "" for a folder that has none.
type gitFolders interface {
	GitFolder(project, item string) string
	KeepGitFolder(project, item, folder string)
}

// withGitFolder returns in with the git folder of the item, read before the first step of the run. An input that has one keeps it, so a later pass, a fork and
// a restart of a run read no file that a step wrote. A project with a repository has none.
func (in ItemInput) withGitFolder(folders gitFolders, repository func(project string) bool) ItemInput {
	if in.GitFolder != nil || folders == nil || repository == nil || repository(in.Project) {
		return in
	}

	folder := folders.GitFolder(in.Project, in.Item)
	in.GitFolder = &folder

	return in
}

// keepGitFolder gives the git folder of the run to the git of the engine. A run of an earlier build has none, and the git of the engine reads it once.
func (e *Engine) keepGitFolder(in ItemInput) {
	if in.GitFolder != nil && e.deps.GitFolders != nil {
		e.deps.GitFolders.KeepGitFolder(in.Project, in.Item, *in.GitFolder)
	}
}

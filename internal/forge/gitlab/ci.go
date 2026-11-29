package gitlab

import (
	"context"
	"slices"
	"strings"

	"github.com/tobocop2/beehest/internal/model"
)

// externalCI marks a ci_config_path whose file lives in another project: path@group/project.
const externalCI = "@"

// tokenAnswer is the read of the token that glab uses.
type tokenAnswer struct {
	Scopes []string `json:"scopes"`
}

// pushRule is the push rule of a project. A file name rule can refuse a push of a CI file.
type pushRule struct {
	FileNameRegex string `json:"file_name_regex"`
}

// role is the highest role of the account in the project, through the project or its group.
func (p permissions) role() int {
	best := 0

	for _, one := range []*accessLevel{p.Project, p.Group} {
		if one != nil {
			best = max(best, one.AccessLevel)
		}
	}

	return best
}

// CanWriteCI answers whether the token that glab uses can change the CI file of the project. It is no when the file lives in another project, or when the token cannot push.
// It is unknown when the token shows no scope or when a push rule has a file name rule, which can refuse the file. Any read that fails is an error.
func (f *Forge) CanWriteCI(ctx context.Context) (model.CIWrite, error) {
	answer, err := f.getProject(ctx)
	if err != nil {
		return model.CIWriteUnknown, refuse(err, "cannot read the CI file path of %s", f.repo)
	}

	if strings.Contains(answer.CIConfigPath, externalCI) {
		return model.CIWriteNo, nil
	}

	token, err := read[tokenAnswer](ctx, f, "personal_access_tokens/self")
	if err != nil {
		return model.CIWriteUnknown, refuse(err, "cannot read the scopes of the token")
	}

	rule, err := f.pushRule(ctx)
	if err != nil {
		return model.CIWriteUnknown, err
	}

	return decideCI(answer.Permissions.role(), token.Scopes, rule), nil
}

// pushRule reads the push rule of the project. A project with no rule, and an edition without push rules, answer 404, which is no rule.
func (f *Forge) pushRule(ctx context.Context) (pushRule, error) {
	rule, err := read[pushRule](ctx, f, f.projectPath("/push_rule"))
	if isStatus(err, httpGone) {
		return pushRule{}, nil
	}

	if err != nil {
		return pushRule{}, refuse(err, "cannot read the push rule of %s", f.repo)
	}

	return *rule, nil
}

// decideCI is the answer from the role, the scopes and the push rule.
func decideCI(role int, scopes []string, rule pushRule) model.CIWrite {
	pushes := slices.Contains(scopes, "api") || slices.Contains(scopes, "write_repository")

	switch {
	case len(scopes) == 0 || rule.FileNameRegex != "":
		return model.CIWriteUnknown
	case pushes && role >= levelDeveloper:
		return model.CIWriteYes
	}

	return model.CIWriteNo
}

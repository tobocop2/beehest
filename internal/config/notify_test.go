package config_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
)

const withNotify = localProject + `, notify = ["ntfy", "publish", "beehest"]`

func TestNotify_AListLoadsIntoTheProject(t *testing.T) {
	t.Parallel()

	project, problems := loadProjectText(t, call(localProject+`, notify = ["ntfy", "publish", "beehest"]`))

	require.Empty(t, problems)
	require.Equal(t, []string{"ntfy", "publish", "beehest"}, project.Notify)
}

func TestNotify_AnUnsetNotifyLoadsAsNone(t *testing.T) {
	t.Parallel()

	project, problems := loadProjectText(t, call(localProject))

	require.Empty(t, problems)
	require.Empty(t, project.Notify)
}

func TestNotify_ARefusedValueNamesTheKeyAndTheFix(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		value string
		want  string
	}{
		{"text", `"ntfy publish beehest"`, "list of strings"},
		{"a list with a number", `["ntfy", 3]`, "list of strings"},
		{"an empty list", `[]`, "`notify` is an empty list"},
		{"an empty program", `["", "x"]`, "`notify` names an empty program"},
		{"a blank program", `["  ", "x"]`, "`notify` names an empty program"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, problems := loadProjectText(t, call(localProject+`, notify = `+tt.value))

			require.NotEmpty(t, problems)
			require.NotContains(t, problems.Error(), "unexpected keyword")
			require.Contains(t, problems.Error(), "notify")
			require.Contains(t, problems.Error(), tt.want)
		})
	}
}

func TestNotifyTimeout_ADurationLoadsIntoTheProjectAndAnUnsetKeyGivesThirtySeconds(t *testing.T) {
	t.Parallel()

	project, problems := loadProjectText(t, call(withNotify+`, notify_timeout = "2m"`))
	require.Empty(t, problems)
	require.Equal(t, 2*time.Minute, project.NotifyTimeout)

	project, problems = loadProjectText(t, call(localProject))
	require.Empty(t, problems)
	require.Equal(t, config.DefaultNotifyTimeout, project.NotifyTimeout)
	require.Equal(t, 30*time.Second, project.NotifyTimeout)
}

func TestNotifyTimeout_ARefusedValueNamesTheKeyAndTheRange(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct{ value, want string }{
		"not a duration": {`"soon"`, "1s to 10m"}, "zero": {`"0s"`, "1s to 10m"}, "below the range": {`"500ms"`, "1s to 10m"}, "above the range": {`"11m"`, "1s to 10m"},
		"negative": {`"-5s"`, "1s to 10m"}, "empty": {`""`, "1s to 10m"}, "a number": {`30`, "got int, want string"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, problems := loadProjectText(t, call(withNotify+`, notify_timeout = `+test.value))

			require.NotEmpty(t, problems)
			require.NotContains(t, problems.Error(), "unexpected keyword")
			require.Contains(t, problems.Error(), "notify_timeout")
			require.Contains(t, problems.Error(), test.want)
		})
	}
}

func TestNotifyTimeout_ALimitWithNoNotifyCommandIsRefusedAndNamesBothKeys(t *testing.T) {
	t.Parallel()

	_, problems := loadProjectText(t, call(localProject+`, notify_timeout = "30s"`))

	require.NotEmpty(t, problems)
	require.Contains(t, problems.Error(), "`notify_timeout` is set, and `notify` is not")
	require.Contains(t, problems.Error(), "Set `notify`")
}

func TestNotifyTimeout_TheRangeEndsAreAccepted(t *testing.T) {
	t.Parallel()

	for name, value := range map[string]string{"lowest": "1s", "highest": "10m"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, problems := loadProjectText(t, call(withNotify+`, notify_timeout = "`+value+`"`))
			require.Empty(t, problems)
		})
	}
}

package flow

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNeedsCode_NamesTheFileOfTheRepositoryThatTheProgramNeeds(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		words []string
		file  string
	}{
		"a script of a shell":           {[]string{"sh", "scripts/m.sh", "origin/main"}, "scripts/m.sh"},
		"a script in the first folder":  {[]string{"/bin/bash", "m.sh"}, "m.sh"},
		"a relative program":            {[]string{"scripts/m.sh"}, "scripts/m.sh"},
		"a later word below the folder": {[]string{"node", "--test", "./m.js"}, "./m.js"},
		"a word above the folder":       {[]string{"cat", "../x"}, "../x"},
		"an absolute script":            {[]string{"sh", "/opt/m.sh"}, ""},
		"an absolute program":           {[]string{"/opt/m"}, ""},
		"the text of a shell":           {[]string{"sh", "-c", "echo scripts/m.sh"}, ""},
		"a program on the PATH":         {[]string{"clean-lane", "12"}, ""},
		"a branch as an argument":       {[]string{"mutate", "origin/main"}, ""},
		"a shell with no argument":      {[]string{"sh"}, ""},
		"no words":                      {nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, test.file, repositoryFile(test.words))

			err := needsCode(test.words)
			if test.file == "" {
				require.NoError(t, err)

				return
			}

			require.ErrorIs(t, err, errNoCode)
			assert.ErrorContains(t, err, "it needs the file "+test.file+". For a command, add at = <the result of gate>.head")
		})
	}
}

func TestDryRun_ACommandThatNeedsAFileOfTheRepositoryIsRefusedOnARemoteBuildHostBeforeAnAgentStarts(t *testing.T) {
	t.Parallel()

	const agentAfter = "\nagent(model = \"m\", prompt = \"p.md\", name = \"a\")\n"

	for name, test := range map[string]struct {
		call    string
		remote  bool
		refused bool
	}{
		"a remote host and no commit":    {`command(run = ["sh", "m.sh"], host = "build")`, true, true},
		"an error that the call returns": {`command(run = ["sh", "m.sh"], host = "build", failure = "return")`, true, true},
		"a call with retries":            {`command(run = ["sh", "m.sh"], host = "build", retries = 2, failure = "return")`, true, true},
		"a program gate on a host":       {`gate(run = ["sh", "m.sh"], host = "build")`, true, true},
		"the head of a gate":             {`command(run = ["sh", "m.sh"], host = "build", at = g.head)`, true, false},
		"a program that needs no file":   {`command(run = ["clean", "12"], host = "build")`, true, false},
		"a command in the item folder":   {`command(run = ["sh", "m.sh"])`, true, false},
		"a project that builds here":     {`command(run = ["sh", "m.sh"], host = "build")`, false, false},
		"an absolute path on the remote": {`command(run = ["sh", "/opt/m.sh"], host = "build")`, true, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var out bytes.Buffer

			file := dryFileWithPrompt(t, bodyFlow("g = gate(name = \"g\")\n"+test.call+agentAfter))
			err := DryRun(t.Context(), flowModules(), file, "12", map[string]string{}, &out, WithRemoteBuildHost(test.remote))

			if !test.refused {
				require.NoError(t, err, out.String())
				assert.Contains(t, out.String(), "agent:a", "control: the walk goes on to the agent")

				return
			}

			require.ErrorContains(t, err, "a program on a build host gets no code, and it needs the file m.sh")
			assert.NotContains(t, out.String(), "agent:a")
		})
	}
}

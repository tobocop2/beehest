package host_test

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
	"github.com/tobocop2/beehest/internal/host"
)

// closeUntilCleanup takes every permission from the path until the test ends.
func closeUntilCleanup(t *testing.T, path string) {
	t.Helper()

	info, err := os.Stat(path)
	require.NoError(t, err)
	require.NoError(t, os.Chmod(path, 0o000))
	t.Cleanup(func() {
		if info.IsDir() {
			assert.NoError(t, exectest.ChmodFolder(path, 0o700))
		} else {
			assert.NoError(t, os.Chmod(path, 0o400))
		}
	})
}

func TestBankAfterJob_WritesNoWarningForACommitThatCannotBeRead(t *testing.T) { //nolint:paralleltest // sets the git environment
	if os.Geteuid() == 0 {
		t.Skip("root reads every file")
	}

	loose := func(t *testing.T, clone, tip string) string {
		t.Helper()

		return filepath.Join(clone, ".git", "objects", tip[:2], tip[2:])
	}

	for name, spoil := range map[string]func(t *testing.T, root, clone, tip string){ //nolint:paralleltest // each subtest sets the git environment
		"an object": func(t *testing.T, _, clone, tip string) {
			t.Helper()
			closeUntilCleanup(t, loose(t, clone, tip))
		},
		"the folder of an object": func(t *testing.T, _, clone, tip string) {
			t.Helper()
			closeUntilCleanup(t, filepath.Dir(loose(t, clone, tip)))
		},
		"a pack": func(t *testing.T, _, clone, _ string) {
			t.Helper()
			git(t, clone, "gc", "-q")

			packs, err := filepath.Glob(filepath.Join(clone, ".git", "objects", "pack", "*.pack"))
			require.NoError(t, err)
			require.NotEmpty(t, packs)
			closeUntilCleanup(t, packs[0])
		},
		"the folder above the clone": func(t *testing.T, _, clone, _ string) {
			t.Helper()
			closeUntilCleanup(t, filepath.Dir(clone))
		},
	} {
		t.Run(name, func(t *testing.T) {
			isolate(t)

			root, _, clone, tip := killedJob(t)
			log, warn := warnings()
			breaks := atSecondList(func() { spoil(t, root, clone, tip) })

			// A look that cannot read the clone can refuse. Only the warning counts here.
			if err := host.BankAfterJob(t.Context(), tool("git"), breaks, tool("sh"), root, "", warn); err != nil {
				t.Log(err)
			}

			assert.Empty(t, log.String())
		})
	}
}

// git can open a damaged object and cannot read the commit from it. That is no proof that the commit is not there.
func TestBankAfterJob_WritesNoWarningForADamagedObject(t *testing.T) { //nolint:paralleltest // sets the git environment
	for name, bytesOfObject := range map[string]string{"garbage": "not a git object", "empty": ""} { //nolint:paralleltest // each subtest sets the git environment
		t.Run(name, func(t *testing.T) {
			isolate(t)

			root, _, clone, tip := killedJob(t)
			object := filepath.Join(clone, ".git", "objects", tip[:2], tip[2:])
			log, warn := warnings()
			damage := atSecondList(func() {
				// git writes an object with no write permission.
				require.NoError(t, os.Remove(object))
				require.NoError(t, os.WriteFile(object, []byte(bytesOfObject), 0o600))
			})

			// A look that cannot read the clone can refuse. Only the warning counts here.
			if err := host.BankAfterJob(t.Context(), tool("git"), damage, tool("sh"), root, "", warn); err != nil {
				t.Log(err)
			}

			assert.Empty(t, log.String())
		})
	}
}

func TestBankAfterJob_WarnsOfALostCommitInACloneThatBorrowsFromAFolderWithLettersOutsideASCII(t *testing.T) { //nolint:paralleltest // sets the git environment
	isolate(t)

	root, _, clone, first := killedJob(t)
	lender := filepath.Join(t.TempDir(), "w\u00fc")
	git(t, t.TempDir(), "init", "-q", "--bare", lender)
	require.NoError(t, os.WriteFile(filepath.Join(clone, ".git", "objects", "info", "alternates"), []byte(filepath.Join(lender, "objects")+"\n"), 0o600))
	git(t, clone, "checkout", "-q", "--orphan", "zzz")
	commit(t, clone, "stays")
	remoteOf(t, clone, originURL+".other")

	log, warn := warnings()
	gone := atSecondList(func() { prune(t, clone) })

	// The commit that stays has no remote, so the bank refuses.
	require.ErrorIs(t, host.BankAfterJob(t.Context(), tool("git"), gone, tool("sh"), root, "", warn), host.ErrUnbanked)

	assert.Contains(t, log.String(), "no remote of its repository gives it back")
	assert.Contains(t, log.String(), "commit="+first)
}

func TestBankAfterJob_AFetchThatFailsIsNoAnswerOfTheRemote(t *testing.T) { //nolint:paralleltest // sets the git environment
	isolate(t)

	root, folder, clone, _ := killedJob(t)
	remoteOf(t, clone, originURL+".other")

	// The fetch fails as it does on a full disk, while the remote still answers every other question.
	full := withPrelude{`git() { case " $* " in *" fetch "*) echo "fatal: failed to write: No space left on device" >&2; return 128 ;; esac; command git "$@"; }; `}
	log := &bytes.Buffer{}
	warn := host.WithLostWarnings(full, slog.New(slog.NewTextHandler(log, nil)))
	between := atSecondList(func() { require.NoError(t, os.RemoveAll(folder)) })

	require.NoError(t, host.BankAfterJob(t.Context(), tool("git"), between, tool("sh"), root, "", warn))

	assert.Contains(t, log.String(), "could not be asked")
	assert.NotContains(t, log.String(), "no remote of its repository gives it back")
}

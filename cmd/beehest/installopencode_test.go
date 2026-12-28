package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/exectest"
)

// The installer checks the platform before it downloads. This uname answers as a linux amd64 machine, so the test reaches the check of the digest on every machine.
const fakeUname = "#!/bin/sh\ncase \"$1\" in -s) echo Linux ;; -m) echo x86_64 ;; esac\n"

// The curl of the test copies the archive of the test to the path that -o names, and records that it ran.
const fakeCurl = `#!/bin/sh
while [ "$#" -gt 0 ]; do
	if [ "$1" = -o ]; then out=$2; fi
	shift
done
cp "$ARCHIVE" "$out"
echo ran > "$CURL_MARKER"
`

// validArchive returns a gzip tar archive that holds a working opencode program. The archive is whole and the program runs, so only the check of the digest can refuse it.
func validArchive(t *testing.T) []byte {
	t.Helper()

	program := []byte("#!/bin/sh\necho 1.19.5\n")

	var raw bytes.Buffer

	zipped := gzip.NewWriter(&raw)
	archive := tar.NewWriter(zipped)

	require.NoError(t, archive.WriteHeader(&tar.Header{Name: "opencode", Mode: 0o755, Size: int64(len(program))}))
	_, err := archive.Write(program)
	require.NoError(t, err)
	require.NoError(t, archive.Close())
	require.NoError(t, zipped.Close())

	return raw.Bytes()
}

func TestInstallOpenCode_AWholeArchiveWithAWrongDigestIsRefusedAndNoBinaryIsInstalled(t *testing.T) {
	t.Parallel()

	tools, folder, marker := t.TempDir(), filepath.Join(t.TempDir(), "bin"), filepath.Join(t.TempDir(), "curl-ran")
	archive := filepath.Join(t.TempDir(), "opencode-linux-x64.tar.gz")
	require.NoError(t, os.WriteFile(archive, validArchive(t), 0o600))
	require.NoError(t, exectest.Write(filepath.Join(tools, "uname"), fakeUname))
	require.NoError(t, exectest.Write(filepath.Join(tools, "curl"), fakeCurl))

	command := exec.CommandContext(t.Context(), "sh", flowRepoPath(t, "scripts", "install-opencode.sh"), folder) //nolint:gosec // G204: the arguments are constants and temporary folders of this test
	command.Env = []string{"PATH=" + tools + ":/usr/bin:/bin", "CURL_MARKER=" + marker, "ARCHIVE=" + archive}

	out, err := command.CombinedOutput()

	require.Error(t, err, string(out))
	assert.Contains(t, string(out), "checksum of opencode-linux-x64.tar.gz", "the installer stops at the check of the digest, not at the platform")
	assert.FileExists(t, marker, "the installer downloaded the archive: the refusal comes after the download")

	_, statErr := os.Stat(filepath.Join(folder, "opencode"))
	assert.ErrorIs(t, statErr, os.ErrNotExist, "no binary is installed")
}

func TestInstallOpenCode_TheRealToolsTargetRunsTheOpenCodeTestsOnTheInstalled2xToo(t *testing.T) {
	t.Parallel()

	dry := exec.CommandContext(t.Context(), "make", "-n", "-C", filepath.Dir(makefile(t)), "REAL_TOOLS_DIR=/tools", "GO_INSTALL_DIR=/go", "test-real-tools") //nolint:gosec // G204: the folder is the root of this repository
	dry.Env = []string{"PATH=/usr/bin:/bin:/usr/local/bin", "HOME=" + t.TempDir()}

	out, err := dry.CombinedOutput()

	require.NoError(t, err, string(out))
	assert.Regexp(t, `(?m)^PATH="/tools:\$PATH" BEEHEST_REAL_TOOLS=1 .*-run '\^TestReal\(OpenCode\|Gemini\)_' `, string(out), "the run on 1.x")
	assert.Regexp(t, `(?m)^PATH="/tools/opencode2:/tools:\$PATH" BEEHEST_REAL_TOOLS=1 BEEHEST_OPENCODE_2=1 .*-run '\^TestRealOpenCode_' `, string(out), "the run on 2.x")
}

// The sha256sum of the test answers the digest of the 1.x archive for every file, so the 1.x install passes and the check of the 2.x archive refuses.
const fakeSHA256 = "#!/bin/sh\necho \"588310a336fa3b9df36b3f0225b26f679d453efaad0cf3d66c3651ef3ec1647a  $1\"\n"

func TestInstallOpenCode_AWrongDigestOfThe2xArchiveInstallsNo2xBinary(t *testing.T) {
	t.Parallel()

	tools, folder, marker := t.TempDir(), filepath.Join(t.TempDir(), "bin"), filepath.Join(t.TempDir(), "curl-ran")
	archive := filepath.Join(t.TempDir(), "opencode-linux-x64.tar.gz")
	require.NoError(t, os.WriteFile(archive, validArchive(t), 0o600))
	require.NoError(t, exectest.Write(filepath.Join(tools, "uname"), fakeUname))
	require.NoError(t, exectest.Write(filepath.Join(tools, "curl"), fakeCurl))
	require.NoError(t, exectest.Write(filepath.Join(tools, "sha256sum"), fakeSHA256))

	command := exec.CommandContext(t.Context(), "sh", flowRepoPath(t, "scripts", "install-opencode.sh"), folder) //nolint:gosec // G204: the arguments are constants and temporary folders of this test
	command.Env = []string{"PATH=" + tools + ":/usr/bin:/bin", "CURL_MARKER=" + marker, "ARCHIVE=" + archive}

	out, err := command.CombinedOutput()

	require.Error(t, err, string(out))
	assert.Contains(t, string(out), "opencode-linux-x64.tar.gz "+pinnedOpenCode2+" does not match", "the installer stops at the digest of the 2.x archive")
	assert.FileExists(t, filepath.Join(folder, "opencode"), "the 1.x install came first")
	assert.NoFileExists(t, filepath.Join(folder, "opencode2", "opencode"), "no 2.x binary is installed")
}

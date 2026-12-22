package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/config"
	"github.com/tobocop2/beehest/internal/host"
	"github.com/tobocop2/beehest/internal/host/program"
	"github.com/tobocop2/beehest/internal/model"
)

// A project names a credential-free cluster for foreign items beside its own default host. Each assertion message starts with its row id.

const foreignTail = `repo = "o/n", forge = "github", base_branch = "main", gate = "make check", test_report = "r.xml"`

// foreignBox is the credential-free container. ownBox is a credentialed ssh host for the own items.
const (
	foreignBox = `host(provider = "ssh", disk_floor_gb = 20, credentials = "none", ssh = ssh(address = "127.0.0.1", user = "jobs", port = 52222, work_root = "/home/jobs/work"))`
	ownBox     = `host(provider = "ssh", disk_floor_gb = 20, ssh = ssh(address = "127.0.0.1", user = "owner", work_root = "/srv/work"))`
)

// admitForeign runs the admission check of a foreign item on the loaded project with the real wiring, and a credential check that records each cluster
// it checks and refuses the cluster named refused.
func admitForeign(t *testing.T, project config.Project, refused string) ([]string, error) {
	t.Helper()

	var checked []string

	table := newAdapters(nil, nil, nil)
	table.hosts = map[model.HostProvider]hostAdapter{
		"ssh": {build: func(p model.Project) (host.Host, error) {
			return checkedHost{cluster: p.BuildHost, refused: refused, checked: &checked}, nil
		}},
	}

	cfg := config.Config{Projects: map[string]config.Project{"p": project}}
	err := program.NoneHostsOf(cfg, table.checkHosts)(t.Context(), "p")

	return checked, err
}

func TestForeignHost_RowsThatMustChange(t *testing.T) {
	t.Parallel()

	t.Run("R1_own_default_local_with_a_box_cluster_loads", func(t *testing.T) {
		t.Parallel()

		project, problems := loadHostProject(t, foreignTail+`, build_host = ["local", "box"], host = {"box": `+foreignBox+`}`)

		require.Empty(t, problems, "R1: a project with the default local and a box cluster with its own block must load")
		assert.Equal(t, "local", project.BuildHost, "R1: the default host of an own run stays local")
		assert.Equal(t, []string{"local", "box"}, project.DeclaredHosts(), "R1: both clusters are declared")
	})

	t.Run("R2_foreign_item_admitted_by_the_box_cluster_while_the_default_is_local", func(t *testing.T) {
		t.Parallel()

		project, problems := loadHostProject(t, foreignTail+`, build_host = ["local", "box"], host = {"box": `+foreignBox+`}`)
		require.Empty(t, problems, "R2: the project of row R1 must load before its admission is read")

		checked, err := admitForeign(t, project, "")
		require.NoError(t, err, "R2: a foreign item is admitted because the project declares a credential-free cluster")
		assert.Equal(t, []string{"box"}, checked, "R2: only the credential-free cluster is checked")
	})

	t.Run("R3_two_remote_clusters_with_their_own_blocks_load", func(t *testing.T) {
		t.Parallel()

		project, problems := loadHostProject(t, foreignTail+`, build_host = ["own", "box"], host = {"own": `+ownBox+`, "box": `+foreignBox+`}`)

		require.Empty(t, problems, "R3: two clusters with a block each must load")
		assert.Equal(t, "own", project.BuildHost, "R3: the default host of an own run is the first cluster")
	})

	t.Run("R4_foreign_item_admitted_when_one_of_two_remote_clusters_is_credential_free", func(t *testing.T) {
		t.Parallel()

		project, problems := loadHostProject(t, foreignTail+`, build_host = ["own", "box"], host = {"own": `+ownBox+`, "box": `+foreignBox+`}`)
		require.Empty(t, problems, "R4: the project of row R3 must load before its admission is read")

		checked, err := admitForeign(t, project, "")
		require.NoError(t, err, "R4: a foreign item is admitted because one cluster is credential-free")
		assert.Equal(t, []string{"box"}, checked, "R4: the credentialed cluster is not checked as credential-free")
	})
}

func TestForeignHost_RowsThatMustNotMove(t *testing.T) {
	t.Parallel()

	t.Run("G1_one_box_host_admits_a_foreign_item", func(t *testing.T) {
		t.Parallel()

		project, problems := loadHostProject(t, foreignTail+`, build_host = "box", host = `+foreignBox)
		require.Empty(t, problems, "G1: one credential-free host loads")
		assert.Equal(t, "box", project.BuildHost, "G1: the box is the default host")

		checked, err := admitForeign(t, project, "")
		require.NoError(t, err, "G1: a foreign item is admitted")
		assert.Equal(t, []string{"box"}, checked, "G1: the box is checked")
	})

	t.Run("G2_control_the_check_bites_on_the_box", func(t *testing.T) {
		t.Parallel()

		project, problems := loadHostProject(t, foreignTail+`, build_host = "box", host = `+foreignBox)
		require.Empty(t, problems, "G2: one credential-free host loads")

		_, err := admitForeign(t, project, "box")
		require.ErrorContains(t, err, "gets the SSH agent", "G2: a box that fails its check refuses the foreign item")
	})

	t.Run("G3_local_only_refuses_a_foreign_item", func(t *testing.T) {
		t.Parallel()

		project, problems := loadHostProject(t, foreignTail+`, build_host = "local"`)
		require.Empty(t, problems, "G3: a local project loads")

		_, err := admitForeign(t, project, "")
		require.ErrorIs(t, err, program.ErrNoNoneHost, "G3: a foreign item is refused")
	})

	t.Run("G4_shared_credentialed_block_refuses_a_foreign_item", func(t *testing.T) {
		t.Parallel()

		project, problems := loadHostProject(t, foreignTail+`, build_host = ["own", "box"], host = `+ownBox)
		require.Empty(t, problems, "G4: two clusters on one block load")
		assert.Equal(t, []string{"own", "box"}, project.DeclaredHosts(), "G4: both clusters are declared")

		_, err := admitForeign(t, project, "")
		require.ErrorIs(t, err, program.ErrNoNoneHost, "G4: no cluster is credential-free, so a foreign item is refused")
	})

	t.Run("G5_shared_credential_free_block_checks_every_cluster", func(t *testing.T) {
		t.Parallel()

		project, problems := loadHostProject(t, foreignTail+`, build_host = ["box", "box-b"], host = `+foreignBox)
		require.Empty(t, problems, "G5: two clusters on one credential-free block load")

		checked, err := admitForeign(t, project, "")
		require.NoError(t, err, "G5: a foreign item is admitted")
		assert.Equal(t, []string{"box", "box-b"}, checked, "G5: every cluster of the block is checked")

		_, err = admitForeign(t, project, "box-b")
		require.ErrorContains(t, err, "gets the SSH agent", "G5: a second cluster that fails its check refuses the foreign item")
	})

	t.Run("G6_local_with_one_shared_block_stays_refused", func(t *testing.T) {
		t.Parallel()

		_, problems := loadHostProject(t, foreignTail+`, build_host = ["local", "box"], host = `+foreignBox)
		require.NotEmpty(t, problems, "G6: one shared block cannot serve local and a cluster")
		require.ErrorContains(t, problems[0], `lists "local" with other hosts`, "G6: the refusal names local")
	})

	t.Run("G7_a_block_for_an_undeclared_cluster_is_refused", func(t *testing.T) {
		t.Parallel()

		_, problems := loadHostProject(t, foreignTail+`, build_host = ["local", "box"], host = {"other": `+foreignBox+`}`)
		require.NotEmpty(t, problems, "G7: a block whose cluster build_host does not list is refused")
	})
}

func TestForeignHost_ThisMachineNeverAdmitsAForeignItem(t *testing.T) {
	t.Parallel()

	const hereBlock = `host(disk_floor_gb = 1, slots = {"mutation": 1})`

	for name, hosts := range map[string]string{
		"no host block":                             `build_host = "local"`,
		"a block of this machine":                   `build_host = "local", host = ` + hereBlock,
		"a block of this machine beside own":        `build_host = ["local", "own"], host = {"local": ` + hereBlock + `, "own": ` + ownBox + `}`,
		"no block of this machine, and one for own": `build_host = ["local", "own"], host = {"own": ` + ownBox + `}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			project, problems := loadHostProject(t, foreignTail+", "+hosts)
			require.Empty(t, problems)

			checked, err := admitForeign(t, project, "")

			require.ErrorIs(t, err, program.ErrNoNoneHost, "host jobs of an own item run here, and a foreign item is refused")
			assert.Empty(t, checked, "the refusal needs no check of a host")
			assert.Empty(t, project.FreeHost(), "a foreign run has no host to be pinned to")
		})
	}

	t.Run("beside box, a foreign item goes to box", func(t *testing.T) {
		t.Parallel()

		project, problems := loadHostProject(t, foreignTail+`, build_host = ["local", "box"], host = {"local": `+hereBlock+`, "box": `+foreignBox+`}`)
		require.Empty(t, problems)

		_, err := admitForeign(t, project, "")

		require.NoError(t, err)
		assert.Equal(t, "box", project.FreeHost(), "the run is pinned to box and not to the default, local")
		assert.False(t, project.IsFree(config.LocalHost), "a step of the run that names local is refused")
	})
}

func TestForeignHost_TheHostCheckBuildsEachClusterWithItsOwnBlock(t *testing.T) {
	t.Parallel()

	project, problems := loadHostProject(t, foreignTail+`, build_host = ["own", "box"], host = {"own": `+ownBox+`, "box": `+foreignBox+`}`)
	require.Empty(t, problems)

	var built, checked []string

	table := newAdapters(nil, nil, nil)
	table.hosts = map[model.HostProvider]hostAdapter{"ssh": {build: func(p model.Project) (host.Host, error) {
		built = append(built, p.BuildHost+" "+string(p.Host.Credentials))

		return checkedHost{cluster: p.BuildHost, checked: &checked}, nil
	}}}

	require.NoError(t, table.checkHosts(t.Context(), project.Project))
	assert.Equal(t, []string{"own ", "box none"}, built, "each cluster is built with its own block, not with the block of the default")
	assert.Equal(t, []string{"box"}, checked, "the credential-free cluster gets its credential check")
}

func TestForeignHost_EachClusterIsReadWithItsOwnBlock(t *testing.T) {
	t.Parallel()

	project, problems := loadHostProject(t, foreignTail+`, build_host = ["local", "own", "box"], host = {"own": `+ownBox+`, "box": `+foreignBox+`}`)
	require.Empty(t, problems)

	projects := map[string]config.Project{"p": project}

	on, err := slotHost(projects, "p", "box", model.DefaultClass)
	require.NoError(t, err)
	assert.Equal(t, "box", on, "a call on the box takes a slot of the box")

	on, err = slotHost(projects, "p", "", model.DefaultClass)
	require.NoError(t, err)
	assert.Equal(t, config.LocalHost, on, "a call on the default, local, takes a slot of this machine")

	_, err = slotHost(map[string]config.Project{"p": {Project: model.Project{Name: "p", BuildHost: "box"}}}, "p", "", model.DefaultClass)
	require.ErrorIs(t, err, errNoHost, "a cluster with no host block has no slot")

	table := newAdapters(nil, nil, nil)
	table.hosts = map[model.HostProvider]hostAdapter{"ssh": {build: func(model.Project) (host.Host, error) { return plainHost{}, nil }}}

	names := []string{}
	for _, declared := range table.declaredHosts(config.Config{Projects: projects}) {
		names = append(names, declared.Name)
	}

	assert.Equal(t, []string{"box", "own"}, names, "the status lists each cluster with a block, and not local")

	gated, err := projectGate{projects: projects}.onCluster("p", "box")
	require.NoError(t, err)
	require.NotNil(t, gated.Host, "a gate on the box carries the block of the box")
	assert.Equal(t, model.HostCredentialsNone, gated.Host.Credentials)
}

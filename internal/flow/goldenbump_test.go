package flow

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// goldenRecorded keeps the digest of every golden list for each module versions string that a build had. An entry is added when a bump records new lists,
// and an entry that is already there stays as it is. The digest of the build must equal the entry of its own module versions, so a change to a golden list
// with no bump of a module breaks the test, unless the change also rewrites the entry of the current versions, which a review sees in the diff.
// A change behind a patch leaves the base lists alone, so it needs no new entry.
var goldenRecorded = map[string]string{
	"core18.agent15.tracker2.forge6.land9.gate6.host1.round5":    "87c995bf3380115401d3164685d0c9c00a088e12c1c8132d8bb5c513b744b4a9",
	"core18.agent15.tracker2.forge7.land9.gate6.host1.round5":    "600a75b36a1fac86d98d974b8acbfc837447315fabec83a939a2c1dc9f88825e",
	"core18.agent15.tracker2.forge7.land10.gate6.host1.round5":   "600a75b36a1fac86d98d974b8acbfc837447315fabec83a939a2c1dc9f88825e",
	"core18.agent15.tracker2.forge7.land11.gate6.host1.round5":   "600a75b36a1fac86d98d974b8acbfc837447315fabec83a939a2c1dc9f88825e",
	"core18.agent15.tracker2.forge7.land12.gate6.host1.round5":   "600a75b36a1fac86d98d974b8acbfc837447315fabec83a939a2c1dc9f88825e",
	"core19.agent15.tracker2.forge7.land12.gate6.host1.round5":   "600a75b36a1fac86d98d974b8acbfc837447315fabec83a939a2c1dc9f88825e",
	"core19.agent15.tracker2.forge7.land13.gate6.host1.round5":   "600a75b36a1fac86d98d974b8acbfc837447315fabec83a939a2c1dc9f88825e",
	"core19.agent15.tracker3.forge8.land13.gate6.host1.round5":   "d2e27aa5bab908ddda26f2481fd7ce7b9cbf9a743889dfb322edb84b73dfc6a1",
	"core19.agent15.tracker4.forge9.land13.gate6.host1.round6":   "c0437bb0e8c2a569677e50e4dc410a5a99b8c1fe1a579c25ca0d6b9b48550bd6",
	"core20.agent15.tracker4.forge10.land13.gate6.host1.round6":  "b75c8dd18ff96322209c22013bd57d35ad10428f2543b4c9632525c9058a15a3",
	"core20.agent15.tracker4.forge11.land13.gate6.host1.round6":  "ccee5fffb807f08e62bea02ea4b780e1902e4cdfbc361b7e92557aa7fd77ad4a",
	"core20.agent15.tracker4.forge11.land13.gate7.host1.round6":  "a489f6e9f9ac6cdbd5ca5b9cc0e1132df2d38c3ffa67787dd890650ffb9739fb",
	"core20.agent15.tracker4.forge11.land14.gate7.host1.round6":  "3c0c5a833414b40f566fb3e115f34c3fce980b1b00dcd7c9872e7c2edf474be9",
	"core20.agent15.tracker4.forge11.land15.gate7.host1.round7":  "4b1d3887ad5fec4e501bb54d12dbdb340c4abbf4951114ed61fd10f52db2b823",
	"core20.agent16.tracker4.forge11.land15.gate7.host1.round7":  "4b1d3887ad5fec4e501bb54d12dbdb340c4abbf4951114ed61fd10f52db2b823",
	"core20.agent16.tracker4.forge12.land16.gate8.host1.round7":  "e4c8c5b1d7471eabc4b9968b4ff7180bb97d5a2e4e19364835076b998556929e",
	"core20.agent16.tracker4.forge13.land16.gate8.host1.round7":  "e4c8c5b1d7471eabc4b9968b4ff7180bb97d5a2e4e19364835076b998556929e",
	"core20.agent16.tracker4.forge14.land16.gate8.host1.round7":  "03dfbb2ad83735e1f923107a0089dbca2b9b2fd9beb148b79b79257d2e105a02",
	"core21.agent16.tracker4.forge14.land16.gate8.host1.round7":  "03dfbb2ad83735e1f923107a0089dbca2b9b2fd9beb148b79b79257d2e105a02",
	"core22.agent16.tracker4.forge14.land16.gate8.host1.round7":  "03dfbb2ad83735e1f923107a0089dbca2b9b2fd9beb148b79b79257d2e105a02",
	"core21.agent16.tracker5.forge15.land16.gate8.host1.round7":  "03dfbb2ad83735e1f923107a0089dbca2b9b2fd9beb148b79b79257d2e105a02",
	"core22.agent16.tracker5.forge15.land16.gate8.host1.round7":  "03dfbb2ad83735e1f923107a0089dbca2b9b2fd9beb148b79b79257d2e105a02",
	"core21.agent16.tracker6.forge15.land16.gate8.host1.round7":  "b395018523becbe3c2f0d18b8118ec0c01ecec7f48151d7c13bc7620c07d3130",
	"core22.agent16.tracker6.forge15.land16.gate8.host1.round7":  "b395018523becbe3c2f0d18b8118ec0c01ecec7f48151d7c13bc7620c07d3130",
	"core22.agent17.tracker6.forge15.land16.gate8.host1.round7":  "08e9e0dacdbe1f458e0d027d52a3089212b4475a2a241183b770dcc14fe4411f",
	"core22.agent16.tracker6.forge15.land16.gate8.host1.round8":  "c06f60d3fa17841444c94420ca7017514b4febe7d142579a381c9e4df9be598e",
	"core22.agent16.tracker6.forge16.land16.gate8.host1.round7":  "87a593494205469e5cae29f1df7565543b7b7fb6efab873405ae96ca39be3c13",
	"core22.agent16.tracker6.forge16.land16.gate8.host1.round8":  "ea206add5a46828ed00dc7658320564004e44e5c8df46d67cf9f0ceb488f5f7d",
	"core22.agent16.tracker6.forge16.land16.gate8.host1.round9":  "ea206add5a46828ed00dc7658320564004e44e5c8df46d67cf9f0ceb488f5f7d",
	"core22.agent16.tracker6.forge17.land16.gate8.host1.round9":  "ea206add5a46828ed00dc7658320564004e44e5c8df46d67cf9f0ceb488f5f7d",
	"core22.agent17.tracker6.forge17.land16.gate8.host1.round9":  "ff2a85ff334de2b3bc4dac48b6fa5a39b6ce7cea81d675c8ce045f6e6eb59d93",
	"core22.agent17.tracker6.forge18.land16.gate8.host1.round9":  "41736b62091e1e69027e3606a4b13413247c4ff251811ffcf4cbfda3051de6fb",
	"core22.agent18.tracker6.forge18.land16.gate8.host1.round9":  "41736b62091e1e69027e3606a4b13413247c4ff251811ffcf4cbfda3051de6fb",
	"core22.agent19.tracker6.forge18.land16.gate8.host1.round9":  "41736b62091e1e69027e3606a4b13413247c4ff251811ffcf4cbfda3051de6fb",
	"core22.agent19.tracker6.forge18.land16.gate9.host1.round9":  "0598a6cf975093d3cbb89f231c59b89ac977ab279abdc3238b97012a5d15455a",
	"core22.agent19.tracker6.forge18.land16.gate10.host1.round9": "9ea527e6e3e7cbb738476e8bab1ae0ff48a181c8305292cf8ff1318b50618d74",
	"core22.agent19.tracker6.forge19.land16.gate10.host1.round9": "f56f4f0be714a8409392ca68dd62fab237df117b0eb9aa1345eebc2ae5638008",
	"core22.agent19.tracker6.forge20.land16.gate10.host1.round9": "f56f4f0be714a8409392ca68dd62fab237df117b0eb9aa1345eebc2ae5638008",

	// The wait result gained the field `verified`, so the shape list changed under core22 and the entry is rewritten, not bumped. An older record reads the field empty
	// through waitZeros, as it read `answers` when that field was added, and a bump of core would strand every open run that is waiting.
	// The pr_edit and issue_edit steps are new kinds and no old run records them, so the entry is rewritten again and the forge version stays, as for pr_feedback and pr_thread_resolve.
	// The pr_checks step is a new kind and no old run records it, so the entry is rewritten once more and the forge version stays.
	// The push_tag step is a new kind and no old run records it, so the entry is rewritten again and the forge version stays.
	// The pr_fetch step is a new kind and no old run records it, so the entry is rewritten again and the forge version stays.
	// The shape list gained `deferred` for host_up and `branch` for push. The steps already recorded both fields, and only the list of the result fields left them out,
	// so no old run changes and the entry is rewritten, not bumped.
	"core22.agent19.tracker6.forge21.land16.gate10.host1.round10": "e69fcfd05eb62e8d63b975559b14cb5b72aa437705b391d9e756f1dc5f6a8bc7",
	"core23.agent19.tracker6.forge21.land16.gate10.host1.round10": "2e038d3e59a7ed1de00a158a9a91e985805ba412cc6a5176cfae42d81cffa7e1",
	"core22.agent19.tracker6.forge22.land16.gate10.host1.round10": "85ac77b2a7049492861fb50aed1789ce3d4f74cd312ebe3f1fb8c33527dd893a",
	// The ci_sweep step is a new kind and no old run records it, so the entry is rewritten again and the forge version stays.
	"core23.agent19.tracker6.forge22.land16.gate10.host1.round10": "1071f0832ded89fab91d7336202e5cf344bb1b79430b80b1068614f7ef598504",
	"core23.agent19.tracker6.forge22.land17.gate10.host1.round10": "1071f0832ded89fab91d7336202e5cf344bb1b79430b80b1068614f7ef598504",
	// The integration_pull result gained the field `error`. An older record reads it empty, so the entry is rewritten and the forge version stays.
	// The agent result gained the field `uncommitted`. An older record reads it empty, so the entry is rewritten and the agent version stays.
	// The item_create result gained the field `error` too. An older record reads it empty through createZeros, so the entry is rewritten and the tracker version stays.
	"core23.agent19.tracker6.forge23.land17.gate10.host1.round10": "2a86ccc179e66652bf82bab40b892cdb11301631d016d31a43eaf5ef8642715f",
	// The inbox module owns the steps that send and take messages, and a take is one recorded step.
	"core23.agent19.tracker6.forge23.land17.gate10.host1.round10.inbox1": "c0f41c199155d95eb06a188fd7caf0c8ade413afeb1026f49228a0b3b05bcb96",
	// The remote_branch step is a new kind and no old run records it, so the entry is rewritten and the forge version stays.
	// The pr_read result gained the field `head`. An older record reads it empty through prReadZeros, so the entry is rewritten again and the forge version stays.
	"core23.agent19.tracker6.forge23.land18.gate10.host1.round10.inbox1": "acc84d053d3a3c5540d910de8aed70e8b147cb47fe13dbbaa410dd6c49acbec3",
	// The input and the output of an agent run changed, and no golden list holds their fields.
	"core23.agent20.tracker6.forge23.land18.gate10.host1.round10.inbox1": "acc84d053d3a3c5540d910de8aed70e8b147cb47fe13dbbaa410dd6c49acbec3",
	// A run on a fallback records new fields in the input and the output of an agent run and in the login record, and no golden list holds them.
	"core23.agent21.tracker6.forge23.land18.gate10.host1.round10.inbox1": "acc84d053d3a3c5540d910de8aed70e8b147cb47fe13dbbaa410dd6c49acbec3",
	// A wait for a usage cap records a new field in the login record and a new sub-step of an agent call, and no golden list holds them.
	"core23.agent22.tracker6.forge23.land18.gate10.host1.round10.inbox1": "acc84d053d3a3c5540d910de8aed70e8b147cb47fe13dbbaa410dd6c49acbec3",
	// A gate records a rewind of its canceled job, and no golden list holds that step.
	"core23.agent22.tracker6.forge23.land18.gate11.host1.round10.inbox1": "acc84d053d3a3c5540d910de8aed70e8b147cb47fe13dbbaa410dd6c49acbec3",
	// The gate result gained the field `failure`.
	"core23.agent22.tracker6.forge23.land18.gate12.host1.round10.inbox1": "b812a53d0b3171324b3d703718a9a16d6a2cf1def7e2ac502104bb82fce53ef9",
	// run_read records the fields waiting and gave_place, and no golden list holds them.
	"core23.agent22.tracker6.forge23.land18.gate12.host1.round11.inbox1": "b812a53d0b3171324b3d703718a9a16d6a2cf1def7e2ac502104bb82fce53ef9",
	// A push records the head that its lease named, and no golden list holds it.
	"core23.agent22.tracker6.forge24.land18.gate12.host1.round11.inbox1": "b812a53d0b3171324b3d703718a9a16d6a2cf1def7e2ac502104bb82fce53ef9",
}

// goldenDigest is the digest of the base lists, the shapes and the kinds. It covers each golden list of the step tests, not only the lists of goldenFlow.
func goldenDigest() string {
	parts := []string{
		fmt.Sprint(goldenBaseSteps), fmt.Sprint(goldenBaseGateSteps), fmt.Sprint(goldenBaseLostGateSteps),
		fmt.Sprint(goldenLostAskSteps), fmt.Sprint(goldenOneMemberSteps), fmt.Sprint(goldenShapes), fmt.Sprint(goldenKinds), fmt.Sprint(goldenUnionSteps),
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))

	return hex.EncodeToString(sum[:])
}

func TestGoldenLists_AChangeNeedsABumpOfAModuleOrAMarker(t *testing.T) {
	t.Parallel()

	recorded, ok := goldenRecorded[moduleVersions()]

	assert.True(t, ok, "no digest of the golden lists for %s: add the entry %q to goldenRecorded", moduleVersions(), goldenDigest())
	assert.Equal(t, recorded, goldenDigest(), "a golden list changed under the same module versions: put the change behind a patch (a patch adds a marker and leaves the base lists alone), "+
		"or bump the version of the module that owns the steps in moduleTable (stepmodules.go) and add a digest for the new versions to goldenRecorded")
}

package skypilot

import (
	"crypto/md5" //nolint:gosec // SkyPilot makes the name on the cloud with MD5, and beehest must make the same name
	"math/big"
	"slices"
	"strings"
)

// The parts of a name on the cloud that SkyPilot 0.12.3 adds or keeps: the dash and hash of the user, and the characters of the hash of a cut name.
// lockNameLength is the longest start of a name that two names with one cloud name always share.
const (
	userSuffixLength = 9
	nameHashLength   = 2
	lockNameLength   = 15
	hashBase         = 36
)

// nameLimits are the values of `max_cluster_name_length` of the clouds of SkyPilot 0.12.3, under sky/clouds. SkyPilot cuts a longer name.
func nameLimits() []int { return []int{28, 35, 42, 47, 50, 57, 60, 80, 120, 200, 247, 248, 255} }

// plainName is the cluster name in lower case, with "-" for "." and "_", as SkyPilot writes it on a cloud.
func plainName(cluster string) string {
	return strings.ToLower(strings.NewReplacer(".", "-", "_", "-").Replace(cluster))
}

// cloudName is the name that SkyPilot gives a cluster on a cloud with the limit, without the suffix of the user. It is `make_cluster_name_on_cloud` of the `sky.utils.common_utils` module.
func cloudName(cluster string, limit int) string {
	plain, room := plainName(cluster), limit-userSuffixLength
	if len(plain) <= room {
		return plain
	}

	sum := md5.Sum([]byte(cluster)) //nolint:gosec // a name, not a secret

	return strings.TrimRight(plain[:room-nameHashLength-1], "-") + "-" + new(big.Int).SetBytes(sum[:]).Text(hashBase)[:nameHashLength]
}

// sameCloudName says that some cloud gives the two clusters one name, so a start of one takes the machine of the other.
func sameCloudName(one, other string) bool {
	return slices.ContainsFunc(nameLimits(), func(limit int) bool { return cloudName(one, limit) == cloudName(other, limit) })
}

// lockName is the name of the start lock. Cluster names that can have one name on a cloud have one lock.
func lockName(cluster string) string {
	plain := plainName(cluster)

	return plain[:min(len(plain), lockNameLength)]
}

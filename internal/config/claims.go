package config

import (
	"maps"
	"slices"
	"strings"

	"github.com/tobocop2/beehest/internal/model"
)

type claimForm int

const (
	noClaim claimForm = iota
	numbersForm
	prefixForm
	blockForm
	restForm
)

// Claim is the form of the item ids that a tracker owns. The zero Claim claims no id.
type Claim struct {
	form   claimForm
	prefix string
	block  string
	key    string
}

// NumbersClaim claims the ids that are bare numbers.
func NumbersClaim() Claim { return Claim{form: numbersForm} }

// PrefixClaim claims the ids that start with the fixed prefix.
func PrefixClaim(prefix string) Claim { return Claim{form: prefixForm, prefix: prefix} }

// BlockClaim claims the ids that start with the value of a key of the tracker block of a project, followed by a dash.
func BlockClaim(block, key string) Claim { return Claim{form: blockForm, block: block, key: key} }

// RestClaim claims every valid id that no other tracker claims.
func RestClaim() Claim { return Claim{form: restForm} }

// claimed is one claim of one tracker, with the block claim resolved to the prefix of a project.
type claimed struct {
	tracker model.TrackerName
	form    claimForm
	prefix  string
}

// ClaimTable maps an item id to the tracker that owns it. It holds the claims of the trackers that the projects name.
type ClaimTable struct {
	claims []claimed
}

// ClaimTable returns the claims of the trackers that the projects name, or the refusal when two trackers claim the same ids.
func (a Adapters) ClaimTable(projects map[string]Project) (ClaimTable, error) {
	named := map[model.TrackerName]bool{}
	for _, project := range projects {
		named[project.Tracker] = true
	}

	claims := a.claimsOf(projects, func(name model.TrackerName) bool { return named[name] })

	return ClaimTable{claims: claims}, refuseCollidingClaims(claims)
}

// refuseFixedClaims refuses two registered trackers that claim the same ids with a claim that needs no project.
func (a Adapters) refuseFixedClaims() error {
	return refuseCollidingClaims(a.claimsOf(nil, func(model.TrackerName) bool { return true }))
}

// claimsOf returns the claims, in order, of the registered trackers that the filter accepts.
func (a Adapters) claimsOf(projects map[string]Project, accept func(model.TrackerName) bool) []claimed {
	var claims []claimed

	for name, entry := range a.Trackers {
		if !accept(name) {
			continue
		}

		switch form := entry.Claim.form; form {
		case numbersForm, restForm:
			claims = append(claims, claimed{tracker: name, form: form})
		case prefixForm:
			claims = append(claims, claimed{tracker: name, form: form, prefix: entry.Claim.prefix})
		case blockForm:
			claims = append(claims, blockClaims(name, entry.Claim, projects)...)
		case noClaim:
		}
	}

	slices.SortFunc(claims, func(one, other claimed) int {
		return strings.Compare(string(one.tracker)+"\x00"+one.prefix, string(other.tracker)+"\x00"+other.prefix)
	})

	return claims
}

// blockClaims returns the prefix claim of each project of the tracker that gives the key of the claim.
func blockClaims(tracker model.TrackerName, claim Claim, projects map[string]Project) []claimed {
	var claims []claimed

	for _, project := range slices.Sorted(maps.Keys(projects)) {
		if projects[project].Tracker != tracker {
			continue
		}

		if value, given := projects[project].Blocks[claim.block].Text(claim.key); given && value != "" {
			claims = append(claims, claimed{tracker: tracker, form: prefixForm, prefix: value + "-"})
		}
	}

	return claims
}

// refuseCollidingClaims refuses two different trackers whose claims overlap. The claims are sorted by tracker name.
func refuseCollidingClaims(claims []claimed) error {
	for i, one := range claims {
		for _, other := range claims[i+1:] {
			if one.tracker == other.tracker || one.form != other.form {
				continue
			}

			switch {
			case one.form == numbersForm:
				return refuse("tracker %q and tracker %q both claim the item ids that are bare numbers. Give one of them another id form.", one.tracker, other.tracker)
			case one.form == restForm:
				return refuse("tracker %q and tracker %q both claim the item ids that no other tracker claims. Give one of them a prefix.", one.tracker, other.tracker)
			case strings.HasPrefix(one.prefix, other.prefix) || strings.HasPrefix(other.prefix, one.prefix):
				return refuse("tracker %q and tracker %q both claim the item ids that start with %q. Give one of them another prefix.", one.tracker, other.tracker, longer(one.prefix, other.prefix))
			}
		}
	}

	return nil
}

// longer returns the longer of two texts.
func longer(one, other string) string {
	if len(other) > len(one) {
		return other
	}

	return one
}

// TrackerOf returns the tracker that owns the item id: the numbers claim for a bare number, else the claimed prefix that starts the id, else the claim of the rest.
func (t ClaimTable) TrackerOf(id string) (model.TrackerName, error) {
	isNumber := id != "" && strings.IndexFunc(id, func(r rune) bool { return r < '0' || r > '9' }) < 0

	for _, wanted := range []func(claimed) bool{
		func(c claimed) bool { return isNumber && c.form == numbersForm },
		func(c claimed) bool { return c.form == prefixForm && strings.HasPrefix(id, c.prefix) },
		func(c claimed) bool { return c.form == restForm },
	} {
		if i := slices.IndexFunc(t.claims, wanted); i >= 0 {
			return t.claims[i].tracker, nil
		}
	}

	return "", refuse("no tracker of your projects claims the item id %q. Use an id of a tracker that a project names.", id)
}

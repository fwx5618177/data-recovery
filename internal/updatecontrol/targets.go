package updatecontrol

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
)

type targets struct {
	MinimumVersion string   `json:"minimumVersion"`
	Allow          []string `json:"allow"`
	Deny           []string `json:"deny"`
}

func parseTargets(raw []byte) (targets, error) {
	var t targets
	if len(raw) > 256<<10 || !decodeFields(raw, map[string]any{"minimumVersion": &t.MinimumVersion, "allow": &t.Allow, "deny": &t.Deny}) ||
		len(t.Allow)+len(t.Deny) > 2048 {
		return t, errors.New("expected minimumVersion, allow and deny (up to 2048 public cohort IDs)")
	}
	seen := make(map[string]bool)
	for _, ids := range [][]string{t.Allow, t.Deny} {
		for _, id := range ids {
			if seen[id] {
				return t, errors.New("duplicate or conflicting cohort ID")
			}
			seen[id] = true
		}
	}
	return t, nil
}

// Target replaces the complete targeting policy of this channel/version only.
// A rollback reuses the approved version's policy, not the failed version's.
func (s *Store) Target(ctx context.Context, channel string, expected int64, raw []byte) error {
	t, err := parseTargets(raw)
	if err != nil {
		return err
	}
	body, err := json.Marshal(t)
	if err != nil {
		return err
	}
	return s.transaction(ctx, func(tx *sql.Tx) error {
		c, err := stateFor(tx, channel)
		if err != nil {
			return err
		}
		if c.Sequence != expected || slices.Contains(c.Revoked, c.Version) {
			return errors.New("stale or withdrawn target")
		}
		_, err = tx.Exec("INSERT INTO targeting VALUES(?,?,?) ON CONFLICT(channel,version) DO UPDATE SET rules=excluded.rules", channel, c.Version, body)
		if err != nil {
			return err
		}
		// The full signed-envelope validation in transition must pass before
		// the rule replacement and sequence bump are committed together.
		return s.transition(tx, c, c, "target", s.now())
	})
}

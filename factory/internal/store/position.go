package store

// Hand-written helpers over the generated board queries: column ordering
// keys (docs/architecture/board.md, ADR-B02/ADR-B08).

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/board"
)

// TopTaskPosition is a key before every task of sid, archived included.
// Columns read newest first (OSF-101), so every path that adds a task to a
// column (create, bulk move, agent/syncer/triage moves) puts it here. The
// caller holds the project lock, which serialises this with other creates
// and moves.
func (q *Queries) TopTaskPosition(ctx context.Context, sid pgtype.UUID) (string, error) {
	return q.KeyBetweenOrRebalance(ctx, sid, func() (string, string, error) {
		first, err := q.FirstTaskPosition(ctx, sid)
		return "", first, err
	})
}

// KeyBetweenOrRebalance is board.KeyBetween over the neighbours bounds reads
// from column sid. If the key would pass board.RebalanceLen (or the column
// holds an invalid key), the column is rewritten first, keeping its order,
// and bounds is read again: page cursors embed positions and must stay short.
// The caller holds the project lock.
func (q *Queries) KeyBetweenOrRebalance(ctx context.Context, sid pgtype.UUID, bounds func() (string, string, error)) (string, error) {
	for rewritten := false; ; rewritten = true {
		a, b, err := bounds()
		if err != nil {
			return "", err
		}
		pos, err := board.KeyBetween(a, b)
		if rewritten || (err == nil && len(pos) <= board.RebalanceLen) {
			return pos, err
		}
		if !errors.Is(err, board.ErrBadKeys) && err != nil {
			return "", err
		}
		if err = q.RewriteTaskPositions(ctx, RewriteTaskPositionsParams{StatusID: sid}); err != nil {
			return "", err
		}
	}
}

// MoveTaskToTop moves task tid into column sid (or within it) at the top.
func (q *Queries) MoveTaskToTop(ctx context.Context, pid, tid, sid pgtype.UUID) error {
	pos, err := q.TopTaskPosition(ctx, sid)
	if err != nil {
		return err
	}
	_, err = q.MoveTask(ctx, MoveTaskParams{Position: pos, ID: tid, ProjectID: pid, StatusID: sid})
	return err
}

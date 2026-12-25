package store

// Enforced WIP limits (docs/architecture/board.md, "WIP limits").

import (
	"context"
	"fmt"
)

// WipLimitErr: a column that enforces its WIP limit has no room. The API
// answers 409 with this text; "wip_limit" is what clients match on.
type WipLimitErr struct {
	Status string
	Count  int64
	Limit  int32
}

func (e *WipLimitErr) Error() string {
	return fmt.Sprintf("wip_limit: “%s” is full (%d of %d): move a task out of it first", e.Status, e.Count, e.Limit)
}

// WipRoom is a *WipLimitErr when st enforces its WIP limit and adding more
// (unarchived) tasks would pass it. The caller holds the project lock every
// move and create takes, so concurrent ones can't overshoot together.
func (q *Queries) WipRoom(ctx context.Context, st BoardStatus, adding int64) error {
	if !st.WipEnforce || !st.WipLimit.Valid || adding <= 0 {
		return nil
	}
	n, err := q.CountStatusTasks(ctx, st.ID)
	if err != nil {
		return err
	}
	if n+adding > int64(st.WipLimit.Int32) {
		return &WipLimitErr{Status: st.Name, Count: n, Limit: st.WipLimit.Int32}
	}
	return nil
}

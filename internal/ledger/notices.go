package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Notice is one run that ended and that the project was not told about yet. Round is the number of the round of a round item, and 0 for any other item.
type Notice struct {
	Run     string
	Project string
	Item    string
	Round   int
	At      time.Time
}

// AddNotice records that the project must hear about the end of a run. A second end of the same run replaces the row.
func (l *Ledger) AddNotice(ctx context.Context, notice Notice) error {
	_, err := l.db.ExecContext(ctx,
		`INSERT INTO notices (run_id, project, item, round, at) VALUES ($1, $2, $3, $4, $5)
		 ON CONFLICT (run_id) DO UPDATE SET project = excluded.project, item = excluded.item, round = excluded.round, at = excluded.at`,
		notice.Run, notice.Project, notice.Item, notice.Round, notice.At.UnixMilli())
	if err != nil {
		return fmt.Errorf("record the notice of run %s in the ledger: %w", notice.Run, err)
	}

	return nil
}

// Notices returns the recorded notices, the oldest first.
func (l *Ledger) Notices(ctx context.Context) ([]Notice, error) {
	rows, err := l.db.QueryContext(ctx, `SELECT run_id, project, item, round, at FROM notices ORDER BY at, run_id`)
	if err != nil {
		return nil, fmt.Errorf("read the notices in the ledger: %w", err)
	}

	var notices []Notice

	for rows.Next() {
		notice, err := scanNotice(rows)
		if err != nil {
			return nil, errors.Join(err, rows.Close())
		}

		notices = append(notices, notice)
	}

	return notices, errors.Join(rows.Err(), rows.Close())
}

// scanNotice reads the notice of the row that rows is at.
func scanNotice(rows *sql.Rows) (Notice, error) {
	var (
		notice Notice
		at     int64
	)

	if err := rows.Scan(&notice.Run, &notice.Project, &notice.Item, &notice.Round, &at); err != nil {
		return Notice{}, fmt.Errorf("read the notices in the ledger: %w", err)
	}

	notice.At = time.UnixMilli(at)

	return notice, nil
}

// DropNotice deletes a notice. A row that a later end of the same run wrote stays.
func (l *Ledger) DropNotice(ctx context.Context, notice Notice) error {
	if _, err := l.db.ExecContext(ctx, `DELETE FROM notices WHERE run_id = $1 AND at = $2`, notice.Run, notice.At.UnixMilli()); err != nil {
		return fmt.Errorf("delete the notice of run %s in the ledger: %w", notice.Run, err)
	}

	return nil
}

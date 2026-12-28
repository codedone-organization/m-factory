package tickets

import "context"

// Counts are the job and run totals GET /metrics reports.
type Counts struct {
	// Jobs counts jobs by state. A state with no jobs is absent.
	Jobs map[State]int64
	// QueuedRuns wait for a runner; ActiveRuns are running on one.
	QueuedRuns int64
	ActiveRuns int64
}

// Counts reads job totals by state and queued and running runs, with one
// grouped query each over indexed columns.
func (s *Store) Counts(ctx context.Context) (Counts, error) {
	counts := Counts{Jobs: map[State]int64{}}
	err := s.inTxReadOnly(ctx, func(q querier) error {
		rows, err := q.QueryContext(ctx, `SELECT state, COUNT(*) FROM tickets GROUP BY state`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var state State
			var count int64
			if err := rows.Scan(&state, &count); err != nil {
				return err
			}
			counts.Jobs[state] = count
		}
		if err := rows.Err(); err != nil {
			return err
		}
		runs, err := q.QueryContext(ctx, `SELECT status, COUNT(*) FROM runs WHERE status IN (?,?) GROUP BY status`, RunQueued, RunRunning)
		if err != nil {
			return err
		}
		defer runs.Close()
		for runs.Next() {
			var status string
			var count int64
			if err := runs.Scan(&status, &count); err != nil {
				return err
			}
			if status == RunQueued {
				counts.QueuedRuns = count
			} else {
				counts.ActiveRuns = count
			}
		}
		return runs.Err()
	})
	return counts, err
}

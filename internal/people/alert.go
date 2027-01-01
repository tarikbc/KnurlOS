package people

import (
	"context"
	"time"

	"github.com/tarikbc/KnurlOS/internal/alert"
)

// Incidents has only the open transitions. It never contains the underlying
// facts or the destinations of phone or email messages.
func (s *Store) Incidents(ctx context.Context) ([]alert.Incident, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id,key,severity,destination,opened FROM incident ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all []alert.Incident
	for rows.Next() {
		var a alert.Incident
		var opened int64
		if err := rows.Scan(&a.ID, &a.Key, &a.Severity, &a.Destination, &opened); err != nil {
			return nil, err
		}
		a.At = time.UnixMilli(opened)
		a.Transition = "open"
		all = append(all, a)
	}
	return all, rows.Err()
}

// RecordAlert is called by one observer once the gate takes the transition.
func (s *Store) RecordAlert(ctx context.Context, c alert.Change) error {
	if c.Transition == "resolved" {
		_, err := s.db.ExecContext(ctx, "DELETE FROM incident WHERE id=?", c.ID)
		return err
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO incident(id,key,severity,destination,opened) VALUES(?,?,?,?,?)
 ON CONFLICT(id) DO UPDATE SET key=excluded.key,severity=excluded.severity,destination=excluded.destination,opened=excluded.opened
 WHERE incident.opened!=excluded.opened OR incident.key!=excluded.key OR incident.severity!=excluded.severity`, c.ID, c.Key, c.Severity, c.Destination, c.At.UnixMilli())
	return err
}

// RetireAlerts ends the incident history when no channel is enabled.
func (s *Store) RetireAlerts(ctx context.Context) error {
	var any bool
	if err := s.db.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM incident)").Scan(&any); err != nil || !any {
		return err
	}
	_, err := s.db.ExecContext(ctx, "DELETE FROM incident")
	return err
}

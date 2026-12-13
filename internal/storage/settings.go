package storage

import "context"

// Settings contains only nonsecret preferences. Credentials stay outside SQLite.
type Settings struct {
	MaxConcurrentRuns int
	Notifications     bool
}

func (s *Store) LoadSettings(ctx context.Context) (Settings, error) {
	var settings Settings
	err := s.db.QueryRowContext(ctx,
		"SELECT max_concurrent_runs, notifications FROM settings WHERE id = 1",
	).Scan(&settings.MaxConcurrentRuns, &settings.Notifications)
	return settings, err
}

func (s *Store) SaveSettings(ctx context.Context, settings Settings) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO settings (id, max_concurrent_runs, notifications) VALUES (1, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			max_concurrent_runs = excluded.max_concurrent_runs,
			notifications = excluded.notifications`, settings.MaxConcurrentRuns, settings.Notifications)
	return err
}

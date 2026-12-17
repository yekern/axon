package migrate

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/pressly/goose/v3"
)

type MigrationStatus struct {
	Version   int64
	Name      string
	Path      string
	Applied   bool
	AppliedAt time.Time
}

// Migrate applies all pending migrations and returns the number applied.
func (m Migrator) Migrate(ctx context.Context) (int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	provider, err := m.provider(ctx)
	if errors.Is(err, errNoMigrations) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	statuses, err := provider.Status(ctx)
	if err != nil {
		return 0, fmt.Errorf("database: migration status: %w", err)
	}
	var pending []int64
	for _, st := range statuses {
		if st.State == goose.StatePending && st.Source != nil {
			pending = append(pending, st.Source.Version)
			if m.Starting != nil {
				m.Starting(sourceName(st.Source))
			}
		}
	}
	results, err := provider.Up(ctx)
	if err != nil {
		ran := len(results)
		var partial *goose.PartialError
		if errors.As(err, &partial) && partial != nil {
			ran = len(partial.Applied)
		} else if ran == 0 && len(pending) > 0 {
			// Last-resort fallback for errors that don't wrap PartialError.
			if after, serr := provider.Status(ctx); serr == nil {
				applied := make(map[int64]bool, len(after))
				for _, st := range after {
					if st.State == goose.StateApplied && st.Source != nil {
						applied[st.Source.Version] = true
					}
				}
				for _, v := range pending {
					if applied[v] {
						ran++
					}
				}
			}
		}
		return ran, fmt.Errorf("database: migrate: %w", err)
	}
	return len(results), nil
}

// Status returns the merged filesystem/database migration state.
func (m Migrator) Status(ctx context.Context) ([]MigrationStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	provider, err := m.provider(ctx)
	if errors.Is(err, errNoMigrations) {
		return []MigrationStatus{}, nil
	}
	if err != nil {
		return nil, err
	}
	statuses, err := provider.Status(ctx)
	if err != nil {
		return nil, fmt.Errorf("database: migration status: %w", err)
	}
	out := make([]MigrationStatus, 0, len(statuses))
	for _, st := range statuses {
		if st == nil || st.Source == nil {
			continue
		}
		out = append(out, MigrationStatus{
			Version:   st.Source.Version,
			Name:      sourceName(st.Source),
			Path:      st.Source.Path,
			Applied:   st.State == goose.StateApplied,
			AppliedAt: st.AppliedAt,
		})
	}
	return out, nil
}

// Rollback rolls back the most recently applied migration (goose Down).
func (m Migrator) Rollback(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	provider, err := m.provider(ctx)
	if errors.Is(err, errNoMigrations) {
		return errors.New("database: no migrations to roll back")
	}
	if err != nil {
		return err
	}
	if _, err := provider.Down(ctx); err != nil {
		if errors.Is(err, goose.ErrNoNextVersion) {
			return errors.New("database: no migrations to roll back")
		}
		return fmt.Errorf("database: rollback: %w", err)
	}
	return nil
}

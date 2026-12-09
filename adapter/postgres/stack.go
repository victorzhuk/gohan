package postgres

import (
	"context"
	"errors"

	"github.com/victorzhuk/gohan/core/types"
)

// Build wires the full postgres store set for the environment the run
// cost tags name. WithAutoMigrate is development-only: a stack built for
// a production environment is refused before any connection is opened.
func Build(ctx context.Context, dsn string, tags types.CostTags, opts ...Option) (*Stores, error) {
	var c dbConfig
	c.schema = DefaultSchema
	for _, o := range opts {
		o(&c)
	}
	if c.autoMigrate && tags.Environment == "production" {
		return nil, errors.New("postgres.Build: WithAutoMigrate is refused when CostTags.Environment is production")
	}
	db, err := New(ctx, dsn, opts...)
	if err != nil {
		return nil, err
	}
	return &Stores{
		Sessions:    NewSessionLog(db),
		Runs:        NewRuns(db, WithRunInfo(types.RunInfoFrom)),
		Events:      NewEventLog(db),
		Checkpoints: NewCheckpoints(db, WithCheckpointRunInfo(types.RunInfoFrom)),
		Journal:     NewJournal(db),
		Outputs:     NewOutputs(db),
		Notes:       NewNotes(db),
		Redaction:   NewRedactionMaps(db),
		Audit:       NewAuditLog(db),
		DB:          db,
	}, nil
}

// BackendMaintain returns the backend hook Stack.Maintain calls: one
// retention pass of the adapter's partition upkeep in the stack's schema,
// marked swept so an expired partition that still holds a row survives
// until the next pass and the dead-run reap stays with the sweep.
func (s *Stores) BackendMaintain(opts MaintainOptions) func(context.Context) error {
	if opts.Schema == "" && s.DB != nil {
		opts.Schema = s.DB.schema
	}
	opts.Swept = true
	return func(ctx context.Context) error {
		if s.DB == nil || s.DB.pool == nil {
			return errors.New("postgres maintain: no database wired")
		}
		_, err := Maintain(ctx, s.DB.pool, opts)
		return err
	}
}

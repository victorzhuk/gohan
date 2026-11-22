//go:build full

// Package testinfra starts the shared Postgres test container the
// examples' S2 suites run against.
package testinfra

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/victorzhuk/gohan/adapter/postgres"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

var (
	once      sync.Once
	container *tcpostgres.PostgresContainer
	dsnCache  string
	startErr  error
)

func waitReady(ctx context.Context, dsn string) error {
	deadline := time.Now().Add(60 * time.Second)
	var last error
	for time.Now().Before(deadline) {
		pool, err := pgxpool.New(ctx, dsn)
		if err == nil {
			err = pool.Ping(ctx)
			pool.Close()
		}
		if err == nil {
			return nil
		}
		last = err
		time.Sleep(500 * time.Millisecond)
	}
	return fmt.Errorf("postgres container never accepted connections: %w", last)
}

// configureContainerRuntime mirrors adapter/postgres/internal/testctr;
// the examples module cannot import it before the published root ships
// the helper.
func configureContainerRuntime(t *testing.T) {
	t.Helper()
	switch strings.ToLower(strings.TrimSpace(os.Getenv("TESTS_USE_PODMAN"))) {
	case "1", "true", "yes", "on":
	default:
		return
	}
	socket := strings.TrimSpace(os.Getenv("PODMAN_SOCKET"))
	if socket == "" {
		if dir := os.Getenv("XDG_RUNTIME_DIR"); dir != "" {
			socket = filepath.Join(dir, "podman", "podman.sock")
		} else {
			socket = filepath.Join("/run", "user", strconv.Itoa(os.Getuid()), "podman", "podman.sock")
		}
	}
	if _, err := os.Stat(socket); err != nil {
		t.Fatalf("podman socket not found at %s (hint: systemctl --user enable --now podman.socket): %v", socket, err)
	}
	if os.Getenv("DOCKER_HOST") == "" {
		if err := os.Setenv("DOCKER_HOST", "unix://"+socket); err != nil {
			t.Fatalf("set DOCKER_HOST: %v", err)
		}
	}
	if os.Getenv("TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE") == "" {
		if err := os.Setenv("TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE", socket); err != nil {
			t.Fatalf("set TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE: %v", err)
		}
	}
}

// DSN returns the shared container's connection string, starting it on
// first use and terminating it when the starting test ends.
func DSN(t *testing.T) string {
	t.Helper()
	configureContainerRuntime(t)
	once.Do(func() {
		ctx := context.Background()
		ctr, err := tcpostgres.Run(ctx, "postgres:16-alpine",
			tcpostgres.WithDatabase("gohan"),
			tcpostgres.WithUsername("gohan"),
			tcpostgres.WithPassword("gohan"),
		)
		if err != nil {
			startErr = err
			return
		}
		dsnCache, err = ctr.ConnectionString(ctx, "sslmode=disable")
		if err != nil {
			startErr = err
			return
		}
		startErr = waitReady(ctx, dsnCache)
		container = ctr
		// ryuk reaps the container when the test process exits; a
		// per-test cleanup would kill it for later tests.
	})
	if startErr != nil {
		t.Fatalf("postgres container: %v", startErr)
	}
	return dsnCache
}

// Stores carries the postgres handle and the store ports one S2
// conversation binds.
type Stores struct {
	DB          *postgres.DB
	SessionLog  *postgres.SessionLog
	Runs        *postgres.Runs
	EventLog    *postgres.EventLog
	Checkpoints *postgres.Checkpoints
	Journal     *postgres.Journal
	Notes       *postgres.Notes
	Outputs     *postgres.Outputs
}

// Ports returns the stack-level Stores value.
func (s Stores) Ports() stores.Stores {
	return stores.Stores{
		SessionLog:  s.SessionLog,
		Runs:        s.Runs,
		EventLog:    s.EventLog,
		Checkpoints: s.Checkpoints,
		Journal:     s.Journal,
		OutputStore: s.Outputs,
		Notes:       s.Notes,
	}
}

// NewStores opens a migrated schema and builds every store the S2
// suites need on it.
func NewStores(t *testing.T, schema string) Stores {
	t.Helper()
	db, err := postgres.New(context.Background(), DSN(t),
		postgres.WithSchema(schema),
		postgres.WithAutoMigrate(),
	)
	if err != nil {
		t.Fatalf("postgres.New: %v", err)
	}
	t.Cleanup(db.Close)
	runs := postgres.NewRuns(db)
	notes := postgres.NewNotes(db)
	checkpoints := postgres.NewCheckpoints(db)
	outputs := postgres.NewOutputs(db)
	return Stores{
		DB: db,
		SessionLog: postgres.NewSessionLog(db,
			postgres.WithSessionPrincipals(types.PrincipalFrom),
			postgres.WithSessionDependents(runs, notes, checkpoints, outputs),
		),
		Runs:        runs,
		EventLog:    postgres.NewEventLog(db),
		Checkpoints: checkpoints,
		Journal:     postgres.NewJournal(db),
		Notes:       notes,
		Outputs:     outputs,
	}
}

// Pool returns the raw pool for asserting committed rows beside the
// stores.
func (s Stores) Pool() *pgxpool.Pool {
	return s.DB.Pool()
}

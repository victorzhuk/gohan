package postgres

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestMigrationMarker(t *testing.T) {
	t.Run("stores.migration-requires-up-marker", func(t *testing.T) {
		ctx := context.Background()

		realFS := func(t *testing.T) fstest.MapFS {
			t.Helper()
			entries, err := os.ReadDir("migrations")
			if err != nil {
				t.Fatalf("read migrations dir: %v", err)
			}
			files := fstest.MapFS{}
			for _, e := range entries {
				data, rerr := os.ReadFile(filepath.Join("migrations", e.Name()))
				if rerr != nil {
					t.Fatalf("read %s: %v", e.Name(), rerr)
				}
				files["migrations/"+e.Name()] = &fstest.MapFile{Data: data}
			}
			return files
		}

		maxVersion := func(t *testing.T, pool *pgxpool.Pool, schema string) int64 {
			t.Helper()
			var maxv int64
			qerr := pool.QueryRow(ctx, `SELECT coalesce(max(version), 0) FROM `+quoteIdent(schema)+`.schema_migrations`).Scan(&maxv)
			if qerr != nil && !pgxConnErr(qerr) {
				t.Fatalf("read applied versions: %v", qerr)
			}
			if qerr != nil {
				return 0
			}
			return maxv
		}

		t.Run("real_migrations_apply_through_head", func(t *testing.T) {
			schema := fmt.Sprintf("marker_head_%d", time.Now().UnixNano())
			pool := poolFor(t, schema)
			applied, err := Migrate(ctx, pool, MigrateOptions{Schema: schema})
			if err != nil {
				t.Fatalf("Migrate on fresh schema: %v", err)
			}
			want := make([]int64, 0, HeadVersion())
			for v := int64(1); v <= HeadVersion(); v++ {
				want = append(want, v)
			}
			if !slices.Equal(applied, want) {
				t.Fatalf("applied %v, want %v", applied, want)
			}
			var v3 int
			if qerr := pool.QueryRow(ctx, `SELECT count(*) FROM `+quoteIdent(schema)+`.schema_migrations WHERE version = 3`).Scan(&v3); qerr != nil {
				t.Fatalf("read version 3 row: %v", qerr)
			}
			if v3 != 1 {
				t.Fatalf("version 3 rows = %d, want 1", v3)
			}
		})

		t.Run("altered_00003_refused_on_migrated_schema", func(t *testing.T) {
			schema := fmt.Sprintf("marker_migrated_%d", time.Now().UnixNano())
			pool := poolFor(t, schema)
			if _, err := Migrate(ctx, pool, MigrateOptions{Schema: schema}); err != nil {
				t.Fatalf("Migrate on fresh schema: %v", err)
			}
			files := realFS(t)
			altered := string(files["migrations/00003_checkpoint_input_bytea.sql"].Data) + "\n-- tampered after cutover\n"
			files["migrations/00003_checkpoint_input_bytea.sql"] = &fstest.MapFile{Data: []byte(altered)}
			_, err := migrateFS(ctx, pool, files, MigrateOptions{Schema: schema})
			if !errors.Is(err, errImmutableHistory) {
				t.Fatalf("migrateFS with altered 00003 on migrated schema = %v, want errImmutableHistory", err)
			}
			if !strings.Contains(err.Error(), "immutable historical migration") || !strings.Contains(err.Error(), "version 3") {
				t.Fatalf("error %q, want immutable historical migration naming version 3", err)
			}
		})

		t.Run("altered_00003_without_marker_is_refused", func(t *testing.T) {
			schema := fmt.Sprintf("marker_tamper_%d", time.Now().UnixNano())
			pool := poolFor(t, schema)
			files := realFS(t)
			altered := string(files["migrations/00003_checkpoint_input_bytea.sql"].Data) + "\n-- tampered, still no goose marker\n"
			files["migrations/00003_checkpoint_input_bytea.sql"] = &fstest.MapFile{Data: []byte(altered)}
			_, err := migrateFS(ctx, pool, files, MigrateOptions{Schema: schema})
			if !errors.Is(err, errImmutableHistory) {
				t.Fatalf("migrateFS with altered 00003 = %v, want errImmutableHistory", err)
			}
			if !strings.Contains(err.Error(), "immutable historical migration") || !strings.Contains(err.Error(), "version 3") {
				t.Fatalf("error %q, want immutable historical migration naming version 3", err)
			}
			if maxv := maxVersion(t, pool, schema); maxv >= 3 {
				t.Fatalf("version 3 recorded in schema_migrations (max %d), want nothing applied", maxv)
			}
		})

		t.Run("marked_00003_with_altered_bytes_is_refused", func(t *testing.T) {
			schema := fmt.Sprintf("marker_pinned_%d", time.Now().UnixNano())
			pool := poolFor(t, schema)
			files := realFS(t)
			marked := "-- +goose Up\n" + string(files["migrations/00003_checkpoint_input_bytea.sql"].Data)
			files["migrations/00003_checkpoint_input_bytea.sql"] = &fstest.MapFile{Data: []byte(marked)}
			_, err := migrateFS(ctx, pool, files, MigrateOptions{Schema: schema})
			if !errors.Is(err, errImmutableHistory) {
				t.Fatalf("migrateFS with marked altered 00003 = %v, want errImmutableHistory", err)
			}
			if !strings.Contains(err.Error(), "immutable historical migration") || !strings.Contains(err.Error(), "version 3") {
				t.Fatalf("error %q, want immutable historical migration naming version 3", err)
			}
			if maxv := maxVersion(t, pool, schema); maxv >= 3 {
				t.Fatalf("version 3 recorded in schema_migrations (max %d), want nothing applied", maxv)
			}
		})

		t.Run("unmarked_future_migration_is_refused", func(t *testing.T) {
			schema := fmt.Sprintf("marker_future_%d", time.Now().UnixNano())
			pool := poolFor(t, schema)
			files := realFS(t)
			probeVersion := srcHeadVersion(files) + 1
			files[fmt.Sprintf("migrations/%05d_unmarked_probe.sql", probeVersion)] = &fstest.MapFile{Data: []byte("CREATE TABLE marker_probe (id int PRIMARY KEY);")}
			_, err := migrateFS(ctx, pool, files, MigrateOptions{Schema: schema})
			if !errors.Is(err, errMissingUpMarker) {
				t.Fatalf("migrateFS with unmarked version %d = %v, want errMissingUpMarker", probeVersion, err)
			}
			if !strings.Contains(err.Error(), "missing goose Up marker") || !strings.Contains(err.Error(), fmt.Sprintf("version %d", probeVersion)) {
				t.Fatalf("error %q, want missing goose Up marker naming version %d", err, probeVersion)
			}
			var tables int
			if qerr := pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.tables WHERE table_schema = $1 AND table_name = 'marker_probe'`, schema).Scan(&tables); qerr != nil {
				t.Fatalf("check probe table: %v", qerr)
			}
			if tables != 0 {
				t.Fatalf("marker_probe exists: unmarked migration executed despite refusal")
			}
		})

		t.Run("malformed_floor_marker_is_refused", func(t *testing.T) {
			schema := fmt.Sprintf("marker_bad_%d", time.Now().UnixNano())
			pool := poolFor(t, schema)
			files := fstest.MapFS{
				"migrations/00001_expand.sql":   &fstest.MapFile{Data: []byte("-- +goose Up\nCREATE TABLE t1 (id int PRIMARY KEY, secret text);\n-- +goose Down\nDROP TABLE t1;")},
				"migrations/00002_contract.sql": &fstest.MapFile{Data: []byte("-- +goose Up\n-- +gohan contract after-reader nine\nALTER TABLE t1 DROP COLUMN secret;\n-- +goose Down\nALTER TABLE t1 ADD COLUMN secret text;")},
			}
			_, err := migrateFS(ctx, pool, files, MigrateOptions{Schema: schema})
			if !errors.Is(err, ErrContractMigrationBlocked) {
				t.Fatalf("migrateFS with malformed marker = %v, want ErrContractMigrationBlocked", err)
			}
			if !strings.Contains(err.Error(), "malformed contract marker") {
				t.Fatalf("error %q, want malformed contract marker detail", err)
			}
			if maxv := maxVersion(t, pool, schema); maxv >= 2 {
				t.Fatalf("version 2 recorded in schema_migrations (max %d), want refused", maxv)
			}
		})

		t.Run("marked_floor_blocks_below_and_applies_at_it", func(t *testing.T) {
			files := fstest.MapFS{
				"migrations/00001_expand.sql":   &fstest.MapFile{Data: []byte("-- +goose Up\nCREATE TABLE t1 (id int PRIMARY KEY, secret text);\n-- +goose Down\nDROP TABLE t1;")},
				"migrations/00002_contract.sql": &fstest.MapFile{Data: []byte("-- +goose Up\n-- +gohan contract after-reader 2\nALTER TABLE t1 DROP COLUMN secret;\n-- +goose Down\nALTER TABLE t1 ADD COLUMN secret text;")},
			}

			below := fmt.Sprintf("marker_below_%d", time.Now().UnixNano())
			pool := poolFor(t, below)
			_, err := migrateFS(ctx, pool, files, MigrateOptions{Schema: below, MinReaderVersion: 1})
			if !errors.Is(err, ErrContractMigrationBlocked) {
				t.Fatalf("migrateFS below declared floor = %v, want ErrContractMigrationBlocked", err)
			}
			if maxv := maxVersion(t, pool, below); maxv >= 2 {
				t.Fatalf("version 2 recorded below floor (max %d), want blocked", maxv)
			}

			at := fmt.Sprintf("marker_at_%d", time.Now().UnixNano())
			poolAt := poolFor(t, at)
			applied, err := migrateFS(ctx, poolAt, files, MigrateOptions{Schema: at, MinReaderVersion: 2})
			if err != nil {
				t.Fatalf("migrateFS at declared floor: %v", err)
			}
			if !slices.Equal(applied, []int64{1, 2}) {
				t.Fatalf("applied %v, want [1 2]", applied)
			}
		})
	})
}

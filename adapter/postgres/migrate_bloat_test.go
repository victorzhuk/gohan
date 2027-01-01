package postgres_test

import (
	"context"
	"fmt"
	"regexp"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/victorzhuk/gohan/adapter/postgres"
	"github.com/victorzhuk/gohan/testkit/storetest"
)

func TestMigrations(t *testing.T) {
	t.Run("stores.pg-fresh-equals-upgraded", func(t *testing.T) {
		storetest.Migrations(t, migrationsHarness(t))
	})
}

func migrationsHarness(t *testing.T) storetest.MigrationsHarness {
	t.Helper()
	return func(ctx context.Context, target storetest.SchemaTarget) (storetest.SchemaDump, error) {
		pool, err := pgxpool.New(ctx, dsn(t))
		if err != nil {
			return nil, err
		}
		defer pool.Close()
		schema := fmt.Sprintf("mig_%d_%d", target.FromVersion, time.Now().UnixNano())
		if target.FromVersion > 0 {
			for v := target.FromVersion; v <= postgres.HeadVersion(); v++ {
				if _, err := postgres.Migrate(ctx, pool, postgres.MigrateOptions{Schema: schema, TargetVersion: v}); err != nil {
					return nil, err
				}
			}
		} else if _, err := postgres.Migrate(ctx, pool, postgres.MigrateOptions{Schema: schema}); err != nil {
			return nil, err
		}
		dump, err := schemaDump(ctx, pool, schema)
		if err != nil {
			return nil, err
		}
		if len(dump) == 0 {
			return nil, fmt.Errorf("schema %s has no dumped objects", schema)
		}
		return dump, nil
	}
}

func schemaDump(ctx context.Context, pool *pgxpool.Pool, schema string) (storetest.SchemaDump, error) {
	dump := storetest.SchemaDump{}
	rows, err := pool.Query(ctx, `
SELECT c.relname,
       a.attname || ' ' || format_type(a.atttypid, a.atttypmod) ||
       CASE WHEN a.attnotnull THEN ' not null' ELSE '' END
FROM pg_class c
JOIN pg_namespace n ON n.oid = c.relnamespace
JOIN pg_attribute a ON a.attrelid = c.oid
WHERE n.nspname = $1 AND c.relkind IN ('r', 'v', 'p') AND NOT c.relispartition
  AND a.attnum > 0 AND NOT a.attisdropped
ORDER BY c.relname, a.attnum`, schema)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var name, def string
		if err := rows.Scan(&name, &def); err != nil {
			rows.Close()
			return nil, err
		}
		dump[name] += def + " "
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	crows, err := pool.Query(ctx, `
SELECT c.relname, pg_get_constraintdef(con.oid)
FROM pg_constraint con
JOIN pg_class c ON c.oid = con.conrelid
JOIN pg_namespace n ON n.oid = c.relnamespace
LEFT JOIN pg_inherits i ON i.inhrelid = c.oid
LEFT JOIN pg_class p ON p.oid = i.inhparent
WHERE n.nspname = $1 AND NOT c.relispartition
ORDER BY coalesce(p.relname, c.relname), con.conname`, schema)
	if err != nil {
		return nil, err
	}
	for crows.Next() {
		var name, def string
		if err := crows.Scan(&name, &def); err != nil {
			crows.Close()
			return nil, err
		}
		dump[name+" constraint"] += def + " "
	}
	crows.Close()
	if err := crows.Err(); err != nil {
		return nil, err
	}
	irows, err := pool.Query(ctx, `
SELECT coalesce(parent.relname, tbl.relname) || ' index', pg_get_indexdef(c.oid)
FROM pg_class c
JOIN pg_index idx ON idx.indexrelid = c.oid
JOIN pg_class tbl ON tbl.oid = idx.indrelid
JOIN pg_namespace n ON n.oid = c.relnamespace
LEFT JOIN pg_inherits i ON i.inhrelid = tbl.oid
LEFT JOIN pg_class parent ON parent.oid = i.inhparent
WHERE n.nspname = $1 AND NOT tbl.relispartition
ORDER BY coalesce(parent.relname, tbl.relname), c.relname`, schema)
	if err != nil {
		return nil, err
	}
	for irows.Next() {
		var name, def string
		if err := irows.Scan(&name, &def); err != nil {
			irows.Close()
			return nil, err
		}
		dump[name] += normalizeIndexDef(def) + " "
	}
	irows.Close()
	if err := irows.Err(); err != nil {
		return nil, err
	}
	return dump, nil
}

var indexQualifierRe = regexp.MustCompile(`(\bON\s+(?:ONLY\s+)?)[A-Za-z_][A-Za-z0-9_]*\.`)

func normalizeIndexDef(def string) string {
	return indexQualifierRe.ReplaceAllString(def, "$1")
}

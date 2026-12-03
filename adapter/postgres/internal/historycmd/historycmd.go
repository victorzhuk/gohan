// Package historycmd implements the gohan-postgres history verbs: the
// session_message backfill, its reconcile, the cutover barrier and the
// legacy-history reconstruction.
package historycmd

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/victorzhuk/gohan/adapter/postgres"
)

// RunBackfill copies history into session_message in committed batches.
func RunBackfill(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("history-backfill", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dsn := fs.String("dsn", os.Getenv("DATABASE_URL"), "database URL")
	schema := fs.String("schema", postgres.DefaultSchema, "schema the tables live in")
	batch := fs.Int("batch", 500, "history ordinals per committed batch")
	maxBatches := fs.Int("max-batches", 0, "committed batches per run, 0 for no limit")
	session := fs.String("session", "", "restrict the run to one session id")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dsn == "" {
		return fmt.Errorf("no -dsn given and DATABASE_URL is empty")
	}
	pool, err := pgxpool.New(ctx, *dsn)
	if err != nil {
		return err
	}
	defer pool.Close()
	report, err := postgres.BackfillHistory(ctx, pool, postgres.HistoryBackfillOptions{
		Schema:     *schema,
		Batch:      *batch,
		MaxBatches: *maxBatches,
		SessionID:  *session,
	})
	if err != nil {
		return err
	}
	if out, ok := stdout.(*os.File); ok && isTTY(out) {
		_, _ = fmt.Fprintf(out, "backfill: %d sessions, %d rows copied in %d batches\n", report.Sessions, report.Rows, report.Batches)
		_, _ = fmt.Fprintf(out, "completed %d, pending %d\n", report.Completed, report.Pending)
		return nil
	}
	out := struct {
		Sessions  int   `json:"sessions"`
		Rows      int64 `json:"rows"`
		Completed int   `json:"completed"`
		Pending   int   `json:"pending"`
		Batches   int   `json:"batches"`
	}{report.Sessions, report.Rows, report.Completed, report.Pending, report.Batches}
	return json.NewEncoder(stdout).Encode(out)
}

// RunReconcile checks session_message against the legacy history.
func RunReconcile(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("history-reconcile", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dsn := fs.String("dsn", os.Getenv("DATABASE_URL"), "database URL")
	schema := fs.String("schema", postgres.DefaultSchema, "schema the tables live in")
	session := fs.String("session", "", "restrict the run to one session id")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dsn == "" {
		return fmt.Errorf("no -dsn given and DATABASE_URL is empty")
	}
	pool, err := pgxpool.New(ctx, *dsn)
	if err != nil {
		return err
	}
	defer pool.Close()
	report, err := postgres.ReconcileHistory(ctx, pool, postgres.HistoryReconcileOptions{
		Schema:    *schema,
		SessionID: *session,
	})
	if err != nil && len(report.Mismatches) == 0 {
		return err
	}
	if out, ok := stdout.(*os.File); ok && isTTY(out) {
		_, _ = fmt.Fprintf(out, "reconcile: %d sessions, %d rows\n", report.Sessions, report.Rows)
		for _, m := range report.Mismatches {
			_, _ = fmt.Fprintf(out, "session %s: %s\n", m.SessionID, m.Detail)
		}
	} else {
		out := struct {
			Sessions   int                   `json:"sessions"`
			Rows       int64                 `json:"rows"`
			Mismatches []historyMismatchJSON `json:"mismatches"`
		}{Sessions: report.Sessions, Rows: report.Rows, Mismatches: mismatchesJSON(report.Mismatches)}
		if err := json.NewEncoder(stdout).Encode(out); err != nil {
			return err
		}
	}
	return err
}

// RunCutover writes the history barrier behind a full clean reconcile.
func RunCutover(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("history-cutover", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dsn := fs.String("dsn", os.Getenv("DATABASE_URL"), "database URL")
	schema := fs.String("schema", postgres.DefaultSchema, "schema the tables live in")
	confirm := fs.Bool("confirm-legacy-stopped", false, "prove the legacy fleet stopped writing history")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dsn == "" {
		return fmt.Errorf("no -dsn given and DATABASE_URL is empty")
	}
	pool, err := pgxpool.New(ctx, *dsn)
	if err != nil {
		return err
	}
	defer pool.Close()
	barrier, err := postgres.CutoverHistory(ctx, pool, postgres.HistoryCutoverOptions{
		Schema:               *schema,
		ConfirmLegacyStopped: *confirm,
	})
	if err != nil {
		return err
	}
	if out, ok := stdout.(*os.File); ok && isTTY(out) {
		_, _ = fmt.Fprintf(out, "cutover barrier: %d rows across %d sessions verified at %s\n",
			barrier.RowsVerified, barrier.SessionsVerified, barrier.CutoverAt.UTC())
		return nil
	}
	out := struct {
		CutoverAt        string `json:"cutover_at"`
		RowsVerified     int64  `json:"rows_verified"`
		SessionsVerified int64  `json:"sessions_verified"`
	}{barrier.CutoverAt.UTC().Format("2006-01-02T15:04:05.999999999Z07:00"), barrier.RowsVerified, barrier.SessionsVerified}
	return json.NewEncoder(stdout).Encode(out)
}

// RunReconstruct rebuilds legacy history from the copied rows.
func RunReconstruct(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("history-reconstruct", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dsn := fs.String("dsn", os.Getenv("DATABASE_URL"), "database URL")
	schema := fs.String("schema", postgres.DefaultSchema, "schema the tables live in")
	session := fs.String("session", "", "restrict the run to one session id")
	verify := fs.Bool("verify", false, "re-check the rebuilt history against version and rows")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dsn == "" {
		return fmt.Errorf("no -dsn given and DATABASE_URL is empty")
	}
	pool, err := pgxpool.New(ctx, *dsn)
	if err != nil {
		return err
	}
	defer pool.Close()
	report, err := postgres.ReconstructLegacyHistory(ctx, pool, postgres.HistoryReconstructOptions{
		Schema:    *schema,
		SessionID: *session,
		Verify:    *verify,
	})
	if err != nil {
		return err
	}
	if out, ok := stdout.(*os.File); ok && isTTY(out) {
		verified := ""
		if *verify {
			verified = " (verified)"
		}
		_, _ = fmt.Fprintf(out, "reconstructed %d sessions from %d rows%s\n", report.Sessions, report.Rows, verified)
		return nil
	}
	out := struct {
		Sessions int   `json:"sessions"`
		Rows     int64 `json:"rows"`
	}{report.Sessions, report.Rows}
	return json.NewEncoder(stdout).Encode(out)
}

type historyMismatchJSON struct {
	SessionID string `json:"session_id"`
	Detail    string `json:"detail"`
}

func mismatchesJSON(ms []postgres.HistoryMismatch) []historyMismatchJSON {
	out := make([]historyMismatchJSON, 0, len(ms))
	for _, m := range ms {
		out = append(out, historyMismatchJSON{SessionID: m.SessionID, Detail: m.Detail})
	}
	return out
}

func isTTY(f *os.File) bool {
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

package stores

import (
	"context"
	"errors"
	"testing"
)

func TestMemoryAuditCap(t *testing.T) {
	t.Run("append past the cap is refused", func(t *testing.T) {
		s := NewMemoryAuditLog(WithMemoryAuditCap(2))
		ctx := context.Background()
		for range 2 {
			if err := s.Append(ctx, AuditRecord{Kind: AuditRunStarted, SessionID: "s-1"}); err != nil {
				t.Fatalf("Append: %v", err)
			}
		}
		if err := s.Append(ctx, AuditRecord{Kind: AuditRunStarted, SessionID: "s-1"}); !errors.Is(err, ErrAuditCapExceeded) {
			t.Fatalf("capped Append err = %v, want ErrAuditCapExceeded", err)
		}
		var count int
		for _, err := range s.Read(ctx, "s-1") {
			if err != nil {
				t.Fatalf("Read: %v", err)
			}
			count++
		}
		if count != 2 {
			t.Fatalf("retained records = %d, want 2: the chain must stay intact", count)
		}
	})

	t.Run("compaction append past the cap is refused", func(t *testing.T) {
		s := NewMemoryAuditLog(WithMemoryAuditCap(1))
		ctx := context.Background()
		if err := s.Append(ctx, AuditRecord{Kind: AuditRunStarted, SessionID: "s-1"}); err != nil {
			t.Fatalf("Append: %v", err)
		}
		inserted, err := s.AppendCompactionAudit(ctx, AuditRecord{
			Kind:       AuditCompacted,
			SessionID:  "s-1",
			Compaction: &CompactionAudit{PublicationID: "pub-1"},
		})
		if inserted || !errors.Is(err, ErrAuditCapExceeded) {
			t.Fatalf("capped compaction append = (%v, %v), want (false, ErrAuditCapExceeded)", inserted, err)
		}
	})
}

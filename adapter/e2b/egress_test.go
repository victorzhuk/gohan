package e2b

import (
	"testing"

	"github.com/victorzhuk/gohan/core/stores"
)

func TestEgressDenialObserved(t *testing.T) {
	r := NewRecorder()
	r.RecordDenial()

	if got := r.Denied(); got != 1 {
		t.Fatalf("Denied %d", got)
	}
	kinds := r.Kinds()
	want := []stores.AuditKind{stores.AuditEgressDenied}
	if len(kinds) != 1 || kinds[0] != want[0] {
		t.Fatalf("Kinds %v", kinds)
	}

	r.Reset()
	if got := r.Denied(); got != 0 {
		t.Fatalf("Denied after reset %d", got)
	}
	if got := r.Kinds(); len(got) != 0 {
		t.Fatalf("Kinds after reset %v", got)
	}
}

package docker

import (
	"testing"

	"github.com/victorzhuk/gohan/core/types"
)

// TestPolicyResourceLimits pins the policy-to-limits mapping: CPU and
// Memory parse onto the resource values, Disk maps onto the daemon's
// per-container storage option with the same unparsable-means-off rule,
// and PidsLimit always carries the constant cap because the policy
// cannot express one.
func TestPolicyResourceLimits(t *testing.T) {
	t.Run("cpu-memory-pids", func(t *testing.T) {
		r := resources(types.SandboxPolicy{CPU: "500m", Memory: "256m"})
		if r.NanoCPUs != 5e8 {
			t.Fatalf("NanoCPUs = %d, want 500000000", r.NanoCPUs)
		}
		if r.Memory != 256<<20 {
			t.Fatalf("Memory = %d, want %d", r.Memory, 256<<20)
		}
		if r.PidsLimit == nil || *r.PidsLimit != defaultPidsLimit {
			t.Fatalf("PidsLimit = %v, want %d", r.PidsLimit, defaultPidsLimit)
		}
	})
	t.Run("unset-cpu-memory-stay-off", func(t *testing.T) {
		r := resources(types.SandboxPolicy{})
		if r.NanoCPUs != 0 || r.Memory != 0 {
			t.Fatalf("zero policy produced NanoCPUs %d Memory %d, want both off", r.NanoCPUs, r.Memory)
		}
	})
	t.Run("disk-maps-to-storage-opt", func(t *testing.T) {
		st := storageOpt(types.SandboxPolicy{Disk: "1g"})
		if st["size"] != "1073741824" {
			t.Fatalf("StorageOpt size = %q, want 1073741824", st["size"])
		}
	})
	t.Run("unset-and-invalid-disk-stay-off", func(t *testing.T) {
		for _, disk := range []string{"", "abc", "0g", "-1g"} {
			if st := storageOpt(types.SandboxPolicy{Disk: disk}); st != nil {
				t.Fatalf("Disk %q produced StorageOpt %v, want none", disk, st)
			}
		}
	})
}

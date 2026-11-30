package docker

import (
	"errors"
	"strconv"
	"testing"

	"github.com/victorzhuk/gohan/core/types"
)

// TestPolicyResourceLimits pins the policy-to-limits mapping: CPU and
// Memory parse onto the resource values, Disk maps onto the daemon's
// per-container storage option, PidsLimit always carries the constant
// cap, only the empty string leaves the limits off, whitespace-only
// values are refused, whitespace-padded valid values parse, and every
// other value that cannot yield a positive representable daemon limit is
// refused instead of running the workload without the bound.
func TestPolicyResourceLimits(t *testing.T) {
	t.Run("cpu-memory-pids", func(t *testing.T) {
		r, err := resources(types.SandboxPolicy{CPU: "500m", Memory: "256m"})
		if err != nil {
			t.Fatalf("resources: %v", err)
		}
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
	t.Run("empty-string-stays-off", func(t *testing.T) {
		for _, p := range []types.SandboxPolicy{
			{},
			{CPU: "", Memory: ""},
		} {
			r, err := resources(p)
			if err != nil {
				t.Fatalf("resources(CPU %q, Memory %q) error = %v, want nil", p.CPU, p.Memory, err)
			}
			if r.NanoCPUs != 0 || r.Memory != 0 {
				t.Fatalf("CPU %q Memory %q produced NanoCPUs %d Memory %d, want both off", p.CPU, p.Memory, r.NanoCPUs, r.Memory)
			}
		}
		st, err := storageOpt(types.SandboxPolicy{})
		if err != nil || st != nil {
			t.Fatalf("unset Disk produced StorageOpt %v error %v, want none", st, err)
		}
	})
	t.Run("whitespace-padded-limits-parse", func(t *testing.T) {
		r, err := resources(types.SandboxPolicy{CPU: " 500m ", Memory: "\t256m\n"})
		if err != nil {
			t.Fatalf("padded resources: %v", err)
		}
		if r.NanoCPUs != 5e8 {
			t.Fatalf("NanoCPUs = %d, want 500000000", r.NanoCPUs)
		}
		if r.Memory != 256<<20 {
			t.Fatalf("Memory = %d, want %d", r.Memory, 256<<20)
		}
		st, err := storageOpt(types.SandboxPolicy{Disk: " 1g "})
		if err != nil {
			t.Fatalf("padded storageOpt: %v", err)
		}
		if st["size"] != "1073741824" {
			t.Fatalf("StorageOpt size = %q, want 1073741824", st["size"])
		}
	})
	t.Run("disk-maps-to-storage-opt", func(t *testing.T) {
		st, err := storageOpt(types.SandboxPolicy{Disk: "1g"})
		if err != nil {
			t.Fatalf("storageOpt: %v", err)
		}
		if st["size"] != "1073741824" {
			t.Fatalf("StorageOpt size = %q, want 1073741824", st["size"])
		}
	})
	t.Run("valid-limits-accepted", func(t *testing.T) {
		for _, limit := range []string{"1", "500m"} {
			if _, err := resources(types.SandboxPolicy{CPU: limit}); err != nil {
				t.Errorf("CPU %q: %v", limit, err)
			}
		}
		for _, limit := range []string{"1", "1g"} {
			if _, err := resources(types.SandboxPolicy{Memory: limit}); err != nil {
				t.Errorf("Memory %q: %v", limit, err)
			}
		}
		if _, err := storageOpt(types.SandboxPolicy{Disk: "1g"}); err != nil {
			t.Errorf("Disk 1g: %v", err)
		}
	})
	t.Run("representable-byte-boundaries-kept", func(t *testing.T) {
		st, err := storageOpt(types.SandboxPolicy{Disk: "9223372036854775807"})
		if err != nil {
			t.Fatalf("max whole bytes error = %v, want nil", err)
		}
		if st["size"] != "9223372036854775807" {
			t.Fatalf("StorageOpt size = %q, want 9223372036854775807", st["size"])
		}
		st, err = storageOpt(types.SandboxPolicy{Disk: "8388607t"})
		if err != nil {
			t.Fatalf("largest whole tebibyte error = %v, want nil", err)
		}
		if want := strconv.FormatInt(int64(8388607)*(1<<40), 10); st["size"] != want {
			t.Fatalf("StorageOpt size = %q, want %q", st["size"], want)
		}
	})
	t.Run("sub-nanocore-floor-kept", func(t *testing.T) {
		r, err := resources(types.SandboxPolicy{CPU: "0.000000002"})
		if err != nil {
			t.Fatalf("two-nanocore CPU error = %v, want nil", err)
		}
		if r.NanoCPUs <= 0 {
			t.Fatalf("NanoCPUs = %d, want a positive representable limit", r.NanoCPUs)
		}
	})
	t.Run("unparsable-limits-refused", func(t *testing.T) {
		for _, limit := range []string{"1GB", "abc", "0", "0g", "-1g", " ", "\t\n"} {
			if _, err := resources(types.SandboxPolicy{CPU: limit}); !errors.Is(err, errUnparsableLimit) {
				t.Errorf("CPU %q: err = %v, want errUnparsableLimit", limit, err)
			}
			if _, err := resources(types.SandboxPolicy{Memory: limit}); !errors.Is(err, errUnparsableLimit) {
				t.Errorf("Memory %q: err = %v, want errUnparsableLimit", limit, err)
			}
			if _, err := storageOpt(types.SandboxPolicy{Disk: limit}); !errors.Is(err, errUnparsableLimit) {
				t.Errorf("Disk %q: err = %v, want errUnparsableLimit", limit, err)
			}
		}
	})
}

// TestPolicyLimitRefusals pins the representability boundary: a limit
// that parses but cannot yield a positive representable daemon limit is
// refused the same as one that does not parse at all.
func TestPolicyLimitRefusals(t *testing.T) {
	t.Run("non-finite-cpu-refused", func(t *testing.T) {
		for _, cpu := range []string{"NaN", "nan", "Inf", "+Inf", "-Inf", "infinity"} {
			if _, err := resources(types.SandboxPolicy{CPU: cpu}); !errors.Is(err, errUnparsableLimit) {
				t.Errorf("CPU %q: err = %v, want errUnparsableLimit", cpu, err)
			}
		}
	})
	t.Run("sub-nanocore-cpu-refused", func(t *testing.T) {
		for _, cpu := range []string{"0.0000000004", "1e-12"} {
			if _, err := resources(types.SandboxPolicy{CPU: cpu}); !errors.Is(err, errUnparsableLimit) {
				t.Errorf("CPU %q: err = %v, want errUnparsableLimit", cpu, err)
			}
		}
	})
	t.Run("overflowing-cpu-refused", func(t *testing.T) {
		for _, cpu := range []string{"1e30", "9e18"} {
			if _, err := resources(types.SandboxPolicy{CPU: cpu}); !errors.Is(err, errUnparsableLimit) {
				t.Errorf("CPU %q: err = %v, want errUnparsableLimit", cpu, err)
			}
		}
	})
	t.Run("out-of-range-memory-refused", func(t *testing.T) {
		for _, mem := range []string{"NaN", "9223372036854775808"} {
			if _, err := resources(types.SandboxPolicy{Memory: mem}); !errors.Is(err, errUnparsableLimit) {
				t.Errorf("Memory %q: err = %v, want errUnparsableLimit", mem, err)
			}
		}
	})
	t.Run("overflowing-byte-products-refused", func(t *testing.T) {
		for _, disk := range []string{"8388608t", "16777216t"} {
			st, err := storageOpt(types.SandboxPolicy{Disk: disk})
			if !errors.Is(err, errUnparsableLimit) {
				t.Errorf("Disk %q: err = %v, want errUnparsableLimit", disk, err)
			}
			if st != nil {
				t.Errorf("Disk %q produced StorageOpt %v, want none on error", disk, st)
			}
		}
	})
}

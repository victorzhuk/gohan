// Package std holds the default policies and helpers the driver wires in:
// every default, matcher, preset or policy value lives here, not in core.
package std

import (
	"encoding/json"
	"fmt"
	"sort"

	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/internal/toolmanifest"
)

// manifestVersion is the pinned-file schema version. Any change to the
// hash algorithm or the file shape bumps it.
const manifestVersion = 1

// ToolManifestHash pins a tool's identity: SHA-256 over the name,
// description, schema, effect, required scopes and trust, joined with newlines.
// The algorithm and field set are frozen here; a change is a manifest
// version bump and a re-review of every pinned set, like a lockfile bump.
func ToolManifestHash(spec types.ToolSpec) string {
	return toolmanifest.ToolManifestHash(spec)
}

// PinnedTool is one entry of a pinned manifest.
type PinnedTool = types.PinnedTool

// PinnedManifest is the pinned-file shape. MarshalManifest writes it;
// ParseManifest reads it back. The shape is frozen at version 1. The value
// type lives on the floor; this alias keeps the std API stable.
type PinnedManifest = types.PinnedManifest

// ManifestOf hashes every spec into a name → hash map.
func ManifestOf(specs []types.ToolSpec) map[string]string {
	return toolmanifest.ManifestOf(specs)
}

// MarshalManifest renders the pinned file for a tool set, entries sorted
// by name for byte-stable output.
func MarshalManifest(specs []types.ToolSpec) ([]byte, error) {
	names := make([]string, 0, len(specs))
	byName := ManifestOf(specs)
	for name := range byName {
		names = append(names, name)
	}
	sort.Strings(names)
	pm := PinnedManifest{Version: manifestVersion, Tools: make([]PinnedTool, 0, len(names))}
	for _, name := range names {
		pm.Tools = append(pm.Tools, PinnedTool{Name: name, Hash: byName[name]})
	}
	return json.Marshal(pm)
}

// ParseManifest reads a pinned file back into a name → hash map. A
// version other than the frozen one is rejected.
func ParseManifest(data []byte) (map[string]string, error) {
	var pm PinnedManifest
	if err := json.Unmarshal(data, &pm); err != nil {
		return nil, fmt.Errorf("parse pinned manifest: %w", err)
	}
	if pm.Version != manifestVersion {
		return nil, fmt.Errorf("pinned manifest version %d, want %d", pm.Version, manifestVersion)
	}
	m := make(map[string]string, len(pm.Tools))
	for _, t := range pm.Tools {
		if t.Name == "" {
			return nil, fmt.Errorf("parse pinned manifest: empty tool name")
		}
		if t.Hash == "" {
			return nil, fmt.Errorf("parse pinned manifest: %q has an empty hash", t.Name)
		}
		if _, dup := m[t.Name]; dup {
			return nil, fmt.Errorf("parse pinned manifest: duplicate tool %q", t.Name)
		}
		m[t.Name] = t.Hash
	}
	return m, nil
}

// CheckPinnedManifest fails with ErrManifestDrift on the first pinned
// tool whose hash changed or that is no longer registered: a changed
// upstream spec must be re-reviewed before the build proceeds. Unpinned
// current tools are the rename rule's territory, not the hash check's.
func CheckPinnedManifest(pinned, current map[string]string) error {
	names := make([]string, 0, len(pinned))
	for name := range pinned {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		h, ok := current[name]
		if !ok || h != pinned[name] {
			return types.ErrManifestDrift{Tool: name}
		}
	}
	return nil
}

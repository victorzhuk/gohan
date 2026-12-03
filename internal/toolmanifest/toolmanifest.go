// Package toolmanifest pins a tool's identity for the release manifest
// and the pinned-file check. Adapters must not import this package: the
// public hash API lives on std, which delegates here.
package toolmanifest

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/victorzhuk/gohan/core/types"
)

// ToolManifestHash pins a tool's identity: SHA-256 over the name,
// description, schema, effect, required scopes and trust, joined with newlines.
// The algorithm and field set are frozen here; a change is a manifest
// version bump and a re-review of every pinned set, like a lockfile bump.
func ToolManifestHash(spec types.ToolSpec) string {
	h := sha256.Sum256([]byte(strings.Join([]string{
		spec.Name,
		spec.Description,
		string(spec.Schema),
		fmt.Sprint(int(spec.Effect)),
		strings.Join(spec.RequiredScopes, ","),
		fmt.Sprint(int(spec.Trust)),
	}, "\n")))
	return hex.EncodeToString(h[:])
}

// ManifestOf hashes every spec into a name → hash map.
func ManifestOf(specs []types.ToolSpec) map[string]string {
	m := make(map[string]string, len(specs))
	for _, s := range specs {
		m[s.Name] = ToolManifestHash(s)
	}
	return m
}

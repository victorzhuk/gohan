package gohan

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/internal/toolmanifest"
)

// ReleaseManifest is the release identity Build computes: a hash per
// section over what the build pinned. The Skills, Chains and Definitions
// sections have no source in M0 — skills and flowdef definitions are
// later milestones — so they are present but empty, and everything that
// exists today lands in Models, Prompts and Tools.
type ReleaseManifest struct {
	Models      map[string]string
	Prompts     map[string]string
	Tools       map[string]string
	Skills      map[string]string
	Chains      map[string]string
	Definitions map[string]string
}

// ID returns the release identity: SHA-256 over the canonical JSON of the
// manifest. Map keys sort, so the same inputs always yield the same ID.
func (m ReleaseManifest) ID() string {
	b, err := json.Marshal(m)
	if err != nil {
		return ""
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func hashString(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// computeReleaseManifest hashes what M0 can pin: the configured profile
// versions, every PromptSet string, and the referenced prompt bindings the
// registered flow definitions declare. The tool hashes come from the
// admitted tool specs through admitToolManifest; the absent sections stay
// empty and named.
func computeReleaseManifest(profiles map[string]types.ModelProfile, prompts chains.PromptSet, refs []PromptRef) ReleaseManifest {
	m := ReleaseManifest{
		Models:      map[string]string{},
		Prompts:     map[string]string{},
		Tools:       map[string]string{},
		Skills:      map[string]string{},
		Chains:      map[string]string{},
		Definitions: map[string]string{},
	}
	for name, p := range profiles {
		m.Models[name] = p.Version
	}
	for name, val := range chains.PromptFields(prompts) {
		m.Prompts[name] = hashString(val)
	}
	for _, ref := range refs {
		m.Prompts["ref:"+ref.Name+"/"+ref.Label] = hashString(ref.Name + "\x00" + ref.Label)
	}
	return m
}

// admitToolManifest hashes the tool specs every resolved flow admits and,
// when a pinned manifest is supplied, holds the pin against those hashes:
// a pinned tool that no flow admits, or whose admitted hash differs from
// the pin, fails the build with ErrManifestDrift. Two flows admitting one
// tool name under different specs fail the same way: the manifest names a
// tool once.
func admitToolManifest(native map[string]*resolvedNativeConfig, pinned *types.PinnedManifest) (map[string]string, error) {
	hashes := make(map[string]string)
	for _, cfg := range native {
		for _, spec := range cfg.specs {
			h := toolmanifest.ToolManifestHash(spec)
			if prev, seen := hashes[spec.Name]; seen && prev != h {
				return nil, types.ErrManifestDrift{Tool: spec.Name}
			}
			hashes[spec.Name] = h
		}
	}
	if pinned == nil {
		return hashes, nil
	}
	names := make([]string, 0, len(pinned.Tools))
	byName := make(map[string]string, len(pinned.Tools))
	for _, t := range pinned.Tools {
		names = append(names, t.Name)
		byName[t.Name] = t.Hash
	}
	sort.Strings(names)
	for _, name := range names {
		if h, ok := hashes[name]; !ok || h != byName[name] {
			return nil, types.ErrManifestDrift{Tool: name}
		}
	}
	return hashes, nil
}

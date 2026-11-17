package skills

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/guard"
)

// Metric names the catalog and the script tool emit; std/telemetry
// registers the same strings.
const (
	metricSkillRejected = "gohan.skill.rejected"
	metricManifestDrift = "gohan.tool.manifest_drift"
)

// Slot pins the catalog into the static prefix, so one refresh per run
// keeps the listing byte-stable however often the prompt assembles.
func (s *set) Slot() types.ContextSlot { return types.SlotStatic }

// Provide renders the catalog as one sorted "name: description" listing.
// Blocked skills never appear: a guard or drift rejection removed them
// from the available map, not just from this rendering.
func (s *set) Provide(ctx context.Context, ri types.RunInfo) ([]types.Block, error) {
	if s.buildErr != nil {
		return nil, s.buildErr
	}
	s.mu.Lock()
	if err := s.refreshLocked(ctx); err != nil {
		s.mu.Unlock()
		return nil, err
	}
	defer s.mu.Unlock()

	names := slices.Sorted(maps.Keys(s.metas))
	if len(names) == 0 {
		return nil, nil
	}
	lines := make([]string, len(names))
	for i, name := range names {
		lines[i] = name + ": " + s.metas[name].Description
	}
	return []types.Block{types.Text{
		BlockBase: types.BlockBase{Origin: types.Origin{Kind: types.OriginProvider, Name: "skills"}},
		Text:      strings.Join(lines, "\n"),
	}}, nil
}

// refreshLocked re-lists the source and rebuilds the available catalog.
// One bad skill disables only itself; the rest of the catalog survives.
func (s *set) refreshLocked(ctx context.Context) error {
	list, err := s.src.List(ctx)
	if err != nil {
		return err
	}
	s.metas = map[string]SkillMeta{}
	s.hashes = map[string]string{}
	tel := types.TelemetryFrom(ctx)
	listed := make(map[string]bool, len(list))
	for _, meta := range list {
		listed[meta.Name] = true
		if err := guard.CheckDescription(meta.Name, meta.Description); err != nil {
			delete(s.metas, meta.Name)
			delete(s.hashes, meta.Name)
			if tel != nil && s.countOnceLocked("rejected:description:"+meta.Name) {
				tel.Count(ctx, metricSkillRejected, 1, types.String("reason", "description"))
			}
			continue
		}
		if pin, ok := s.cfg.pinned[meta.Name]; ok && pin != meta.Hash {
			delete(s.metas, meta.Name)
			delete(s.hashes, meta.Name)
			s.countDriftLocked(ctx, tel, meta.Name)
			continue
		}
		s.metas[meta.Name] = meta
		s.hashes[meta.Name] = meta.Hash
	}
	for _, name := range slices.Sorted(maps.Keys(s.cfg.pinned)) {
		if !listed[name] {
			s.countDriftLocked(ctx, tel, name)
		}
	}
	return nil
}

// countDriftLocked emits the manifest-drift metric once per skill name,
// for a changed hash as well as for a pin that vanished from the source.
func (s *set) countDriftLocked(ctx context.Context, tel types.Telemetry, name string) {
	if tel == nil || !s.countOnceLocked("drift:"+name) {
		return
	}
	tel.Count(ctx, metricManifestDrift, 1, types.String("source", "skill"))
}

// countOnceLocked reports the first sighting of key, so a metric counts
// one skill once per process across refreshes.
func (s *set) countOnceLocked(key string) bool {
	if s.counted[key] {
		return false
	}
	s.counted[key] = true
	return true
}

// available returns a copy of the meta behind name, false when the skill
// is unknown, guard-rejected or drifted out.
func (s *set) available(name string) (SkillMeta, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	meta, ok := s.metas[name]
	if !ok {
		return SkillMeta{}, false
	}
	meta.RequiredTools = slices.Clone(meta.RequiredTools)
	return meta, true
}

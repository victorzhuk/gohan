package gohan

import "github.com/victorzhuk/gohan/core/types"

// SkillSet is the floor port a skills registration exposes to Build: the
// pinned hashes and required-tool declarations of its catalog.
type SkillSet interface {
	SkillHashes() map[string]string
	RequiredTools() map[string][]string
}

// skillHashes copies the registered catalog's hash projection so Explain
// never aliases the source's map. Without a registration it is empty.
func (s *Stack) skillHashes() map[string]string {
	if s.skillSet == nil {
		return map[string]string{}
	}
	src := s.skillSet.SkillHashes()
	out := make(map[string]string, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

// flowLoadsSkills reports whether the flow registers the load_skill tool:
// the only registration the skill required-tools check gates.
func flowLoadsSkills(tools []types.ToolSpec) bool {
	for _, t := range tools {
		if t.Name == "load_skill" {
			return true
		}
	}
	return false
}

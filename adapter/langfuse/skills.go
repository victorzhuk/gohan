package langfuse

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/skills"
)

// NewSkillSource returns a remote skill source over the Langfuse
// skills API. Every skill it returns is Untrusted: instructions only,
// no scripts.
func NewSkillSource(opts ...Option) (skills.SkillSource, error) {
	cfg, err := newConfig(opts...)
	if err != nil {
		return nil, err
	}
	return skillSource{client: newClient(cfg)}, nil
}

type skillSource struct {
	client *client
}

type skillMetaRow struct {
	Name              string   `json:"name"`
	Description       string   `json:"description"`
	Tags              []string `json:"tags"`
	LatestVersion     int      `json:"latestVersion"`
	ProductionVersion int      `json:"productionVersion"`
}

type skillListResponse struct {
	Data []skillMetaRow `json:"data"`
	Meta pageMeta       `json:"meta"`
}

type skillFile struct {
	Path        string `json:"path"`
	SHA256Hash  string `json:"sha256Hash"`
	Content     string `json:"content,omitempty"`
	ContentType string `json:"contentType,omitempty"`
}

type skillResponse struct {
	Name        string      `json:"name"`
	Description string      `json:"description"`
	Frontmatter string      `json:"frontmatter"`
	Version     int         `json:"version"`
	Tags        []string    `json:"tags"`
	Labels      []string    `json:"labels"`
	Files       []skillFile `json:"files"`
}

type skillContentResponse struct {
	Data []struct {
		SHA256Hash string `json:"sha256Hash"`
		Content    string `json:"content"`
	} `json:"data"`
}

// skillHash pins the release-manifest identity of one skill version.
func skillHash(name string, version int) string {
	sum := sha256.Sum256([]byte(name + "\x00" + strconv.Itoa(version)))
	return hex.EncodeToString(sum[:])
}

func (s skillSource) List(ctx context.Context) ([]skills.SkillMeta, error) {
	var metas []skills.SkillMeta
	for page := 1; ; page++ {
		q := url.Values{}
		q.Set("page", strconv.Itoa(page))
		q.Set("limit", "100")
		var res skillListResponse
		if err := s.client.get(ctx, "list skills", "/skills?"+q.Encode(), &res); err != nil {
			return nil, err
		}
		for _, row := range res.Data {
			metas = append(metas, skills.SkillMeta{
				Name:        row.Name,
				Description: row.Description,
				Trust:       types.Untrusted,
				Hash:        skillHash(row.Name, row.ProductionVersion),
			})
		}
		if page >= res.Meta.TotalPages {
			break
		}
	}
	return metas, nil
}

func (s skillSource) Load(ctx context.Context, name string) (skills.Skill, error) {
	res, err := s.fetchSkill(ctx, name)
	if err != nil {
		return skills.Skill{}, err
	}
	if len(res.Files) == 0 {
		return skills.Skill{}, fmt.Errorf("gohan/langfuse: skill %q: no files", name)
	}
	bodyIdx := -1
	for i, f := range res.Files {
		if f.Path == "SKILL.md" {
			bodyIdx = i
			break
		}
	}
	if bodyIdx < 0 {
		bodyIdx = 0
	}
	body, err := s.fileContent(ctx, name, res.Files[bodyIdx])
	if err != nil {
		return skills.Skill{}, err
	}
	resources := make([]string, 0, len(res.Files)-1)
	for i, f := range res.Files {
		if i != bodyIdx {
			resources = append(resources, f.Path)
		}
	}
	return skills.Skill{
		SkillMeta: skillMeta(res),
		Body:      body,
		Resources: resources,
	}, nil
}

func (s skillSource) Resource(ctx context.Context, name, path string) (io.ReadCloser, error) {
	if resourceEscapes(path) {
		return nil, fmt.Errorf("gohan/langfuse: skill %q: path escapes the skill directory: %q", name, path)
	}
	res, err := s.fetchSkill(ctx, name)
	if err != nil {
		return nil, err
	}
	for _, f := range res.Files {
		if f.Path != path {
			continue
		}
		content, err := s.fileContent(ctx, name, f)
		if err != nil {
			return nil, err
		}
		return io.NopCloser(strings.NewReader(content)), nil
	}
	return nil, fmt.Errorf("gohan/langfuse: skill %q: resource %q: %w", name, path, ErrNotFound)
}

func (s skillSource) fetchSkill(ctx context.Context, name string) (skillResponse, error) {
	path := "/skills/" + url.PathEscape(name)
	if s.client.label != "" {
		q := url.Values{}
		q.Set("label", s.client.label)
		path += "?" + q.Encode()
	}
	var res skillResponse
	if err := s.client.get(ctx, "load skill", path, &res); err != nil {
		return skillResponse{}, err
	}
	return res, nil
}

func (s skillSource) fileContent(ctx context.Context, name string, f skillFile) (string, error) {
	if f.Content != "" {
		return f.Content, nil
	}
	q := url.Values{}
	q.Set("sha256Hashes", f.SHA256Hash)
	var res skillContentResponse
	if err := s.client.get(ctx, "skill file content", "/skills/files/content?"+q.Encode(), &res); err != nil {
		return "", err
	}
	for _, c := range res.Data {
		if c.SHA256Hash == f.SHA256Hash {
			return c.Content, nil
		}
	}
	return "", fmt.Errorf("gohan/langfuse: skill %q: file %q: content %s not returned", name, f.Path, f.SHA256Hash)
}

func skillMeta(res skillResponse) skills.SkillMeta {
	return skills.SkillMeta{
		Name:        res.Name,
		Description: res.Description,
		Trust:       types.Untrusted,
		Hash:        skillHash(res.Name, res.Version),
	}
}

// resourceEscapes rejects paths that leave the skill directory:
// absolute paths and any ".." segment.
func resourceEscapes(path string) bool {
	if filepath.IsAbs(path) {
		return true
	}
	for _, seg := range strings.Split(filepath.ToSlash(path), "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

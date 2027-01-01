package langfuse

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"sort"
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

// skillContentHash pins a skill by its file tree's content digests: each
// file path paired with its sha256 hash in path order, independent of the
// version label it was resolved under.
func skillContentHash(files []skillFile) string {
	sorted := append([]skillFile(nil), files...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Path < sorted[j].Path })
	h := sha256.New()
	for _, f := range sorted {
		_, _ = h.Write([]byte(strconv.Itoa(len(f.Path))))
		_, _ = h.Write([]byte{':'})
		_, _ = h.Write([]byte(f.Path))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(strings.ToLower(f.SHA256Hash)))
		_, _ = h.Write([]byte{'\n'})
	}
	return hex.EncodeToString(h.Sum(nil))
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
			skill, err := s.fetchSkill(ctx, row.Name)
			if err != nil {
				return nil, err
			}
			if skill.Name == "" {
				skill.Name = row.Name
			}
			if skill.Description == "" {
				skill.Description = row.Description
			}
			metas = append(metas, skillMeta(skill))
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
	content := f.Content
	if content == "" {
		q := url.Values{}
		q.Set("sha256Hashes", f.SHA256Hash)
		var res skillContentResponse
		if err := s.client.get(ctx, "skill file content", "/skills/files/content?"+q.Encode(), &res); err != nil {
			return "", err
		}
		found := false
		for _, c := range res.Data {
			if c.SHA256Hash == f.SHA256Hash {
				content = c.Content
				found = true
				break
			}
		}
		if !found {
			return "", fmt.Errorf("gohan/langfuse: skill %q: file %q: content %s not returned", name, f.Path, f.SHA256Hash)
		}
	}
	if err := verifyContent(name, f, content); err != nil {
		return "", err
	}
	return content, nil
}

// verifyContent checks the downloaded bytes against the file's sha256
// pin before the content reaches the caller.
func verifyContent(name string, f skillFile, content string) error {
	if f.SHA256Hash == "" {
		return fmt.Errorf("gohan/langfuse: skill %q: file %q: missing sha256 pin", name, f.Path)
	}
	sum := sha256.Sum256([]byte(content))
	if !strings.EqualFold(hex.EncodeToString(sum[:]), f.SHA256Hash) {
		return fmt.Errorf("gohan/langfuse: skill %q: file %q: content digest mismatch", name, f.Path)
	}
	return nil
}

func skillMeta(res skillResponse) skills.SkillMeta {
	return skills.SkillMeta{
		Name:        res.Name,
		Description: res.Description,
		Trust:       types.Untrusted,
		Hash:        skillContentHash(res.Files),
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

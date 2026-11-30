package e2b

import (
	"context"
	"fmt"

	"github.com/victorzhuk/gohan/core/types"
)

const (
	metadataAdapterKey   = "gohan.adapter"
	metadataAdapterValue = "e2b"
)

// Sandbox opens E2B sandboxes through the control plane.
type Sandbox struct {
	cfg config
	c   *client
}

// New builds a Sandbox, resolving configuration from options over
// environment. A missing API credential fails here.
func New(opts ...Option) (*Sandbox, error) {
	cfg, err := newConfig(opts...)
	if err != nil {
		return nil, err
	}
	return &Sandbox{cfg: cfg, c: newClient(cfg)}, nil
}

// Open creates one sandbox. An empty ref creates from the configured
// template; a non-empty ref is a snapshot id the provider consumes in
// the template position.
func (s *Sandbox) Open(ctx context.Context, ref types.WorkspaceRef, p types.SandboxPolicy) (types.Workspace, error) {
	template := s.cfg.template
	if ref != "" {
		template = string(ref)
	}
	if template == "" {
		return nil, ErrNoTemplate
	}
	network := networkForPolicy(p)
	req := createRequest{
		TemplateID:          template,
		Metadata:            map[string]string{metadataAdapterKey: metadataAdapterValue},
		AllowInternetAccess: network.AllowInternetAccess,
	}
	if len(network.AllowOut) > 0 || len(network.DenyOut) > 0 {
		// The create-time network schema has no allow_internet_access field;
		// the flag belongs on the request itself.
		network.AllowInternetAccess = nil
		req.Network = &network
	}
	info, err := s.c.create(ctx, req)
	if err != nil {
		if ref != "" {
			return nil, fmt.Errorf("gohan/e2b: create sandbox from ref %q: %w", ref, err)
		}
		return nil, fmt.Errorf("gohan/e2b: create sandbox: %w", err)
	}
	domain := info.Domain
	if domain == "" {
		domain = s.cfg.sandboxDomain
	}
	return &workspace{
		c:       s.c,
		id:      info.SandboxID,
		envd:    newEnvdClient(info.SandboxID, info.EnvdAccessToken, domain),
		maxExec: p.MaxExecTime,
	}, nil
}

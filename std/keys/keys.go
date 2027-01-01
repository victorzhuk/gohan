// Package keys provides ProviderKeySource implementations backed by the
// environment or an in-memory map. The tenant for key selection always comes
// from the principal in the context; a tenant named in tool arguments or flow
// input never selects another tenant's key, and a key that fails
// authentication fails the call instead of falling through to another key.
package keys

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/types"
)

// platformTenant is the map key and env placeholder for the platform
// account's own credentials.
const platformTenant = ""

// EnvSource resolves credentials from environment variables. The variable
// for a tenant key is GOHAN_<PROFILE>_<TENANT>_KEY; the platform key is
// GOHAN_<PROFILE>_KEY. Names are upper-cased: letters and digits pass
// through, every other character becomes an underscore plus its two-digit
// hex code (a literal underscore becomes _5F), so foo.bar, foo_bar and
// foo-bar name three distinct variables. A tenant whose name carries
// anything but letters and digits therefore needs its variable renamed to
// the escaped form; runes beyond the Latin-1 range cannot be encoded and
// the tenant selects no key.
type EnvSource struct {
	// Lookup reads one environment variable. nil uses os.LookupEnv.
	Lookup func(string) (string, bool)

	// Profiles maps profile names to their profiles so KeyMode drives the
	// selection; a profile absent from the map selects TenantOrPlatformKey.
	Profiles map[string]types.ModelProfile
}

// ProviderKey selects the credential for the principal's tenant according to
// the profile's KeyMode. It returns types.ErrNoPrincipal when the mode needs a
// tenant and the context has no principal, and types.ErrNoProviderKey when the
// selected mode has no live key.
func (s EnvSource) ProviderKey(ctx context.Context, profile, _ string) (types.ProviderCredential, error) {
	lookup := s.Lookup
	if lookup == nil {
		lookup = os.LookupEnv
	}
	tenants, err := s.tenants(ctx, profile)
	if err != nil {
		return types.ProviderCredential{}, err
	}
	for _, tenant := range tenants {
		name, ok := envName(profile, tenant)
		if !ok {
			continue
		}
		token, ok := lookup(name)
		if !ok || len(token) == 0 {
			continue
		}
		return types.ProviderCredential{ID: name, Token: token}, nil
	}
	return types.ProviderCredential{}, fmt.Errorf("%w: profile %q", types.ErrNoProviderKey, profile)
}

func (s EnvSource) tenants(ctx context.Context, profile string) ([]string, error) {
	mode := types.TenantOrPlatformKey
	if p, ok := s.Profiles[profile]; ok {
		mode = p.Keys
	}
	principal, ok := gohan.PrincipalFrom(ctx)
	tenant := platformTenant
	if ok {
		tenant = principal.Tenant
	}
	switch mode {
	case types.PlatformKey:
		return []string{platformTenant}, nil
	case types.TenantKey:
		if !ok {
			return nil, types.ErrNoPrincipal
		}
		if tenant == platformTenant {
			return nil, fmt.Errorf("%w: profile %q", types.ErrNoProviderKey, profile)
		}
		return []string{tenant}, nil
	default:
		if tenant != platformTenant {
			return []string{tenant, platformTenant}, nil
		}
		return []string{platformTenant}, nil
	}
}

func envName(profile, tenant string) (string, bool) {
	p, ok := envSegment(profile)
	if !ok || p == "" {
		return "", false
	}
	if tenant == platformTenant {
		return "GOHAN_" + p + "_KEY", true
	}
	t, ok := envSegment(tenant)
	if !ok || t == "" {
		return "", false
	}
	return "GOHAN_" + p + "_" + t + "_KEY", true
}

// envSegment renders one name into an env-variable segment. Letters and
// digits pass through upper-cased; every other rune with a code point up
// to 0xFF becomes an underscore plus its two uppercase hex digits. A
// wider rune refuses the name. The escape keeps the mapping injective:
// foo.bar, foo_bar and foo-bar resolve three distinct variables, so one
// tenant never selects another tenant's credential.
func envSegment(name string) (string, bool) {
	var b strings.Builder
	for _, r := range strings.ToUpper(name) {
		switch {
		case r >= 'A' && r <= 'Z' || r >= '0' && r <= '9':
			b.WriteRune(r)
		case r <= 0xFF:
			fmt.Fprintf(&b, "_%02X", r)
		default:
			return "", false
		}
	}
	return b.String(), true
}

// MapSource resolves credentials from an in-memory table. Keys maps a
// profile name to a tenant-keyed table; the platform account uses the empty
// tenant. Only the tenant in the context's principal is reachable: a
// tenant named elsewhere in the request selects nothing.
type MapSource struct {
	Profiles map[string]types.ModelProfile
	Keys     map[string]map[string]types.ProviderCredential

	// Validate, when set, checks each candidate credential. A validation
	// failure is returned as-is: the selection never falls through to
	// another tenant or the platform account on an auth error.
	Validate func(ctx context.Context, profile string, c types.ProviderCredential) error

	// Now reports the time used to judge ExpiresAt; time.Now when nil.
	Now func() time.Time
}

// ProviderKey selects the credential for the principal's tenant according to
// the profile's KeyMode. It returns types.ErrNoProviderKey when the selected
// mode has no live key and types.ErrNoPrincipal when the mode needs a tenant
// but the context carries no principal.
func (s MapSource) ProviderKey(ctx context.Context, profile, _ string) (types.ProviderCredential, error) {
	tenants, err := s.tenants(ctx, profile)
	if err != nil {
		return types.ProviderCredential{}, err
	}
	table := s.Keys[profile]
	now := s.Now
	if now == nil {
		now = time.Now
	}
	for _, tenant := range tenants {
		c, ok := table[tenant]
		if !ok || c.Token == "" || !c.ExpiresAt.IsZero() && !c.ExpiresAt.After(now()) {
			continue
		}
		if s.Validate != nil {
			if err := s.Validate(ctx, profile, c); err != nil {
				return types.ProviderCredential{}, err
			}
		}
		return c, nil
	}
	return types.ProviderCredential{}, fmt.Errorf("%w: profile %q", types.ErrNoProviderKey, profile)
}

func (s MapSource) tenants(ctx context.Context, profile string) ([]string, error) {
	mode := types.TenantOrPlatformKey
	if p, ok := s.Profiles[profile]; ok {
		mode = p.Keys
	}
	principal, ok := gohan.PrincipalFrom(ctx)
	tenant := platformTenant
	if ok {
		tenant = principal.Tenant
	}
	switch mode {
	case types.PlatformKey:
		return []string{platformTenant}, nil
	case types.TenantKey:
		if !ok {
			return nil, types.ErrNoPrincipal
		}
		if tenant == platformTenant {
			return nil, fmt.Errorf("%w: profile %q", types.ErrNoProviderKey, profile)
		}
		return []string{tenant}, nil
	default:
		if !ok {
			return []string{platformTenant}, nil
		}
		return []string{tenant, platformTenant}, nil
	}
}

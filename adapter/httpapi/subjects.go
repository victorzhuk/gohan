package httpapi

import (
	"context"

	"github.com/victorzhuk/gohan/adapter/httpapi/gen"
	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/types"
)

func (a *api) EraseSubject(ctx context.Context, params gen.EraseSubjectParams) (gen.EraseSubjectRes, error) {
	p, _ := gohan.PrincipalFrom(ctx)
	rep, err := a.stack.EraseSubject(ctx, p.Tenant, params.ID)
	if err != nil {
		return nil, err
	}
	return &gen.EraseReport{
		Sessions: rep.Sessions,
		Entries:  rep.Entries,
		Outputs:  rep.Outputs,
		Grants:   rep.Grants,
		Held:     rep.Held,
		BlobRefs: rep.BlobRefs,
		Memory:   rep.Memory,
	}, nil
}

func (a *api) GetMemory(ctx context.Context, params gen.GetMemoryParams) (gen.GetMemoryRes, error) {
	p, _ := gohan.PrincipalFrom(ctx)
	entries, err := a.stack.Memory(ctx, types.SessionOwner{Tenant: p.Tenant, Subject: params.Subject})
	if err != nil {
		return nil, err
	}
	list := make([]gen.MemoryEntry, 0, len(entries))
	for _, e := range entries {
		list = append(list, gen.MemoryEntry{
			ID:       e.ID,
			Value:    rawJSON(e.Value),
			RunID:    e.RunID,
			StoredAt: e.StoredAt,
			Version:  e.Version,
		})
	}
	return &gen.MemoryList{Entries: list}, nil
}

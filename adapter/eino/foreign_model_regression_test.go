package eino

import (
	"context"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

type ctxWatchModel struct {
	inner *fakeForeignModel
	done  chan struct{}
}

func (m *ctxWatchModel) Generate(ctx context.Context, msgs []*schema.Message, opts ...model.Option) (*schema.Message, error) {
	return m.inner.Generate(ctx, msgs, opts...)
}

func (m *ctxWatchModel) Stream(ctx context.Context, msgs []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	go func() {
		<-ctx.Done()
		close(m.done)
	}()
	return m.inner.Stream(ctx, msgs, opts...)
}

func (m *ctxWatchModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

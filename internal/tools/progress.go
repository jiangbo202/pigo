package tools

import "context"

type progressKey struct{}

// WithProgress binds updates to the tool call being applied.
func WithProgress(ctx context.Context, report func(context.Context, string) error) context.Context {
	return context.WithValue(ctx, progressKey{}, report)
}

func ReportProgress(ctx context.Context, text string) error {
	if report, ok := ctx.Value(progressKey{}).(func(context.Context, string) error); ok {
		return report(ctx, text)
	}
	return nil
}

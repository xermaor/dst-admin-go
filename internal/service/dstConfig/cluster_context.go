package dstConfig

import "context"

type clusterKey struct{}

// WithCluster pins the configured cluster selected at request or job acceptance.
func WithCluster(ctx context.Context, cluster string) context.Context {
	return context.WithValue(ctx, clusterKey{}, cluster)
}

// ClusterFor resolves the current configuration only for unscoped callers.
func ClusterFor(ctx context.Context, current func() string) string {
	if ctx != nil {
		if name, ok := ctx.Value(clusterKey{}).(string); ok && name != "" {
			return name
		}
	}
	return current()
}

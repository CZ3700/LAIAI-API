package relay

import (
	"context"
	"slices"
)

type vendorKey struct{}
type vendorScope struct {
	family    string
	providers []string
}

// WithVendorIngress narrows the normal candidate set to the actual provider
// codes permitted by a static ingress route. It never grants a new candidate.
func WithVendorIngress(ctx context.Context, family string, providers ...string) context.Context {
	return context.WithValue(ctx, vendorKey{}, vendorScope{family, slices.Clone(providers)})
}

func VendorFamily(ctx context.Context) string {
	scope, _ := ctx.Value(vendorKey{}).(vendorScope)
	return scope.family
}

// VendorProviders returns nil for unscoped requests and a non-nil list even
// for an empty (deny-all) scope.
func VendorProviders(ctx context.Context) []string {
	scope, ok := ctx.Value(vendorKey{}).(vendorScope)
	if !ok {
		return nil
	}
	return append([]string{}, scope.providers...)
}

func AllowsVendor(ctx context.Context, provider string) bool {
	scope, ok := ctx.Value(vendorKey{}).(vendorScope)
	return !ok || (provider != "" && slices.Contains(scope.providers, provider))
}

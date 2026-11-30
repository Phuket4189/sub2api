package service

import "context"

type configuredModelListingKey struct{}

// WithConfiguredModelListing limits native workbench discovery to the selected
// group's configured catalog. Static compatibility defaults are not evidence
// that a channel can serve a model. This marker stays inside the server.
func WithConfiguredModelListing(ctx context.Context) context.Context {
	return context.WithValue(ctx, configuredModelListingKey{}, true)
}

func ConfiguredModelListing(ctx context.Context) bool {
	value, _ := ctx.Value(configuredModelListingKey{}).(bool)
	return value
}

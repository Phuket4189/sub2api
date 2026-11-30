package service

import (
	"context"
	"errors"
)

// The vendor protocol is intentionally NOT guessed. Add a real adapter only
// after its current official protocol, enterprise authorization and sandbox
// credentials have been obtained and verified. No production mock is wired.
var ErrInvoiceProviderUnconfigured = errors.New("invoice provider is not configured")

type InvoiceIssueCommand struct {
	RequestNo   string // Stable vendor business key; reuse it for reconciliation.
	Buyer       InvoiceTitle
	Seller      InvoiceSellerSnapshot
	AmountFen   int64
	Currency    string
	InvoiceKind string
	Lines       []InvoiceIssueLine
}

// Tax classification and rates come from the enterprise's confirmed invoicing
// configuration, never from a guessed model name or the displayed currency sign.
type InvoiceIssueLine struct {
	Description           string
	TaxClassificationCode string
	TaxRate               string // Exact decimal ratio, for example supplied by official setup.
	AmountFen             int64
	TaxIncluded           bool
}

type InvoiceProviderResult struct {
	RequestNo         string
	ProviderReference string
	Status            string // accepted/processing/issued/rejected/unknown; not HTTP success.
	InvoiceNumber     string
}

type InvoiceProvider interface {
	Submit(context.Context, InvoiceIssueCommand) (InvoiceProviderResult, error)
	Query(context.Context, string) (InvoiceProviderResult, error)
	VerifyCallback(context.Context, map[string][]string, []byte) (InvoiceProviderResult, error)
}

// UnconfiguredInvoiceProvider cannot create, simulate, or acknowledge a tax invoice.
type UnconfiguredInvoiceProvider struct{}

func (UnconfiguredInvoiceProvider) Submit(context.Context, InvoiceIssueCommand) (InvoiceProviderResult, error) {
	return InvoiceProviderResult{}, ErrInvoiceProviderUnconfigured
}
func (UnconfiguredInvoiceProvider) Query(context.Context, string) (InvoiceProviderResult, error) {
	return InvoiceProviderResult{}, ErrInvoiceProviderUnconfigured
}
func (UnconfiguredInvoiceProvider) VerifyCallback(context.Context, map[string][]string, []byte) (InvoiceProviderResult, error) {
	return InvoiceProviderResult{}, ErrInvoiceProviderUnconfigured
}

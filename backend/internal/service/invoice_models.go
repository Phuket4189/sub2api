package service

import "time"

const invoiceMaxFen int64 = 1000000000000 // Bounded below JavaScript's safe integer limit.

const (
	InvoicePending   = "pending_review"
	InvoiceApproved  = "approved_waiting_provider"
	InvoiceCancelled = "cancelled"
	InvoiceRejected  = "rejected"
)

type InvoiceSettings struct {
	Enabled          bool   `json:"enabled"`
	PlannedProvider  string `json:"planned_provider"`
	SellerName       string `json:"seller_name"`
	SellerTaxID      string `json:"seller_tax_id"`
	Notice           string `json:"notice"`
	ConnectionStatus string `json:"connection_status"`
	CanIssue         bool   `json:"can_issue"`
}

type InvoiceTitle struct {
	ID    int64  `json:"id"`
	Kind  string `json:"kind"`
	Name  string `json:"name"`
	TaxID string `json:"tax_id"`
	Email string `json:"email"`
}

type InvoiceSource struct {
	ID           int64     `json:"id"`
	UserID       int64     `json:"user_id"`
	Reference    string    `json:"reference"`
	Description  string    `json:"description"`
	EvidenceRef  string    `json:"evidence_ref,omitempty"`
	AmountFen    int64     `json:"amount_fen"`
	ReservedFen  int64     `json:"reserved_fen"`
	IssuedFen    int64     `json:"issued_fen"`
	AvailableFen int64     `json:"available_fen"`
	Status       string    `json:"status"`
	CreatedAt    time.Time `json:"created_at"`
}

type InvoiceAllocation struct {
	SourceID  int64 `json:"source_id"`
	AmountFen int64 `json:"amount_fen"`
}

type InvoiceOrder struct {
	OrderID   int64     `json:"order_id"`
	AmountFen int64     `json:"amount_fen"`
	CreatedAt time.Time `json:"created_at"`
}

type InvoiceApplyInput struct {
	OrderIDs       []int64             `json:"order_ids,omitempty"`
	TitleID        int64               `json:"title_id"`
	IdempotencyKey string              `json:"idempotency_key"`
	Sources        []InvoiceAllocation `json:"sources"`
}

type InvoiceManualInput struct {
	PDF           []byte `json:"-"`
	Decision      string `json:"decision"`
	Note          string `json:"note"`
	InvoiceNumber string `json:"invoice_number"`
	InvoiceDate   string `json:"invoice_date"`
	AmountFen     int64  `json:"amount_fen"`
}

type InvoiceRequest struct {
	PDFFilename   string         `json:"pdf_filename"`
	Orders        []InvoiceOrder `json:"orders"`
	InvoiceNumber string         `json:"invoice_number"`
	InvoiceDate   string         `json:"invoice_date"`
	IssuedAt      *time.Time     `json:"issued_at"`
	IssuedBy      *int64         `json:"issued_by"`

	ID         int64                 `json:"id"`
	UserID     int64                 `json:"user_id"`
	RequestNo  string                `json:"request_no"`
	Title      InvoiceTitle          `json:"title"`
	Seller     InvoiceSellerSnapshot `json:"seller"`
	AmountFen  int64                 `json:"amount_fen"`
	Status     string                `json:"status"`
	ReviewNote string                `json:"review_note"`
	CreatedAt  time.Time             `json:"created_at"`
	UpdatedAt  time.Time             `json:"updated_at"`
}

type InvoiceSellerSnapshot struct {
	Name            string `json:"name"`
	TaxID           string `json:"tax_id"`
	PlannedProvider string `json:"planned_provider"`
}

type InvoiceList[T any] struct {
	Items   []T  `json:"items"`
	HasMore bool `json:"has_more"`
}

// Historical invoices may be registered without a preceding user application.
type InvoiceHistoricalInput struct {
	UserID         int64        `json:"user_id"`
	IdempotencyKey string       `json:"idempotency_key"`
	Title          InvoiceTitle `json:"title"`
	InvoiceNumber  string       `json:"invoice_number"`
	InvoiceDate    string       `json:"invoice_date"`
	AmountFen      int64        `json:"amount_fen"`
	Note           string       `json:"note"`
}

type InvoiceOrderMark struct {
	OrderID       int64     `json:"order_id"`
	UserID        int64     `json:"user_id"`
	AmountFen     int64     `json:"amount_fen"`
	InvoiceNumber string    `json:"invoice_number"`
	InvoiceDate   string    `json:"invoice_date"`
	Note          string    `json:"note"`
	MarkedAt      time.Time `json:"marked_at"`
}

type InvoiceOrderMarkInput struct {
	OrderIDs      []int64   `json:"order_ids"`
	UserID        int64     `json:"user_id"`
	Before        time.Time `json:"before"`
	InvoiceNumber string    `json:"invoice_number"`
	InvoiceDate   string    `json:"invoice_date"`
	Note          string    `json:"note"`
}

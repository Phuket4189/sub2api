package service

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const AccountDeskIntakeBatchLimit = 100

// AccountDeskIntakeItem is an input only. In particular no handler may marshal its secrets.
type AccountDeskIntakeItem struct {
	Account      string `json:"account"`
	Password     string `json:"-"`
	SecondFactor string `json:"-"`
	MailboxURL   string `json:"-"`
	Note         string `json:"note"`
}

type AccountDeskIntakeResult struct {
	Inserted int `json:"inserted"`
	Skipped  int `json:"skipped"`
}

type AccountDeskIntakeSummary struct {
	ID         int64     `json:"id"`
	Account    string    `json:"account"`
	Note       string    `json:"note"`
	HasMailbox bool      `json:"has_mailbox"`
	CreatedAt  time.Time `json:"created_at"`
	OAuthRowID *int64    `json:"oauth_row_id,omitempty"`

	// Operator-owned ledger columns. Nullable values mean "not recorded" and
	// must render as a dash, never as a guessed zero.
	AdminNote       string     `json:"admin_note"`
	RechargeCards   *int64     `json:"recharge_cards"`
	StockStatus     string     `json:"stock_status"`
	CostCents       *int64     `json:"cost_cents"`
	RevenueCents    *int64     `json:"revenue_cents"`
	Quota5hPercent  *float64   `json:"quota_5h_percent"`
	Quota7dPercent  *float64   `json:"quota_7d_percent"`
	QuotaCheckedAt  *time.Time `json:"quota_checked_at"`
	AdminKeyCount   int64      `json:"admin_key_count"`
	ProjectKeyCount int64      `json:"project_key_count"`
}

// DeskIntakeEdit is the operator-editable subset. Pointers let a caller change
// one column without rewriting the others.
type DeskIntakeEdit struct {
	ID            int64   `json:"id"`
	AdminNote     *string `json:"admin_note"`
	RechargeCards *int64  `json:"recharge_cards"`
	StockStatus   *string `json:"stock_status"`
	CostCents     *int64  `json:"cost_cents"`
	RevenueCents  *int64  `json:"revenue_cents"`
}

type AccountDeskIntakePage struct {
	Items []AccountDeskIntakeSummary `json:"items"`
	Total int64                      `json:"total"`
}

type deskIntakeSealedRow struct {
	account, key, note, sealed string
	hasMailbox                 bool
}

type deskIntakeStore interface {
	insertIntake(context.Context, int64, []deskIntakeSealedRow) (int, error)
	listIntake(context.Context, int64, int, int64) (*AccountDeskIntakePage, error)
}

var _ deskIntakeStore = (*entAccountDeskStore)(nil)

func (s *AccountDeskService) intakeStore(owner int64) deskIntakeStore {
	if s == nil || owner <= 0 {
		return nil
	}
	store, _ := s.store.(deskIntakeStore)
	return store
}

func intakeFieldError(index int, field string) error {
	return infraerrors.BadRequest("DESK_INTAKE_INVALID", fmt.Sprintf("Invalid items[%d].%s", index, field))
}

func (r AccountDeskIntakeItem) validate(index int) error {
	if r.Account == "" || !utf8.ValidString(r.Account) || utf8.RuneCountInString(r.Account) > 256 || strings.IndexFunc(r.Account, unicode.IsControl) >= 0 {
		return intakeFieldError(index, "account")
	}
	if r.Password == "" || !utf8.ValidString(r.Password) {
		return intakeFieldError(index, "password")
	}
	if r.SecondFactor == "" || !utf8.ValidString(r.SecondFactor) {
		return intakeFieldError(index, "second_factor")
	}
	if !utf8.ValidString(r.Note) || strings.ContainsRune(r.Note, 0) || utf8.RuneCountInString(r.Note) > 1024 {
		return intakeFieldError(index, "note")
	}
	if r.MailboxURL != "" {
		u, err := url.Parse(r.MailboxURL)
		if err != nil || !utf8.ValidString(r.MailboxURL) || u.Scheme != "https" || u.Hostname() == "" || u.Opaque != "" || u.User != nil || strings.IndexFunc(r.MailboxURL, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
			return intakeFieldError(index, "mailbox_url")
		}
	}
	return nil
}

func (s *AccountDeskService) ImportIntake(ctx context.Context, owner int64, items []AccountDeskIntakeItem) (*AccountDeskIntakeResult, error) {
	if len(items) == 0 || len(items) > AccountDeskIntakeBatchLimit {
		return nil, infraerrors.BadRequest("DESK_INTAKE_INVALID", "Expected 1 to 100 items")
	}
	for i, r := range items {
		r.Account = strings.TrimSpace(r.Account)
		if err := r.validate(i); err != nil {
			return nil, err
		}
	}
	store := s.intakeStore(owner)
	if store == nil || s.enc == nil {
		return nil, deskUnavailable
	}
	rows := make([]deskIntakeSealedRow, 0, len(items))
	seen := make(map[string]bool, len(items))
	for _, r := range items {
		account := strings.TrimSpace(r.Account)
		key := strings.ToLower(account)
		if seen[key] {
			continue
		}
		seen[key] = true
		// This envelope has no compatibility with a desk OAuth grant. No production reader is exposed.
		payload, err := json.Marshal(struct {
			Purpose      string `json:"purpose"`
			Owner        int64  `json:"owner"`
			Key          string `json:"account_key"`
			Password     string `json:"password"`
			SecondFactor string `json:"second_factor"`
			MailboxURL   string `json:"mailbox_url"`
		}{"account_desk_intake/v1", owner, key, r.Password, r.SecondFactor, r.MailboxURL})
		if err != nil {
			return nil, deskUnavailable
		}
		plain := string(payload)
		sealed, err := s.enc.Encrypt(plain)
		if err != nil || sealed == "" || sealed == plain {
			return nil, deskUnavailable
		}
		rows = append(rows, deskIntakeSealedRow{account: account, key: key, note: r.Note, hasMailbox: r.MailboxURL != "", sealed: sealed})
	}
	// Take unique-key locks in a stable order for overlapping concurrent batches.
	sort.Slice(rows, func(i, j int) bool { return rows[i].key < rows[j].key })
	inserted, err := store.insertIntake(ctx, owner, rows)
	if err != nil {
		return nil, deskUnavailable
	}
	return &AccountDeskIntakeResult{Inserted: inserted, Skipped: len(items) - inserted}, nil
}

// UpdateIntakeLedger edits only operator-owned columns on one intake row.
func (s *AccountDeskService) UpdateIntakeLedger(ctx context.Context, owner int64, e DeskIntakeEdit) (*AccountDeskIntakeSummary, error) {
	if e.ID <= 0 {
		return nil, infraerrors.BadRequest("DESK_INTAKE_INVALID", "Invalid intake id")
	}
	if e.StockStatus != nil {
		switch *e.StockStatus {
		case "in_stock", "out_stock", "reserved", "retired":
		default:
			return nil, infraerrors.BadRequest("DESK_INTAKE_INVALID", "Invalid stock status")
		}
	}
	for _, v := range []*int64{e.RechargeCards, e.CostCents, e.RevenueCents} {
		if v != nil && *v < 0 {
			return nil, infraerrors.BadRequest("DESK_INTAKE_INVALID", "Negative amounts are not allowed")
		}
	}
	if e.AdminNote != nil {
		n := strings.TrimSpace(*e.AdminNote)
		if utf8.RuneCountInString(n) > 2000 || strings.IndexFunc(n, unicode.IsControl) >= 0 {
			return nil, infraerrors.BadRequest("DESK_INTAKE_INVALID", "Invalid note")
		}
		e.AdminNote = &n
	}
	store := s.intakeStore(owner)
	led, ok := store.(deskIntakeLedgerStore)
	if store == nil || !ok {
		return nil, deskUnavailable
	}
	return led.updateIntakeLedger(ctx, owner, e)
}

// RefreshIntakeQuota reads provider usage for the linked OAuth row and stores it.
func (s *AccountDeskService) RefreshIntakeQuota(ctx context.Context, owner, intakeID int64) (*AccountDeskIntakeSummary, error) {
	store := s.intakeStore(owner)
	led, ok := store.(deskIntakeLedgerStore)
	if store == nil || !ok || intakeID <= 0 {
		return nil, deskUnavailable
	}
	row, err := led.findIntake(ctx, owner, intakeID)
	if err != nil {
		return nil, err
	}
	if row.OAuthRowID == nil {
		return nil, infraerrors.BadRequest("DESK_QUOTA_NOT_READY", "This record has no linked authorization yet")
	}
	usage, err := s.QueryDeskQuota(ctx, owner, *row.OAuthRowID)
	if err != nil {
		return nil, err
	}
	if err := led.setIntakeQuota(ctx, owner, intakeID, usage.PrimaryUsedPercent, usage.WeeklyUsedPercent); err != nil {
		return nil, deskUnavailable
	}
	return led.findIntake(ctx, owner, intakeID)
}

type deskIntakeLedgerStore interface {
	updateIntakeLedger(context.Context, int64, DeskIntakeEdit) (*AccountDeskIntakeSummary, error)
	findIntake(context.Context, int64, int64) (*AccountDeskIntakeSummary, error)
	setIntakeQuota(context.Context, int64, int64, float64, float64) error
	syncIntakeKeyCounts(context.Context, int64) error
}

// AccountDeskIntakeSort controls SQL ordering before pagination. ID is the
// existing BIGSERIAL primary key; sorting never renumbers records or resets it.
type AccountDeskIntakeSort struct {
	By    string
	Order string
}

func (o AccountDeskIntakeSort) orderSQL() (string, error) {
	if o.By == "" {
		o.By = "id"
	}
	if o.Order == "" {
		o.Order = "desc"
	}
	var column, direction string
	switch o.By {
	case "id":
		column = "id"
	case "account":
		column = `account COLLATE "C"`
	case "created_at":
		column = "created_at"
	case "stock_status":
		column = `stock_status COLLATE "C"`
	default:
		return "", infraerrors.BadRequest("DESK_INTAKE_INVALID", "Invalid sort field")
	}
	switch o.Order {
	case "asc":
		direction = "ASC"
	case "desc":
		direction = "DESC"
	default:
		return "", infraerrors.BadRequest("DESK_INTAKE_INVALID", "Invalid sort direction")
	}
	order := column + " " + direction + " NULLS LAST"
	if o.By != "id" {
		order += ", id " + direction + " NULLS LAST"
	}
	return order, nil
}

type deskIntakeSortedStore interface {
	listIntakeSorted(context.Context, int64, int, int64, AccountDeskIntakeSort) (*AccountDeskIntakePage, error)
}

func (s *AccountDeskService) ListIntake(ctx context.Context, owner int64, page, pageSize int, options ...AccountDeskIntakeSort) (*AccountDeskIntakePage, error) {
	if len(options) > 1 {
		return nil, infraerrors.BadRequest("DESK_INTAKE_INVALID", "Invalid sorting options")
	}
	ordering := AccountDeskIntakeSort{}
	if len(options) == 1 {
		ordering = options[0]
	}
	if _, err := ordering.orderSQL(); err != nil {
		return nil, err
	}
	if page < 1 || pageSize < 1 || pageSize > 100 || int64(page-1) > math.MaxInt64/int64(pageSize) {
		return nil, infraerrors.BadRequest("DESK_INTAKE_INVALID", "Invalid pagination")
	}
	store := s.intakeStore(owner)
	if store == nil {
		return nil, deskUnavailable
	}
	var result *AccountDeskIntakePage
	var err error
	if sorted, ok := store.(deskIntakeSortedStore); ok {
		result, err = sorted.listIntakeSorted(ctx, owner, pageSize, int64(page-1)*int64(pageSize), ordering)
	} else if len(options) == 0 || ((ordering.By == "" || ordering.By == "id") && (ordering.Order == "" || ordering.Order == "desc")) {
		// Retain the legacy default-only store contract for existing implementations.
		result, err = store.listIntake(ctx, owner, pageSize, int64(page-1)*int64(pageSize))
	} else {
		return nil, deskUnavailable
	}
	if err != nil {
		return nil, deskUnavailable
	}
	return result, nil
}

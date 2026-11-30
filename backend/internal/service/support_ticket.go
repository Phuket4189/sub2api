package service

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

// 工单状态：open（待处理）/ answered（已回复）/ closed（已关闭）。
const (
	TicketStatusOpen       = "open"
	TicketStatusAnswered   = "answered"
	TicketStatusClosed     = "closed"
	TicketStatusInProgress = "in_progress"
	TicketStatusResolved   = "resolved"
	TicketStatusDeclined   = "declined"
)

// TicketReply 工单回复。
type TicketReply struct {
	ID         int64     `json:"id"`
	TicketID   int64     `json:"ticket_id"`
	Author     string    `json:"author"` // user / admin
	AuthorID   int64     `json:"author_id,omitempty"`
	AuthorName string    `json:"author_name"`
	IsSelf     bool      `json:"is_self"`
	Body       string    `json:"body"`
	CreatedAt  time.Time `json:"created_at"`
}

// SupportTicket 工单（含首层回复列表由详情接口返回）。
type SupportTicket struct {
	ID         int64         `json:"id"`
	UserID     int64         `json:"user_id,omitempty"`
	Public     bool          `json:"is_public"`
	Kind       string        `json:"kind"`
	AuthorName string        `json:"author_name"`
	IsOwner    bool          `json:"is_owner"`
	ReplyCount int           `json:"reply_count"`
	UserEmail  string        `json:"user_email,omitempty"`
	Subject    string        `json:"subject"`
	Status     string        `json:"status"`
	CreatedAt  time.Time     `json:"created_at"`
	UpdatedAt  time.Time     `json:"updated_at"`
	ClosedAt   *time.Time    `json:"closed_at,omitempty"`
	Replies    []TicketReply `json:"replies,omitempty"`
}

var (
	ErrTicketNotFound = errors.New("support ticket not found")
	ErrTicketClosed   = errors.New("support ticket is closed")
)

// TicketService 轻量工单服务（SQL 直连，无 ent）。
type TicketService struct {
	db *sql.DB
}

// NewTicketService 创建工单服务。
func NewTicketService(db *sql.DB) *TicketService {
	return &TicketService{db: db}
}

func validateTicketSubject(subject string) (string, error) {
	subject = strings.TrimSpace(subject)
	if subject == "" {
		return "", infraerrors.BadRequest("TICKET_SUBJECT_REQUIRED", "subject must not be empty")
	}
	if len([]rune(subject)) > 200 {
		return "", infraerrors.BadRequest("TICKET_SUBJECT_TOO_LONG", "subject must not exceed 200 runes")
	}
	return subject, nil
}

func validateTicketBody(body string) (string, error) {
	body = strings.TrimSpace(body)
	if body == "" {
		return "", infraerrors.BadRequest("TICKET_BODY_REQUIRED", "body must not be empty")
	}
	if len([]rune(body)) > 20000 {
		return "", infraerrors.BadRequest("TICKET_BODY_TOO_LONG", "body must not exceed 20000 runes")
	}
	return body, nil
}

// Create 用户建单（含首条描述），状态 open。
func (s *TicketService) Create(ctx context.Context, userID int64, subject, body string) (*SupportTicket, error) {
	return s.CreateIssue(ctx, userID, subject, body, "question", false)
}

func (s *TicketService) CreateIssue(ctx context.Context, userID int64, subject, body, kind string, public bool) (*SupportTicket, error) {
	if kind == "" {
		kind = "question"
	}
	if kind != "question" && kind != "suggestion" {
		return nil, infraerrors.BadRequest("INVALID_ISSUE_KIND", "invalid issue kind")
	}
	if s == nil || s.db == nil {
		return nil, errors.New("ticket service unavailable")
	}
	subject, err := validateTicketSubject(subject)
	if err != nil {
		return nil, err
	}
	body, err = validateTicketBody(body)
	if err != nil {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	var t SupportTicket
	var closed sql.NullTime
	err = tx.QueryRowContext(ctx, `
		INSERT INTO support_tickets (user_id, subject, status, created_at, updated_at, is_public, kind)
        VALUES ($1, $2, 'open', NOW(), NOW(), $3, $4)
        RETURNING id, user_id, subject, status, created_at, updated_at, closed_at`,
		userID, subject, public, kind).Scan(&t.ID, &t.UserID, &t.Subject, &t.Status, &t.CreatedAt, &t.UpdatedAt, &closed)
	if err != nil {
		return nil, err
	}
	if closed.Valid {
		t.ClosedAt = &closed.Time
	}
	var r TicketReply
	err = tx.QueryRowContext(ctx, `
		INSERT INTO support_ticket_replies (ticket_id, author_type, author_id, body, created_at)
		VALUES ($1, 'user', $2, $3, NOW())
		RETURNING id, ticket_id, author_type, author_id, body, created_at`,
		t.ID, userID, body).Scan(&r.ID, &r.TicketID, &r.Author, &r.AuthorID, &r.Body, &r.CreatedAt)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	t.Replies = []TicketReply{r}
	t.Public, t.Kind = public, kind
	scrubTicket(&t, userID)
	return &t, nil
}

func scanTicketRow(scan func(dest ...any) error) (*SupportTicket, error) {
	var t SupportTicket
	var closed sql.NullTime
	if err := scan(&t.ID, &t.UserID, &t.Subject, &t.Status, &t.CreatedAt, &t.UpdatedAt, &closed, &t.Public, &t.Kind); err != nil {
		return nil, err
	}
	if closed.Valid {
		t.ClosedAt = &closed.Time
	}
	return &t, nil
}

// escapeTicketLike 转义 LIKE 通配符（% _ \），防搜索词改变语义。
func escapeTicketLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

const ticketColumns = `id, user_id, subject, status, created_at, updated_at, closed_at, is_public, kind`

// ListMine 用户工单列表（倒序，limit 上限 200）。
func (s *TicketService) ListMine(ctx context.Context, userID int64) ([]SupportTicket, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("ticket service unavailable")
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+ticketColumns+` FROM support_tickets
		WHERE user_id = $1 ORDER BY id DESC LIMIT 200`, userID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]SupportTicket, 0)
	for rows.Next() {
		t, err := scanTicketRow(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, *t)
	}
	return out, rows.Err()
}

// ListAll 管理端列表：status 可选过滤，search 匹配主题/用户邮箱，offset 分页。
func (s *TicketService) ListAll(ctx context.Context, status, search string, limit, offset int) ([]SupportTicket, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("ticket service unavailable")
	}
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	q := `
		SELECT t.id, t.user_id, t.subject, t.status, t.created_at, t.updated_at, t.closed_at, t.is_public, t.kind,
            COALESCE(u.email, '')
		FROM support_tickets t
		LEFT JOIN users u ON u.id = t.user_id
		WHERE ($1 = '' OR t.status = $1)
		  AND ($2 = '' OR t.subject ILIKE '%' || $2 || '%' ESCAPE '\' OR COALESCE(u.email, '') ILIKE '%' || $2 || '%' ESCAPE '\')
		ORDER BY t.id DESC LIMIT $3 OFFSET $4`
	rows, err := s.db.QueryContext(ctx, q, strings.TrimSpace(status), escapeTicketLike(strings.TrimSpace(search)), limit, offset)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]SupportTicket, 0)
	for rows.Next() {
		var t SupportTicket
		if err := rows.Scan(&t.ID, &t.UserID, &t.Subject, &t.Status, &t.CreatedAt, &t.UpdatedAt, &t.ClosedAt, &t.Public, &t.Kind, &t.UserEmail); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// GetMine 用户查看自己的工单（含回复）。
func (s *TicketService) GetMine(ctx context.Context, userID, id int64) (*SupportTicket, error) {
	t, err := s.getByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if !t.Public && t.UserID != userID {
		return nil, ErrTicketNotFound
	}
	t.AuthorName = "社区用户"
	_ = s.db.QueryRowContext(ctx, `SELECT COALESCE(NULLIF(username,''),'社区用户') FROM users WHERE id=$1`, t.UserID).Scan(&t.AuthorName)
	t, err = s.withReplies(ctx, t)
	if err == nil {
		scrubTicket(t, userID)
	}
	return t, err
}

// GetAny 管理端查看任意工单（含回复与用户邮箱）。
func (s *TicketService) GetAny(ctx context.Context, id int64) (*SupportTicket, error) {
	t, err := s.getByID(ctx, id)
	if err != nil {
		return nil, err
	}
	var email string
	_ = s.db.QueryRowContext(ctx, `SELECT COALESCE(email,'') FROM users WHERE id = $1`, t.UserID).Scan(&email)
	t.UserEmail = email
	return s.withReplies(ctx, t)
}

func (s *TicketService) getByID(ctx context.Context, id int64) (*SupportTicket, error) {
	var t SupportTicket
	var closed sql.NullTime
	err := s.db.QueryRowContext(ctx, `
		SELECT `+ticketColumns+` FROM support_tickets WHERE id = $1`, id).
		Scan(&t.ID, &t.UserID, &t.Subject, &t.Status, &t.CreatedAt, &t.UpdatedAt, &closed, &t.Public, &t.Kind)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrTicketNotFound
		}
		return nil, err
	}
	if closed.Valid {
		t.ClosedAt = &closed.Time
	}
	return &t, nil
}

func (s *TicketService) withReplies(ctx context.Context, t *SupportTicket) (*SupportTicket, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT r.id, r.ticket_id, r.author_type, r.author_id, r.body, r.created_at,
        CASE WHEN r.author_type='admin' THEN '管理员' ELSE COALESCE(NULLIF(u.username,''),'社区用户') END
        FROM support_ticket_replies r LEFT JOIN users u ON u.id=r.author_id WHERE r.ticket_id = $1 ORDER BY r.id`, t.ID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	t.Replies = make([]TicketReply, 0)
	for rows.Next() {
		var r TicketReply
		if err := rows.Scan(&r.ID, &r.TicketID, &r.Author, &r.AuthorID, &r.Body, &r.CreatedAt, &r.AuthorName); err != nil {
			return nil, err
		}
		t.Replies = append(t.Replies, r)
	}
	return t, rows.Err()
}

// ReplyMine 用户追问（关闭后不可再回；追问后状态回到 open 待处理）。
func (s *TicketService) ReplyMine(ctx context.Context, userID, id int64, body string) (*TicketReply, error) {
	t, err := s.GetMine(ctx, userID, id)
	if err != nil {
		return nil, err
	}
	return s.addReply(ctx, t, "user", userID, body, TicketStatusOpen)
}

// ReplyAny 管理员回复（状态置 answered）。
func (s *TicketService) ReplyAny(ctx context.Context, adminID, id int64, body string) (*TicketReply, error) {
	t, err := s.getByID(ctx, id)
	if err != nil {
		return nil, err
	}
	return s.addReply(ctx, t, "admin", adminID, body, TicketStatusAnswered)
}

func (s *TicketService) addReply(ctx context.Context, t *SupportTicket, author string, authorID int64, body, nextStatus string) (*TicketReply, error) {
	if ticketIsClosed(t.Status) {
		return nil, ErrTicketClosed
	}
	body, err := validateTicketBody(body)
	if err != nil {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	var currentStatus string
	var public bool
	var owner int64
	if err = tx.QueryRowContext(ctx, `SELECT status, is_public, user_id FROM support_tickets WHERE id=$1 FOR UPDATE`, t.ID).Scan(&currentStatus, &public, &owner); err != nil {
		return nil, err
	}
	if author == "user" && !public && owner != authorID {
		return nil, ErrTicketNotFound
	}
	if ticketIsClosed(currentStatus) {
		return nil, ErrTicketClosed
	}
	if public {
		nextStatus = currentStatus
	}
	var r TicketReply
	err = tx.QueryRowContext(ctx, `
        INSERT INTO support_ticket_replies (ticket_id, author_type, author_id, body, created_at)
		VALUES ($1, $2, $3, $4, NOW())
		RETURNING id, ticket_id, author_type, author_id, body, created_at`,
		t.ID, author, authorID, body).Scan(&r.ID, &r.TicketID, &r.Author, &r.AuthorID, &r.Body, &r.CreatedAt)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE support_tickets SET status = $2, updated_at = NOW(), closed_at = NULL WHERE id = $1`,
		t.ID, nextStatus); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &r, nil
}

// CloseMine 用户关闭自己的工单。
func (s *TicketService) CloseMine(ctx context.Context, userID, id int64) error {
	t, err := s.GetMine(ctx, userID, id)
	if err != nil {
		return err
	}
	if !t.IsOwner {
		return ErrTicketNotFound
	}
	return s.close(ctx, t.ID)
}

// CloseAny 管理员关闭任意工单。
func (s *TicketService) CloseAny(ctx context.Context, id int64) error {
	t, err := s.getByID(ctx, id)
	if err != nil {
		return err
	}
	return s.close(ctx, t.ID)
}

func (s *TicketService) close(ctx context.Context, id int64) error {
	// 已关闭不再刷新 closed_at（幂等）。
	_, err := s.db.ExecContext(ctx, `
		UPDATE support_tickets SET status = 'closed', updated_at = NOW(), closed_at = COALESCE(closed_at, NOW())
		WHERE id = $1 AND status NOT IN ('closed','resolved','declined')`, id)
	return err
}

// OpenCount 未关闭工单数（管理端角标）。
func (s *TicketService) OpenCount(ctx context.Context) (int64, error) {
	if s == nil || s.db == nil {
		return 0, nil
	}
	var n int64
	if err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM support_tickets WHERE status NOT IN ('closed','resolved','declined')`).Scan(&n); err != nil {
		return 0, err
	}
	return n, nil
}

func ticketIsClosed(status string) bool {
	return status == TicketStatusClosed || status == TicketStatusResolved || status == TicketStatusDeclined
}

// User-facing representations never expose account IDs or email addresses.
func scrubTicket(t *SupportTicket, userID int64) {
	t.IsOwner = t.UserID == userID
	t.UserID = 0
	t.UserEmail = ""
	if strings.Contains(t.AuthorName, "@") {
		t.AuthorName = "社区用户"
	}
	for i := range t.Replies {
		t.Replies[i].IsSelf = t.Replies[i].AuthorID == userID
		t.Replies[i].AuthorID = 0
		if strings.Contains(t.Replies[i].AuthorName, "@") {
			t.Replies[i].AuthorName = "社区用户"
		}
	}
}

func (s *TicketService) ListVisible(ctx context.Context, userID int64, scope, status, search, kind string, limit, offset int) ([]SupportTicket, bool, error) {
	if limit < 1 || limit > 100 {
		limit = 30
	}
	if offset < 0 {
		offset = 0
	}
	if scope != "mine" && scope != "private" {
		scope = "public"
	}
	rows, err := s.db.QueryContext(ctx, `SELECT t.id,t.user_id,t.subject,t.status,t.created_at,t.updated_at,t.closed_at,t.is_public,t.kind,
 COALESCE(NULLIF(u.username,''),'社区用户'), (SELECT GREATEST(COUNT(*)-1,0) FROM support_ticket_replies r WHERE r.ticket_id=t.id)
 FROM support_tickets t LEFT JOIN users u ON u.id=t.user_id
 WHERE (($2='public' AND t.is_public) OR ($2='mine' AND t.user_id=$1) OR ($2='private' AND t.user_id=$1 AND NOT t.is_public))
 AND ($3='' OR t.status=$3) AND ($4='' OR t.subject ILIKE '%' || $4 || '%' ESCAPE '\') AND ($5='' OR t.kind=$5)
 ORDER BY t.updated_at DESC,t.id DESC LIMIT $6 OFFSET $7`, userID, scope, status, escapeTicketLike(strings.TrimSpace(search)), kind, limit+1, offset)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	out := []SupportTicket{}
	for rows.Next() {
		var t SupportTicket
		if err = rows.Scan(&t.ID, &t.UserID, &t.Subject, &t.Status, &t.CreatedAt, &t.UpdatedAt, &t.ClosedAt, &t.Public, &t.Kind, &t.AuthorName, &t.ReplyCount); err != nil {
			return nil, false, err
		}
		scrubTicket(&t, userID)
		out = append(out, t)
	}
	if err = rows.Err(); err != nil {
		return nil, false, err
	}
	more := len(out) > limit
	if more {
		out = out[:limit]
	}
	return out, more, nil
}

func (s *TicketService) SetStatus(ctx context.Context, adminID, id int64, status string) error {
	labels := map[string]string{"open": "待处理", "in_progress": "处理中", "resolved": "已解决", "declined": "不采纳", "closed": "已关闭", "answered": "已回复"}
	label, ok := labels[status]
	if !ok {
		return infraerrors.BadRequest("INVALID_ISSUE_STATUS", "invalid issue status")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var previous string
	if err = tx.QueryRowContext(ctx, `SELECT status FROM support_tickets WHERE id=$1 FOR UPDATE`, id).Scan(&previous); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrTicketNotFound
		}
		return err
	}
	if previous == status {
		return nil
	}
	if _, err = tx.ExecContext(ctx, `UPDATE support_tickets SET status=$2,updated_at=NOW(),closed_at=CASE WHEN $3 THEN NOW() ELSE NULL END WHERE id=$1`, id, status, ticketIsClosed(status)); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO support_ticket_replies(ticket_id,author_type,author_id,body) VALUES($1,'admin',$2,$3)`, id, adminID, "处理状态更新："+label); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *TicketService) Hide(ctx context.Context, id int64) error {
	result, err := s.db.ExecContext(ctx, `UPDATE support_tickets SET is_public=FALSE,updated_at=NOW() WHERE id=$1`, id)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return ErrTicketNotFound
	}
	return err
}

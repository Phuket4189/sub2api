package service

import (
	"context"
	"database/sql"
)

type AdminUnreadMessage struct {
	ID      int64 `json:"id"`
	Version int64 `json:"version"`
}

func adminUnreadMessages(ctx context.Context, db *sql.DB, actor int64, kind string) ([]AdminUnreadMessage, error) {
	query := `SELECT r.id,r.id FROM invoice_requests r LEFT JOIN admin_message_reads m ON m.actor_id=$1 AND m.kind='invoice' AND m.object_id=r.id WHERE r.status IN ('pending_review','approved_waiting_provider','processing') AND COALESCE(m.version,0)<r.id ORDER BY r.id DESC`
	if kind == "ticket" {
		query = `SELECT t.id,MAX(r.id) FROM support_tickets t JOIN support_ticket_replies r ON r.ticket_id=t.id AND r.author_type='user' LEFT JOIN admin_message_reads m ON m.actor_id=$1 AND m.kind='ticket' AND m.object_id=t.id WHERE t.status IN ('open','in_progress','answered') GROUP BY t.id,m.version HAVING MAX(r.id)>COALESCE(m.version,0) ORDER BY t.id DESC`
	}
	rows, err := db.QueryContext(ctx, query, actor)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AdminUnreadMessage{}
	for rows.Next() {
		var m AdminUnreadMessage
		if err = rows.Scan(&m.ID, &m.Version); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}
func adminMarkMessageRead(ctx context.Context, db *sql.DB, actor int64, kind string, id, version int64) error {
	if id <= 0 || version <= 0 {
		return invoiceBad("无效的已读记录")
	}
	// Bound the acknowledgement to an actual version. A later reply remains unread.
	query := `INSERT INTO admin_message_reads(actor_id,kind,object_id,version) SELECT $1,'invoice',id,id FROM invoice_requests WHERE id=$2 AND id=$3 ON CONFLICT(actor_id,kind,object_id) DO UPDATE SET version=GREATEST(admin_message_reads.version,EXCLUDED.version),read_at=NOW()`
	if kind == "ticket" {
		query = `INSERT INTO admin_message_reads(actor_id,kind,object_id,version) SELECT $1,'ticket',ticket_id,id FROM support_ticket_replies WHERE ticket_id=$2 AND id=$3 AND author_type='user' ON CONFLICT(actor_id,kind,object_id) DO UPDATE SET version=GREATEST(admin_message_reads.version,EXCLUDED.version),read_at=NOW()`
	}
	result, err := db.ExecContext(ctx, query, actor, id, version)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errInvoiceNotFound
	}
	return nil
}
func (s *TicketService) Unread(ctx context.Context, actor int64) ([]AdminUnreadMessage, error) {
	return adminUnreadMessages(ctx, s.db, actor, "ticket")
}
func (s *TicketService) MarkRead(ctx context.Context, actor, id, version int64) error {
	return adminMarkMessageRead(ctx, s.db, actor, "ticket", id, version)
}
func (s *InvoiceService) Unread(ctx context.Context, actor int64) ([]AdminUnreadMessage, error) {
	if err := invoiceRequireAdmin(ctx, s.db, actor); err != nil {
		return nil, err
	}
	return adminUnreadMessages(ctx, s.db, actor, "invoice")
}
func (s *InvoiceService) MarkRead(ctx context.Context, actor, id int64) error {
	if err := invoiceRequireAdmin(ctx, s.db, actor); err != nil {
		return err
	}
	return adminMarkMessageRead(ctx, s.db, actor, "invoice", id, id)
}

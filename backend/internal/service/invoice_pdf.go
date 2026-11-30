package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
)

const InvoicePDFMaxBytes = 10 * 1024 * 1024

func invoiceValidatePDF(pdf []byte) error {
	if len(pdf) < 10 || len(pdf) > InvoicePDFMaxBytes || !bytes.HasPrefix(pdf, []byte("%PDF-")) || !bytes.Contains(pdf[max(0, len(pdf)-1024):], []byte("%%EOF")) {
		return invoiceBad("请上传完整的 PDF 发票文件，大小不超过 10MB")
	}
	return nil
}

// The request row is already locked. PDF and issued ledger commit together.
// Issued attachments are immutable; identical retries are safe.
func invoiceStorePDF(ctx context.Context, tx *sql.Tx, actor int64, r *InvoiceRequest, pdf []byte) error {
	if err := invoiceValidatePDF(pdf); err != nil {
		return err
	}
	hash := sha256.Sum256(pdf)
	digest := hex.EncodeToString(hash[:])
	var existing string
	err := tx.QueryRowContext(ctx, `SELECT sha256 FROM invoice_pdf_files WHERE request_id=$1`, r.ID).Scan(&existing)
	if err == nil {
		if existing != digest {
			return invoiceConflict("已交付的发票 PDF 不能覆盖，请核对原申请")
		}
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO invoice_pdf_files(request_id,content,sha256,uploaded_by) VALUES ($1,$2,$3,$4)`, r.ID, pdf, digest, actor); err != nil {
		return err
	}
	r.PDFFilename = r.RequestNo + ".pdf"
	if _, err = tx.ExecContext(ctx, `UPDATE invoice_requests SET pdf_filename=$1,updated_at=NOW() WHERE id=$2`, r.PDFFilename, r.ID); err != nil {
		return err
	}
	return invoiceAudit(ctx, tx, r.UserID, actor, "pdf_delivered", r.ID, map[string]any{"sha256": digest, "size": len(pdf)})
}
func (s *InvoiceService) PDF(ctx context.Context, actor, id int64, admin bool) ([]byte, string, error) {
	if err := s.ready(); err != nil {
		return nil, "", err
	}
	if admin {
		if err := invoiceRequireAdmin(ctx, s.db, actor); err != nil {
			return nil, "", err
		}
	}
	var data []byte
	var name string
	err := s.db.QueryRowContext(ctx, `SELECT f.content,r.pdf_filename FROM invoice_pdf_files f JOIN invoice_requests r ON r.id=f.request_id WHERE r.id=$1 AND ($2 OR r.user_id=$3) AND r.status='issued'`, id, admin, actor).Scan(&data, &name)
	if errors.Is(err, sql.ErrNoRows) {
		err = errInvoiceNotFound
	}
	return data, name, err
}

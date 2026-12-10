package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

func (p *platformManager) saveKey(ctx context.Context, j platformJob, a platformIssuance, result workerResult) error {
	if p.recovery == "" {
		return errors.New("encrypted recovery unavailable")
	}
	raw, err := json.Marshal(struct {
		Purpose  string `json:"purpose"`
		Owner    int64  `json:"owner"`
		Intake   int64  `json:"intake_id"`
		Org      string `json:"organization_id"`
		Issuance string `json:"issuance_id"`
		Key      string `json:"admin_key"`
	}{"accountdesk_platform_admin/v1", j.Owner, j.Intake, a.Org, a.ID, result.AdminKey})
	if err != nil {
		return err
	}
	sealed, err := p.enc.Encrypt(string(raw))
	if err != nil || sealed == "" || sealed == string(raw) {
		return errors.New("key sealing unavailable")
	}
	fingerprint := sha256.Sum256([]byte(result.AdminKey))
	digest := hex.EncodeToString(fingerprint[:])
	// Recoverability comes before acknowledging the browser's one-time plaintext.
	// The file is ciphertext-only, written with O_EXCL and fsynced; no symlink traversal.
	if !safeOpaque.MatchString(a.ID) {
		return errPlatformInput
	}
	path := filepath.Join(p.recovery, a.ID+".sealed.json")
	envelope, err := json.Marshal(struct {
		Version     int    `json:"version"`
		Issuance    string `json:"issuance_id"`
		Owner       int64  `json:"owner"`
		Intake      int64  `json:"intake_id"`
		Fingerprint string `json:"fingerprint"`
		Sealed      string `json:"sealed_key"`
	}{1, a.ID, j.Owner, j.Intake, digest, sealed})
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		// A previous persistence attempt may already have sealed this exact receipt.
		// Verify both the public binding and decrypted envelope before reusing it.
		st, e := os.Lstat(path)
		if e != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 || st.Size() > 32768 {
			return errors.New("recovery identity mismatch")
		}
		existing, e := os.ReadFile(path)
		if e != nil {
			return errors.New("recovery read failed")
		}
		var v struct {
			Version     int    `json:"version"`
			Issuance    string `json:"issuance_id"`
			Owner       int64  `json:"owner"`
			Intake      int64  `json:"intake_id"`
			Fingerprint string `json:"fingerprint"`
			Sealed      string `json:"sealed_key"`
		}
		if json.Unmarshal(existing, &v) != nil || v.Version != 1 || v.Issuance != a.ID || v.Owner != j.Owner || v.Intake != j.Intake || v.Fingerprint != digest {
			return errors.New("recovery identity mismatch")
		}
		clear, e := p.enc.Decrypt(v.Sealed)
		if e != nil || clear != string(raw) {
			return errors.New("recovery material mismatch")
		}
		sealed = v.Sealed
		err = nil
	} else if err == nil {
		_, err = f.Write(envelope)
		if err == nil {
			err = f.Sync()
		}
		closeErr := f.Close()
		if err == nil {
			err = closeErr
		}
		if err == nil {
			dir, e := os.Open(p.recovery)
			if e == nil {
				err = dir.Sync()
				dir.Close()
			} else {
				err = e
			}
		}
	}
	if err != nil {
		return errors.New("encrypted recovery write failed")
	}
	// One transaction records receipt and the corresponding intake count. A failed
	// commit is retried idempotently while the encrypted recovery file stays intact.
	for attempt := 0; attempt < 3; attempt++ {
		err = p.commitKey(ctx, j, a, result.KeyID, sealed, digest)
		if err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(attempt+1) * 200 * time.Millisecond):
		}
	}
	return errors.New("key receipt requires recovery for intake " + strconv.FormatInt(j.Intake, 10))
}
func (p *platformManager) commitKey(ctx context.Context, j platformJob, a platformIssuance, keyID, sealed, fingerprint string) error {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE public.accountdesk_platform_issuance SET state='saved',sealed_key=$4,fingerprint=$5,provider_key_id=$6,updated_at=now() WHERE owner_id=$1 AND intake_id=$2 AND issuance_id=$3`, j.Owner, j.Intake, a.ID, sealed, fingerprint, keyID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil || n != 1 {
		return errors.New("missing issuance")
	}
	res, err = tx.ExecContext(ctx, `UPDATE public.account_desk_intake SET admin_key_count=1 WHERE owner_id=$1 AND id=$2`, j.Owner, j.Intake)
	if err != nil {
		return err
	}
	n, err = res.RowsAffected()
	if err != nil || n != 1 {
		return errors.New("missing intake")
	}
	_, err = tx.ExecContext(ctx, `UPDATE public.accountdesk_platform_jobs SET status='completed',message_code='KEY_SAVED',verification_kind='',updated_at=now() WHERE owner_id=$1 AND intake_id=$2 AND job_id=$3`, j.Owner, j.Intake, j.ID)
	if err != nil {
		return err
	}
	return tx.Commit()
}

package main

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Private additive schema, independent from the core migrations and rollback compatible.
const platformDDL = `CREATE TABLE IF NOT EXISTS public.accountdesk_platform_jobs (
 owner_id BIGINT NOT NULL, intake_id BIGINT NOT NULL, job_id TEXT NOT NULL UNIQUE,
 actor_session TEXT NOT NULL, instance_id TEXT NOT NULL,
 status TEXT NOT NULL, message_code TEXT NOT NULL DEFAULT '', organization_id TEXT NOT NULL DEFAULT '',
 organization_role TEXT NOT NULL DEFAULT '', verification_kind TEXT NOT NULL DEFAULT '',
 expires_at TIMESTAMPTZ NOT NULL, updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
 PRIMARY KEY(owner_id,intake_id));
CREATE TABLE IF NOT EXISTS public.accountdesk_platform_issuance (
 owner_id BIGINT NOT NULL, intake_id BIGINT NOT NULL, issuance_id TEXT NOT NULL UNIQUE,
 job_id TEXT NOT NULL, organization_id TEXT NOT NULL, key_name TEXT NOT NULL,
 state TEXT NOT NULL CHECK(state IN ('reserved','saved','outcome_unknown')),
 sealed_key TEXT NOT NULL DEFAULT '', fingerprint TEXT NOT NULL DEFAULT '', provider_key_id TEXT NOT NULL DEFAULT '',
 created_at TIMESTAMPTZ NOT NULL DEFAULT now(), updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
 PRIMARY KEY(owner_id,intake_id));`
const platformReadySQL = `SELECT NOT EXISTS (SELECT owner_id,intake_id,job_id,actor_session,instance_id,status,message_code,organization_id,organization_role,verification_kind,expires_at,updated_at FROM public.accountdesk_platform_jobs LIMIT 0) AND NOT EXISTS (SELECT owner_id,intake_id,issuance_id,job_id,organization_id,key_name,state,sealed_key,fingerprint,provider_key_id FROM public.accountdesk_platform_issuance LIMIT 0)`

func ensurePlatform(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, platformDDL); err != nil {
		return errors.New("private platform schema unavailable")
	}
	return nil
}
func platformSchemaCheck(ctx context.Context, q queryer) error {
	var ok bool
	if err := q.QueryRowContext(ctx, platformReadySQL).Scan(&ok); err != nil || !ok {
		return errors.New("private platform schema required")
	}
	return nil
}

type platformJob struct {
	Owner, Intake                                           int64
	ID, Session, Instance, Status, Message, Org, Role, Kind string
	Expires                                                 time.Time
}

const platformJobColumns = `owner_id,intake_id,job_id,actor_session,instance_id,status,message_code,organization_id,organization_role,verification_kind,expires_at`

func readPlatformJob(ctx context.Context, q queryer, owner, intake int64) (platformJob, error) {
	j := platformJob{}
	err := q.QueryRowContext(ctx, `SELECT `+platformJobColumns+` FROM public.accountdesk_platform_jobs WHERE owner_id=$1 AND intake_id=$2`, owner, intake).Scan(&j.Owner, &j.Intake, &j.ID, &j.Session, &j.Instance, &j.Status, &j.Message, &j.Org, &j.Role, &j.Kind, &j.Expires)
	return j, err
}

type platformIssuance struct{ ID, JobID, Org, Name, State string }

func readIssuance(ctx context.Context, q queryer, owner, intake int64) (platformIssuance, error) {
	var a platformIssuance
	err := q.QueryRowContext(ctx, `SELECT issuance_id,job_id,organization_id,key_name,state FROM public.accountdesk_platform_issuance WHERE owner_id=$1 AND intake_id=$2`, owner, intake).Scan(&a.ID, &a.JobID, &a.Org, &a.Name, &a.State)
	return a, err
}

func (p *platformManager) update(ctx context.Context, j platformJob, status, code, org, role, kind string) error {
	_, err := p.db.ExecContext(ctx, `UPDATE public.accountdesk_platform_jobs SET status=$4,message_code=$5,organization_id=$6,organization_role=$7,verification_kind=$8,updated_at=now() WHERE owner_id=$1 AND intake_id=$2 AND job_id=$3`, j.Owner, j.Intake, j.ID, status, code, org, role, kind)
	return err
}
func (p *platformManager) unknown(ctx context.Context, j platformJob) {
	_, _ = p.db.ExecContext(ctx, `UPDATE public.accountdesk_platform_issuance SET state='outcome_unknown',updated_at=now() WHERE owner_id=$1 AND intake_id=$2 AND job_id=$3 AND state='reserved'`, j.Owner, j.Intake, j.ID)
	_ = p.update(ctx, j, "outcome_unknown", "OUTCOME_UNKNOWN", j.Org, j.Role, "")
}

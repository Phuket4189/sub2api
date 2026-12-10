-- Installed only by the private accountdesk migration, after both source tables exist.
CREATE TABLE IF NOT EXISTS public.accountdesk_operation_events (
  id BIGSERIAL PRIMARY KEY,
  occurred_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
  owner_id BIGINT NOT NULL CHECK (owner_id > 0), intake_id BIGINT NOT NULL,
  job_id TEXT NOT NULL DEFAULT '', action TEXT NOT NULL, status TEXT NOT NULL,
  message_code TEXT NOT NULL DEFAULT '', changed_fields TEXT[] NOT NULL DEFAULT '{}'
);
CREATE INDEX IF NOT EXISTS accountdesk_event_owner_idx ON public.accountdesk_operation_events(owner_id,id DESC);
CREATE INDEX IF NOT EXISTS accountdesk_event_intake_idx ON public.accountdesk_operation_events(owner_id,intake_id,id DESC);
CREATE INDEX IF NOT EXISTS accountdesk_event_job_idx ON public.accountdesk_operation_events(owner_id,job_id,id DESC) WHERE job_id <> '';

CREATE OR REPLACE FUNCTION public.accountdesk_audit_intake() RETURNS trigger LANGUAGE plpgsql SET search_path = pg_catalog AS $$
DECLARE fields text[];
BEGIN
  IF TG_OP = 'DELETE' THEN
    INSERT INTO public.accountdesk_operation_events(owner_id,intake_id,action,status) VALUES (OLD.owner_id,OLD.id,'account_deleted','completed');
  ELSIF TG_OP = 'INSERT' THEN
    INSERT INTO public.accountdesk_operation_events(owner_id,intake_id,action,status) VALUES (NEW.owner_id,NEW.id,'account_added','completed');
  ELSE
    -- Compare typed columns in memory; only these literal names enter the journal.
    fields := array_remove(ARRAY[
      CASE WHEN (NEW.account,NEW.account_key) IS DISTINCT FROM (OLD.account,OLD.account_key) THEN 'account' END,
      CASE WHEN NEW.note IS DISTINCT FROM OLD.note THEN 'note' END,
      CASE WHEN NEW.has_mailbox IS DISTINCT FROM OLD.has_mailbox THEN 'has_mailbox' END,
      CASE WHEN NEW.sealed_material IS DISTINCT FROM OLD.sealed_material THEN 'sealed_material' END,
      CASE WHEN NEW.oauth_row_id IS DISTINCT FROM OLD.oauth_row_id THEN 'oauth_row_id' END,
      CASE WHEN NEW.recharge_cards IS DISTINCT FROM OLD.recharge_cards THEN 'recharge_cards' END,
      CASE WHEN NEW.stock_status IS DISTINCT FROM OLD.stock_status THEN 'stock_status' END,
      CASE WHEN NEW.cost_cents IS DISTINCT FROM OLD.cost_cents THEN 'cost_cents' END,
      CASE WHEN NEW.revenue_cents IS DISTINCT FROM OLD.revenue_cents THEN 'revenue_cents' END,
      CASE WHEN NEW.admin_note IS DISTINCT FROM OLD.admin_note THEN 'admin_note' END,
      CASE WHEN NEW.quota_5h_percent IS DISTINCT FROM OLD.quota_5h_percent THEN 'quota_5h_percent' END,
      CASE WHEN NEW.quota_7d_percent IS DISTINCT FROM OLD.quota_7d_percent THEN 'quota_7d_percent' END,
      CASE WHEN NEW.quota_checked_at IS DISTINCT FROM OLD.quota_checked_at THEN 'quota_checked_at' END,
      CASE WHEN NEW.admin_key_count IS DISTINCT FROM OLD.admin_key_count THEN 'admin_key_count' END,
      CASE WHEN NEW.project_key_count IS DISTINCT FROM OLD.project_key_count THEN 'project_key_count' END
    ],NULL);
    IF cardinality(fields) > 0 THEN
      INSERT INTO public.accountdesk_operation_events(owner_id,intake_id,action,status,changed_fields) VALUES (NEW.owner_id,NEW.id,'account_updated','completed',fields);
    END IF;
  END IF;
  RETURN NULL;
END $$;
DROP TRIGGER IF EXISTS accountdesk_audit_intake ON public.account_desk_intake;
CREATE TRIGGER accountdesk_audit_intake AFTER INSERT OR UPDATE OR DELETE ON public.account_desk_intake FOR EACH ROW EXECUTE FUNCTION public.accountdesk_audit_intake();

CREATE OR REPLACE FUNCTION public.accountdesk_audit_platform() RETURNS trigger LANGUAGE plpgsql SET search_path = pg_catalog AS $$
BEGIN
  IF TG_OP = 'UPDATE' THEN
    IF (OLD.job_id,OLD.status,OLD.message_code) IS NOT DISTINCT FROM (NEW.job_id,NEW.status,NEW.message_code) THEN RETURN NULL; END IF;
  END IF;
  INSERT INTO public.accountdesk_operation_events(owner_id,intake_id,job_id,action,status,message_code)
  VALUES (NEW.owner_id,NEW.intake_id,NEW.job_id,'platform',
    CASE WHEN NEW.status IN ('logging_in','awaiting_verification','challenge_required','ready','creating_admin_key','completed','failed','cancelled','outcome_unknown') THEN NEW.status ELSE 'unknown' END,
    CASE WHEN NEW.message_code IN ('SESSION_EXPIRED','CANCELLED','WORKER_UNAVAILABLE','DESK_WAIT_TIMEOUT','LOGIN_FAILED','READY','IDENTITY_MISMATCH','VERIFICATION_REQUIRED','CHALLENGE_REQUIRED','OWNER_REQUIRED','LAYOUT_CHANGED','OUTCOME_UNKNOWN','KEY_SAVED') THEN NEW.message_code ELSE '' END);
  RETURN NULL;
END $$;
DROP TRIGGER IF EXISTS accountdesk_audit_platform ON public.accountdesk_platform_jobs;
CREATE TRIGGER accountdesk_audit_platform AFTER INSERT OR UPDATE ON public.accountdesk_platform_jobs FOR EACH ROW EXECUTE FUNCTION public.accountdesk_audit_platform();

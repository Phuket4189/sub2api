package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/mail"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

const platformLock int64 = 751490114

var errPlatformBusy = errors.New("platform busy")
var errPlatformInput = errors.New("platform input")
var errPlatformSession = errors.New("platform session")
var errPlatformMaterial = errors.New("platform material")
var errPlatformUnknown = errors.New("platform issuance ambiguous")
var codePattern = regexp.MustCompile(`^[0-9]{6,8}$`)
var keyNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._-]{0,63}$`)
var orgPattern = regexp.MustCompile(`^org-[A-Za-z0-9_-]{1,120}$`)
var adminSecretPattern = regexp.MustCompile(`^sk-admin-[A-Za-z0-9_-]{16,512}$`)

type platformManager struct {
	auditStep          func(context.Context, platformJob, string, string)
	db                 *sql.DB
	enc                service.SecretEncryptor
	worker             *platformWorker
	core               *coreClient
	instance, recovery string
	life               context.Context
	mu                 sync.Mutex
	active             map[string]context.CancelFunc
}

func randomPlatformID() string {
	var b [24]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("secure randomness unavailable")
	}
	return hex.EncodeToString(b[:])
}
func newPlatformManager(ctx context.Context, db *sql.DB, enc service.SecretEncryptor, core *coreClient) (*platformManager, error) {
	w, err := configuredPlatformWorker()
	if err != nil {
		return nil, err
	}
	recovery := os.Getenv("ACCOUNTDESK_PLATFORM_RECOVERY_DIR")
	if recovery != "" {
		absolute, err := filepath.Abs(recovery)
		if err != nil || absolute != recovery {
			return nil, errConfig
		}
		resolved, resolveErr := filepath.EvalSymlinks(recovery)
		if resolveErr != nil || resolved != recovery {
			return nil, errConfig
		}
		st, err := os.Lstat(recovery)
		if err != nil || !st.IsDir() || st.Mode().Perm() != 0700 {
			return nil, errConfig
		}
	}
	return &platformManager{db: db, enc: enc, worker: w, core: core, instance: randomPlatformID(), recovery: recovery, life: ctx, active: map[string]context.CancelFunc{}, auditStep: deskStepWriter(db)}, nil
}

type platformView struct {
	IntakeID         int64  `json:"intake_id"`
	JobID            string `json:"job_id,omitempty"`
	Status           string `json:"status"`
	OrganizationID   string `json:"organization_id,omitempty"`
	OrganizationRole string `json:"organization_role,omitempty"`
	VerificationKind string `json:"verification_kind,omitempty"`
	CanCreate        bool   `json:"can_create_admin_key"`
	HasKey           bool   `json:"has_admin_key"`
	Count            int    `json:"admin_key_count"`
	Message          string `json:"message_code,omitempty"`
}

func (p *platformManager) status(ctx context.Context, owner, intake int64, session string) (platformView, error) {
	v := platformView{IntakeID: intake, Status: "idle"}
	var exists bool
	if err := p.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM public.account_desk_intake WHERE owner_id=$1 AND id=$2)`, owner, intake).Scan(&exists); err != nil {
		return v, err
	}
	if !exists {
		return v, sql.ErrNoRows
	}
	a, err := readIssuance(ctx, p.db, owner, intake)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return v, err
	}
	if err == nil && a.State == "saved" {
		v.Status = "completed"
		v.HasKey = true
		v.Count = 1
		v.OrganizationID = a.Org
		v.Message = "KEY_SAVED"
		return v, nil
	}
	issuance := err == nil
	j, err := readPlatformJob(ctx, p.db, owner, intake)
	if errors.Is(err, sql.ErrNoRows) {
		if issuance {
			v.Status = "outcome_unknown"
			v.Message = "OUTCOME_UNKNOWN"
		} else if p.worker == nil {
			v.Status = "disabled"
			v.Message = "DISABLED"
		}
		return v, nil
	}
	if err != nil {
		return v, err
	}
	if j.Session != session {
		// An owner may replace an expired/terminal login from an earlier JWT.
		// Issuance reservation survives every browser/actor session change.
		if issuance {
			v.Status = "outcome_unknown"
			v.Message = "OUTCOME_UNKNOWN"
			return v, nil
		}
		if !j.Expires.After(time.Now()) || !platformLive(j.Status) {
			v.Status = "failed"
			v.Message = "SESSION_EXPIRED"
			return v, nil
		}
		return v, errPlatformSession
	}
	v.JobID = j.ID
	v.Status = j.Status
	v.Message = j.Message
	v.OrganizationID = j.Org
	v.OrganizationRole = j.Role
	v.VerificationKind = j.Kind
	if issuance && (a.State == "outcome_unknown" || j.Instance != p.instance || !j.Expires.After(time.Now())) {
		v.Status = "outcome_unknown"
		v.Message = "OUTCOME_UNKNOWN"
		return v, nil
	}
	if !issuance && (j.Instance != p.instance || !j.Expires.After(time.Now())) && platformLive(j.Status) {
		v.Status = "failed"
		v.Message = "SESSION_EXPIRED"
	}
	if p.worker == nil && v.Status == "idle" {
		v.Status = "disabled"
		v.Message = "DISABLED"
	}
	v.CanCreate = p.worker != nil && p.recovery != "" && !issuance && v.Status == "ready" && j.Role == "owner" && orgPattern.MatchString(j.Org)
	return v, nil
}
func platformLive(status string) bool {
	switch status {
	case "logging_in", "awaiting_verification", "challenge_required", "ready", "creating_admin_key":
		return true
	}
	return false
}

type platformRequest struct {
	Action string `json:"platform_action"`
	Intake int64  `json:"intake_id"`
	Org    string `json:"organization_id,omitempty"`
	Name   string `json:"key_name,omitempty"`
	Code   string `json:"verification_code,omitempty"`
}

func parsePlatformRequest(raw []byte) (platformRequest, error) {
	var a platformRequest
	d := json.NewDecoder(bytes.NewReader(raw))
	t, err := d.Token()
	if err != nil || t != json.Delim('{') {
		return a, errPlatformInput
	}
	seen := map[string]bool{}
	for d.More() {
		t, err = d.Token()
		name, ok := t.(string)
		if err != nil || !ok || seen[name] {
			return a, errPlatformInput
		}
		seen[name] = true
		var value json.RawMessage
		if d.Decode(&value) != nil {
			return a, errPlatformInput
		}
	}
	if _, err = d.Token(); err != nil {
		return a, errPlatformInput
	}
	d = json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&a) != nil || d.Decode(&struct{}{}) != io.EOF || a.Intake < 1 {
		return a, errPlatformInput
	}
	switch a.Action {
	case "login", "cancel":
		if a.Org != "" || a.Name != "" || a.Code != "" {
			return a, errPlatformInput
		}
	case "verify":
		if !codePattern.MatchString(a.Code) || a.Org != "" || a.Name != "" {
			return a, errPlatformInput
		}
	case "create_admin_key":
		if !orgPattern.MatchString(a.Org) || !keyNamePattern.MatchString(a.Name) || a.Code != "" {
			return a, errPlatformInput
		}
	default:
		return a, errPlatformInput
	}
	return a, nil
}

type platformMaterial struct{ Email, Password, Factor string }

func (p *platformManager) material(ctx context.Context, owner, intake int64) (platformMaterial, error) {
	var account, key, sealed string
	err := p.db.QueryRowContext(ctx, `SELECT account,account_key,sealed_material FROM public.account_desk_intake WHERE owner_id=$1 AND id=$2`, owner, intake).Scan(&account, &key, &sealed)
	if err != nil {
		return platformMaterial{}, err
	}
	email, err := mail.ParseAddress(account)
	if err != nil || email.Address != account || !strings.Contains(account, "@") || strings.ContainsAny(account, "\r\n") {
		return platformMaterial{}, errPlatformInput
	}
	plain, err := p.enc.Decrypt(sealed)
	if err != nil {
		return platformMaterial{}, errPlatformMaterial
	}
	var envelope struct {
		Purpose  string `json:"purpose"`
		Owner    int64  `json:"owner"`
		Key      string `json:"account_key"`
		Password string `json:"password"`
		Factor   string `json:"second_factor"`
	}
	if json.Unmarshal([]byte(plain), &envelope) != nil || envelope.Purpose != "account_desk_intake/v1" || envelope.Owner != owner || envelope.Key != key || key != strings.ToLower(strings.TrimSpace(account)) || envelope.Password == "" || len(envelope.Password) > 4096 || len(envelope.Factor) > 512 {
		return platformMaterial{}, errPlatformMaterial
	}
	return platformMaterial{account, envelope.Password, envelope.Factor}, nil
}

// A connection-scoped advisory lock serializes workers across blue/green slots.
func (p *platformManager) operation(ctx context.Context) (*sql.Conn, error) {
	conn, err := p.db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	var ok bool
	if err = conn.QueryRowContext(ctx, `SELECT pg_try_advisory_lock($1)`, platformLock).Scan(&ok); err != nil || !ok {
		if err != nil {
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
		conn.Close()
		if err != nil {
			return nil, err
		}
		return nil, errPlatformBusy
	}
	return conn, nil
}
func releaseOperation(conn *sql.Conn) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_unlock($1)`, platformLock); err != nil {
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
	}
	_ = conn.Close()
}

func (p *platformManager) start(ctx context.Context, owner int64, session string, auth credentials, a platformRequest) (platformView, error) {
	current, err := p.status(ctx, owner, a.Intake, session)
	if err != nil {
		return current, err
	}
	if current.HasKey {
		return current, nil
	}
	if a.Action == "cancel" {
		return p.cancel(ctx, owner, session, a.Intake)
	}
	if current.Status == "outcome_unknown" {
		return current, errPlatformUnknown
	}
	if p.worker == nil {
		return current, workerErr
	}
	conn, err := p.operation(ctx)
	if err != nil {
		return current, err
	}
	owned := true
	defer func() {
		if owned {
			releaseOperation(conn)
		}
	}()
	j, err := readPlatformJob(ctx, p.db, owner, a.Intake)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return current, err
	}
	if a.Action == "login" {
		if err == nil && j.Instance == p.instance && j.Expires.After(time.Now()) && platformLive(j.Status) {
			return current, nil
		}
		material, err := p.material(ctx, owner, a.Intake)
		if err != nil {
			return current, err
		}
		// One live browser session globally, not one for every HTTP caller.
		var active bool
		if err = p.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM public.accountdesk_platform_jobs WHERE expires_at>now() AND status IN ('logging_in','awaiting_verification','challenge_required','ready','creating_admin_key') AND (owner_id<>$1 OR intake_id<>$2))`, owner, a.Intake).Scan(&active); err != nil {
			return current, err
		}
		if active {
			return current, errPlatformBusy
		}
		j = platformJob{Owner: owner, Intake: a.Intake, ID: randomPlatformID(), Session: session, Instance: p.instance, Status: "logging_in", Expires: time.Now().Add(10 * time.Minute)}
		_, err = p.db.ExecContext(ctx, `INSERT INTO public.accountdesk_platform_jobs(owner_id,intake_id,job_id,actor_session,instance_id,status,expires_at) VALUES($1,$2,$3,$4,$5,'logging_in',$6) ON CONFLICT(owner_id,intake_id) DO UPDATE SET job_id=EXCLUDED.job_id,actor_session=EXCLUDED.actor_session,instance_id=EXCLUDED.instance_id,status='logging_in',message_code='',organization_id='',organization_role='',verification_kind='',expires_at=EXCLUDED.expires_at,updated_at=now()`, owner, a.Intake, j.ID, session, p.instance, j.Expires)
		if err != nil {
			return current, err
		}
		owned = false
		p.launch(conn, j, auth, "/login", map[string]string{"session_id": j.ID, "email": material.Email, "password": material.Password, "second_factor": material.Factor}, material.Email, platformIssuance{})
	} else {
		if err != nil || j.Session != session || j.Instance != p.instance || !j.Expires.After(time.Now()) {
			return current, errPlatformSession
		}
		switch a.Action {
		case "verify":
			if j.Status != "awaiting_verification" {
				return current, errPlatformInput
			}
			material, err := p.material(ctx, owner, a.Intake)
			if err != nil {
				return current, err
			}
			if err = p.update(ctx, j, "logging_in", "", j.Org, j.Role, j.Kind); err != nil {
				return current, err
			}
			owned = false
			p.launch(conn, j, auth, "/verify", map[string]string{"session_id": j.ID, "code": a.Code}, material.Email, platformIssuance{})
		case "create_admin_key":
			if !current.CanCreate || j.Status != "ready" || j.Org != a.Org || j.Role != "owner" {
				return current, errPlatformInput
			}
			material, err := p.material(ctx, owner, a.Intake)
			if err != nil {
				return current, err
			}
			issue := platformIssuance{ID: randomPlatformID(), JobID: j.ID, Org: a.Org, Name: a.Name, State: "reserved"}
			tx, err := p.db.BeginTx(ctx, nil)
			if err != nil {
				return current, err
			}
			defer tx.Rollback()
			res, err := tx.ExecContext(ctx, `INSERT INTO public.accountdesk_platform_issuance(owner_id,intake_id,issuance_id,job_id,organization_id,key_name,state) VALUES($1,$2,$3,$4,$5,$6,'reserved') ON CONFLICT(owner_id,intake_id) DO NOTHING`, owner, a.Intake, issue.ID, j.ID, issue.Org, issue.Name)
			if err != nil {
				return current, err
			}
			n, err := res.RowsAffected()
			if err != nil || n != 1 {
				return current, errPlatformUnknown
			}
			_, err = tx.ExecContext(ctx, `UPDATE public.accountdesk_platform_jobs SET status='creating_admin_key',message_code='',updated_at=now() WHERE owner_id=$1 AND intake_id=$2 AND job_id=$3`, owner, a.Intake, j.ID)
			if err != nil {
				return current, err
			}
			if err = tx.Commit(); err != nil {
				return current, err
			}
			owned = false
			p.launch(conn, j, auth, "/create-key", map[string]string{"session_id": j.ID, "email": material.Email, "organization_id": a.Org, "name": a.Name, "issuance_id": issue.ID}, material.Email, issue)
		}
	}
	return p.status(ctx, owner, a.Intake, session)
}

func (p *platformManager) launch(conn *sql.Conn, j platformJob, auth credentials, path string, payload any, email string, issue platformIssuance) {
	ctx, cancel := context.WithTimeout(p.life, 105*time.Second)
	p.mu.Lock()
	p.active[j.ID] = cancel
	p.mu.Unlock()
	go func() {
		defer releaseOperation(conn)
		defer cancel()
		defer func() { p.mu.Lock(); delete(p.active, j.ID); p.mu.Unlock() }()
		persistCtx, done := context.WithTimeout(context.Background(), 115*time.Second)
		defer done()
		// Recheck core immediately before external action; a stale task never bypasses current auth.
		if actor, d := p.core.authenticate(ctx, auth); d.status != 0 || actor.ID != j.Owner {
			if issue.ID != "" {
				p.unknown(persistCtx, j)
			} else {
				_ = p.update(persistCtx, j, "failed", "SESSION_EXPIRED", j.Org, j.Role, "")
			}
			return
		}
		// Close the cancellation gap between durable transition and goroutine registration.
		current, checkErr := readPlatformJob(ctx, p.db, j.Owner, j.Intake)
		want := "logging_in"
		if issue.ID != "" {
			want = "creating_admin_key"
		}
		if checkErr != nil || current.ID != j.ID || current.Session != j.Session || current.Status != want {
			if issue.ID != "" {
				p.unknown(persistCtx, j)
			}
			return
		}
		if p.auditStep != nil {
			p.auditStep(ctx, j, want, "DESK_AUTH_CHECKED")
			p.auditStep(ctx, j, want, "DESK_DISPATCHING")
		}
		result, err := p.worker.call(ctx, path, payload)
		if err == nil && p.auditStep != nil {
			p.auditStep(persistCtx, j, want, "DESK_REPLY_RECEIVED")
		}
		if issue.ID != "" {
			if err != nil || result.Status != "created" {
				// Receipt lookup is read-only and may recover a lost creation response. It never clicks again.
				recoveryCtx, c := context.WithTimeout(persistCtx, 8*time.Second)
				receipt, re := p.worker.call(recoveryCtx, "/receipt", map[string]string{"session_id": j.ID, "issuance_id": issue.ID})
				c()
				if re == nil && receipt.Status == "created" {
					result = receipt
					err = nil
				}
			}
			if err != nil || result.Status != "created" || !strings.EqualFold(result.Email, email) || result.OrganizationID != issue.Org || result.OrganizationRole != "owner" || !adminSecretPattern.MatchString(result.AdminKey) {
				p.unknown(persistCtx, j)
				return
			}
			if p.saveKey(persistCtx, j, issue, result) != nil {
				p.unknown(persistCtx, j)
				return
			}
			ackCtx, c := context.WithTimeout(persistCtx, 5*time.Second)
			_, _ = p.worker.call(ackCtx, "/ack", map[string]string{"session_id": j.ID, "issuance_id": issue.ID})
			c()
			return
		}
		if ctx.Err() != nil {
			_ = p.update(persistCtx, j, "cancelled", "CANCELLED", j.Org, j.Role, "")
			return
		}
		if err != nil {
			code := "WORKER_UNAVAILABLE"
			if errors.Is(err, deskWaitTimeout) {
				code = "DESK_WAIT_TIMEOUT"
			}
			_ = p.update(persistCtx, j, "failed", code, "", "", "")
			return
		}
		status, code := "failed", "LOGIN_FAILED"
		switch result.Status {
		case "authenticated":
			if strings.EqualFold(result.Email, email) {
				status, code = "ready", "READY"
			} else {
				code = "IDENTITY_MISMATCH"
			}
		case "verification_required":
			status, code = "awaiting_verification", "VERIFICATION_REQUIRED"
		case "challenge_required":
			status, code = "challenge_required", "CHALLENGE_REQUIRED"
		case "owner_required":
			code = "OWNER_REQUIRED"
		case "identity_mismatch":
			code = "IDENTITY_MISMATCH"
		case "layout_changed":
			code = "LAYOUT_CHANGED"
		}
		_ = p.update(persistCtx, j, status, code, result.OrganizationID, result.OrganizationRole, result.VerificationKind)
	}()
}

func (p *platformManager) cancel(ctx context.Context, owner int64, session string, intake int64) (platformView, error) {
	j, err := readPlatformJob(ctx, p.db, owner, intake)
	if err != nil {
		return platformView{}, err
	}
	if j.Session != session {
		return platformView{}, errPlatformSession
	}
	a, e := readIssuance(ctx, p.db, owner, intake)
	if e != nil && !errors.Is(e, sql.ErrNoRows) {
		return platformView{}, e
	}
	if e == nil && a.State == "saved" {
		return p.status(ctx, owner, intake, session)
	}
	p.mu.Lock()
	if c := p.active[j.ID]; c != nil {
		c()
	}
	p.mu.Unlock()
	if e == nil {
		p.unknown(ctx, j)
	} else {
		_ = p.update(ctx, j, "cancelled", "CANCELLED", j.Org, j.Role, "")
	}
	if p.worker != nil {
		go func() {
			c, done := context.WithTimeout(context.Background(), 5*time.Second)
			defer done()
			_, _ = p.worker.call(c, "/cancel", map[string]string{"session_id": j.ID})
		}()
	}
	return p.status(ctx, owner, intake, session)
}

func platformError(c *gin.Context, err error) {
	d := denial{503, "PLATFORM_UNAVAILABLE"}
	switch {
	case errors.Is(err, sql.ErrNoRows):
		d = denial{404, "NOT_FOUND"}
	case errors.Is(err, errPlatformInput):
		d = denial{400, "INVALID_PLATFORM_INPUT"}
	case errors.Is(err, errPlatformSession):
		d = denial{409, "PLATFORM_SESSION_MISMATCH"}
	case errors.Is(err, errPlatformBusy):
		d = denial{409, "PLATFORM_BUSY"}
	case errors.Is(err, errPlatformMaterial):
		d = denial{409, "PLATFORM_MATERIAL_INVALID"}
	case errors.Is(err, errPlatformUnknown):
		d = denial{409, "OUTCOME_UNKNOWN"}
	}
	reject(c.Writer, d)
}

func (s *runtimeHTTP) platformGet(c *gin.Context) {
	id, err := strconv.ParseInt(c.Query("platform_record_id"), 10, 64)
	if err != nil || id < 1 {
		platformError(c, errPlatformInput)
		return
	}
	if s.platform == nil {
		reject(c.Writer, denial{503, "PLATFORM_DISABLED"})
		return
	}
	owner := c.GetInt64("platform.owner")
	view, err := s.platform.status(c.Request.Context(), owner, id, c.GetString("platform.session"))
	if err != nil {
		platformError(c, err)
		return
	}
	reply(c.Writer, 200, gin.H{"code": 0, "data": view})
}

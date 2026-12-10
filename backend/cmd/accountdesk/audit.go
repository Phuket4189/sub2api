package main

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"net/url"
	"regexp"
	"strconv"
	"time"
	_ "time/tzdata" // Accountdesk runtime images may omit the system zoneinfo database.

	"github.com/gin-gonic/gin"
	"github.com/lib/pq"
)

//go:embed audit.sql
var auditDDL string

const auditReady = `SELECT NOT EXISTS (SELECT id,occurred_at,owner_id,intake_id,job_id,action,status,message_code,changed_fields FROM public.accountdesk_operation_events LIMIT 0) AND EXISTS (SELECT FROM pg_trigger WHERE tgrelid='public.account_desk_intake'::regclass AND tgname='accountdesk_audit_intake' AND tgenabled IN ('O','A')) AND EXISTS (SELECT FROM pg_trigger WHERE tgrelid='public.accountdesk_platform_jobs'::regclass AND tgname='accountdesk_audit_platform' AND tgenabled IN ('O','A'))`
const auditPageSize = 50

var auditJobID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,96}$`)

type auditQuery struct {
	intake, before int64
	job            string
	action, result string
	from, to       string
	zone           *time.Location
}

func parseAudit(q url.Values) (auditQuery, bool) {
	a := auditQuery{zone: time.UTC}
	if q.Get("audit") != "1" {
		return a, false
	}
	for k, v := range q {
		if len(v) != 1 {
			return a, false
		}
		switch k {
		case "audit":
		case "intake_id", "before_id":
			n, err := strconv.ParseInt(v[0], 10, 64)
			if err != nil || n < 1 || strconv.FormatInt(n, 10) != v[0] {
				return a, false
			}
			if k == "intake_id" {
				a.intake = n
			} else {
				a.before = n
			}
		case "job_id":
			if !auditJobID.MatchString(v[0]) {
				return a, false
			}
			a.job = v[0]
		case "action":
			switch v[0] {
			case "account_added", "account_updated", "account_deleted", "platform":
				a.action = v[0]
			default:
				return a, false
			}
		case "result":
			switch v[0] {
			case "success", "failed", "processing":
				a.result = v[0]
			default:
				return a, false
			}
		case "from_date", "to_date":
			day, err := time.Parse(time.DateOnly, v[0])
			if err != nil || day.Year() < 1 {
				return a, false
			}
			if k == "from_date" {
				a.from = v[0]
			} else {
				a.to = v[0]
			}
		case "timezone":
			if len(v[0]) == 0 || len(v[0]) > 64 || v[0] == "Local" {
				return a, false
			}
			zone, err := time.LoadLocation(v[0])
			if err != nil {
				return a, false
			}
			a.zone = zone
		default:
			return a, false
		}
	}
	return a, a.from == "" || a.to == "" || a.from <= a.to
}

type auditEvent struct {
	ID        int64    `json:"id"`
	Timestamp string   `json:"timestamp"`
	Intake    int64    `json:"intake_id"`
	Job       string   `json:"job_id"`
	Action    string   `json:"action"`
	Status    string   `json:"status"`
	Message   string   `json:"message_code"`
	Fields    []string `json:"changed_fields"`
}
type auditCounts struct {
	Success    int64 `json:"success"`
	Failed     int64 `json:"failed"`
	Processing int64 `json:"processing"`
}
type auditData struct {
	Events []auditEvent `json:"events"`
	Counts auditCounts  `json:"counts"`
	Next   int64        `json:"next_before_id,omitempty"`
}

const auditBucket = `CASE WHEN status IN ('completed','ready') THEN 'success'
 WHEN status IN ('failed','cancelled','outcome_unknown') THEN 'failed' ELSE 'processing' END`
const auditScope = ` FROM public.accountdesk_operation_events WHERE owner_id=$1
 AND ($2::bigint=0 OR intake_id=$2) AND ($3::text='' OR job_id=$3)
 AND ($4::text='' OR action=$4)
 AND ($6::text='' OR (occurred_at AT TIME ZONE $8)::date >= NULLIF($6,'')::date)
 AND ($7::text='' OR (occurred_at AT TIME ZONE $8)::date <= NULLIF($7,'')::date)`

// An intake mutation is its own operation. All transitions of one platform job form one operation.
// Classify the latest event in the date window before applying result or cursor.
const auditClassified = `WITH classified AS (SELECT id,occurred_at,intake_id,job_id,action,status,message_code,changed_fields,
 first_value(` + auditBucket + `) OVER op AS bucket, row_number() OVER op AS step_rank` + auditScope + `
 WINDOW op AS (PARTITION BY job_id, CASE WHEN job_id='' THEN id ELSE 0 END ORDER BY id DESC)) `
const auditFiltered = ` FROM classified WHERE ($5::text='' OR bucket=$5)`
const auditCountsSQL = auditClassified + `SELECT count(*) FILTER (WHERE bucket='success'), count(*) FILTER (WHERE bucket='failed'),
 count(*) FILTER (WHERE bucket='processing')` + auditFiltered + ` AND step_rank=1`
const auditEventsSQL = auditClassified + `SELECT id,occurred_at,intake_id,job_id,action,status,message_code,changed_fields` + auditFiltered + ` AND ($9::bigint=0 OR id<$9) ORDER BY id DESC LIMIT $10`

func readAudit(ctx context.Context, db *sql.DB, owner int64, a auditQuery) (auditData, error) {
	d := auditData{Events: []auditEvent{}}
	if owner < 1 || db == nil {
		return d, errors.New("private audit unavailable")
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return d, err
	}
	defer tx.Rollback()
	args := []any{owner, a.intake, a.job, a.action, a.result, a.from, a.to, a.zone.String()}
	if err = tx.QueryRowContext(ctx, auditCountsSQL, args...).Scan(&d.Counts.Success, &d.Counts.Failed, &d.Counts.Processing); err != nil {
		return d, err
	}
	rows, err := tx.QueryContext(ctx, auditEventsSQL, append(args, a.before, auditPageSize+1)...)
	if err != nil {
		return d, err
	}
	defer rows.Close()
	for rows.Next() {
		if len(d.Events) == auditPageSize {
			d.Next = d.Events[auditPageSize-1].ID
			break
		}
		var e auditEvent
		var at time.Time
		if err = rows.Scan(&e.ID, &at, &e.Intake, &e.Job, &e.Action, &e.Status, &e.Message, pq.Array(&e.Fields)); err != nil {
			return d, err
		}
		e.Timestamp = at.In(a.zone).Format(time.RFC3339Nano)
		d.Events = append(d.Events, e)
	}
	if err = rows.Err(); err != nil {
		return d, err
	}
	if err = rows.Close(); err != nil {
		return d, err
	}
	return d, tx.Commit()
}
func (s *runtimeHTTP) auditGet(c *gin.Context) {
	a, ok := parseAudit(c.Request.URL.Query())
	if !ok {
		reject(c.Writer, denial{400, "INVALID_AUDIT_QUERY"})
		return
	}
	owner := c.GetInt64("platform.owner")
	if owner < 1 {
		reject(c.Writer, forbidden)
		return
	}
	d, err := readAudit(c.Request.Context(), s.auditDB, owner, a)
	if err != nil {
		reject(c.Writer, unavailable)
		return
	}
	reply(c.Writer, 200, gin.H{"code": 0, "data": d})
}

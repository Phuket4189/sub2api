package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/handler/admin"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type window struct {
	sync.Mutex
	start time.Time
	used  int
}

func (b *window) allow(now time.Time, limit int) bool {
	b.Lock()
	defer b.Unlock()
	if now.Sub(b.start) >= time.Minute {
		b.start = now
		b.used = 0
	}
	if b.used >= limit {
		return false
	}
	b.used++
	return true
}

type runtimeHTTP struct {
	auditDB          *sql.DB
	core             *coreClient
	platform         *platformManager
	link             func(context.Context, int64, int64, int64) error
	req, retiredStep window
	slots            chan struct{}
	now              func() time.Time
	ready            func(context.Context) error
	routes           *gin.Engine
}

func newRuntime(u *coreClient, svc *service.AccountDeskService, ready func(context.Context) error) *runtimeHTTP {
	s := &runtimeHTTP{core: u, slots: make(chan struct{}, 8), now: time.Now, ready: ready, routes: gin.New()}
	h := admin.NewAccountDeskHandler(svc)
	s.routes.RedirectTrailingSlash = false
	s.routes.RedirectFixedPath = false
	s.routes.GET(intakePath, s.auth, func(c *gin.Context) {
		if c.Query("audit") == "1" {
			s.auditGet(c)
		} else if _, exists := c.GetQuery("platform_record_id"); exists {
			s.platformGet(c)
		} else {
			h.ListIntake(c)
		}
	})
	s.routes.POST(intakePath, s.auth, func(c *gin.Context) { s.intakePost(c, h) })
	s.routes.PATCH(intakePath, s.auth, s.linkReceipt)
	s.routes.POST(stepPath, s.auth, s.stepGone)
	return s
}
func reply(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
func reject(w http.ResponseWriter, d denial) {
	reply(w, d.status, map[string]string{"code": d.code, "reason": d.code, "message": d.code})
}
func (s *runtimeHTTP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.URL.EscapedPath() != r.URL.Path {
		w.WriteHeader(404)
		return
	}
	switch r.URL.Path {
	case "/healthz", "/readyz":
		if r.Method != "GET" {
			w.WriteHeader(405)
			return
		}
		if r.URL.RawQuery != "" {
			w.WriteHeader(400)
			return
		}
		if r.URL.Path == "/healthz" {
			w.WriteHeader(200)
			return
		}
	case intakePath:
		if r.Method != "POST" && r.Method != "GET" && r.Method != "PATCH" {
			w.WriteHeader(405)
			return
		}
	case stepPath:
		if r.Method != "POST" {
			w.WriteHeader(405)
			return
		}
	default:
		w.WriteHeader(404)
		return
	}
	if r.Method != "GET" && (r.URL.RawQuery != "" || r.URL.ForceQuery) {
		w.WriteHeader(400)
		return
	}
	if r.Method == "GET" && r.URL.Path == intakePath {
		q, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil {
			w.WriteHeader(400)
			return
		}
		if _, audit := q["audit"]; audit {
			if _, valid := parseAudit(q); !valid {
				w.WriteHeader(400)
				return
			}
		} else {
			if _, exists := q["platform_record_id"]; exists {
				for name := range q {
					if name != "platform_record_id" && name != "timezone" {
						w.WriteHeader(400)
						return
					}
				}
			}
			for name, values := range q {
				// The shared UI client adds timezone to GETs; intake pagination ignores it.
				if len(values) != 1 || (name != "page" && name != "page_size" && name != "timezone" && name != "sort_by" && name != "sort_order" && name != "platform_record_id") || (name == "timezone" && len(values[0]) > 64) {
					w.WriteHeader(400)
					return
				}
			}
		}
	}
	if !s.req.allow(s.now(), 120) {
		reject(w, denial{429, "RATE_LIMITED"})
		return
	}
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	default:
		reject(w, denial{503, "BUSY"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	r = r.WithContext(ctx)
	if r.URL.Path == "/readyz" {
		if s.ready(ctx) != nil {
			w.WriteHeader(503)
			return
		}
		w.WriteHeader(200)
		return
	}
	s.routes.ServeHTTP(w, r)
}

func (s *runtimeHTTP) auth(c *gin.Context) {
	deny := func(d denial) { reject(c.Writer, d); c.Abort() }
	a, ok := s.core.credentials(c.Request)
	if !ok {
		deny(unauthorized)
		return
	}
	id, d := s.core.authenticate(c.Request.Context(), a)
	if d.status != 0 {
		deny(d)
		return
	}
	k := sha256.Sum256([]byte(a.bearer))
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: id.ID})
	c.Set(string(middleware.ContextKeyUserRole), id.Role)
	c.Set(middleware.ContextKeySessionID, hex.EncodeToString(k[:]))
	c.Set("auth_method", service.AuditAuthMethodJWT)
	c.Set("platform.owner", id.ID)
	c.Set("platform.session", hex.EncodeToString(k[:]))
	if c.Request.Method == "PATCH" {
		c.Set("desk.receipts", id.receipts)
	}
	c.Next()
}

func (s *runtimeHTTP) stepGone(c *gin.Context) {
	if !s.retiredStep.allow(s.now(), 12) {
		reject(c.Writer, denial{429, "RATE_LIMITED"})
		return
	}
	reject(c.Writer, denial{http.StatusGone, "GONE"})
}

// Dispatch only after interactive authentication, preserving the original import decoder.
func (s *runtimeHTTP) intakePost(c *gin.Context, h *admin.AccountDeskHandler) {
	raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20))
	if err != nil {
		reject(c.Writer, denial{413, "INTAKE_BODY_LIMIT"})
		return
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		reject(c.Writer, denial{400, "INVALID_INTAKE"})
		return
	}
	if _, exists := fields["intake_action"]; exists {
		s.deleteIntake(c, raw)
		return
	}
	if _, exists := fields["platform_action"]; !exists {
		c.Request.Body = io.NopCloser(bytes.NewReader(raw))
		h.ImportIntake(c)
		return
	}
	a, err := parsePlatformRequest(raw)
	if err != nil {
		platformError(c, err)
		return
	}
	if s.platform == nil {
		reject(c.Writer, denial{503, "PLATFORM_DISABLED"})
		return
	}
	auth, ok := s.core.credentials(c.Request)
	if !ok {
		reject(c.Writer, unauthorized)
		return
	}
	result, err := s.platform.start(c.Request.Context(), c.GetInt64("platform.owner"), c.GetString("platform.session"), auth, a)
	if err != nil {
		platformError(c, err)
		return
	}
	reply(c.Writer, 200, gin.H{"code": 0, "data": result})
}

package admin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type ticketListAdmin struct {
	*stubAdminService
	reads [][]int64
	data  map[int64]service.AccountTicketHealth
	err   error
}

func (s *ticketListAdmin) TicketHealthSummaries(_ context.Context, ids []int64, _ time.Time) (map[int64]service.AccountTicketHealth, error) {
	s.reads = append(s.reads, append([]int64(nil), ids...))
	return s.data, s.err
}

func TestAdminTicketHealthListAndETag(t *testing.T) {
	for _, lite := range []string{"0", "1"} {
		t.Run("lite="+lite, func(t *testing.T) {
			s := &ticketListAdmin{stubAdminService: newStubAdminService()}
			s.accounts = []service.Account{
				{ID: 100, Name: "eligible", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth},
				{ID: 101, Name: "other", Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey},
				{ID: 102, Name: "second", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth},
			}
			h := service.EmptyAccountTicketHealth(time.Unix(36000, 0))
			s.data = map[int64]service.AccountTicketHealth{100: h, 102: h}
			r := gin.New()
			r.GET("/accounts", (&AccountHandler{adminService: s}).List)
			get := func(tag string) *httptest.ResponseRecorder {
				t.Helper()
				req := httptest.NewRequest(http.MethodGet, "/accounts?lite="+lite, nil)
				req.Header.Set("If-None-Match", tag)
				resp := httptest.NewRecorder()
				r.ServeHTTP(resp, req)
				return resp
			}
			items := func(rec *httptest.ResponseRecorder) []map[string]any {
				t.Helper()
				var payload struct {
					Data struct{ Items []map[string]any }
				}
				require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &payload))
				return payload.Data.Items
			}
			rec := get("")
			require.Equal(t, 200, rec.Code)
			require.Equal(t, [][]int64{{100, 102}}, s.reads)
			rows := items(rec)
			require.Len(t, rows[0]["ticket_health"].(map[string]any)["buckets"], 6)
			require.NotContains(t, rows[1], "ticket_health")
			require.NotContains(t, rows[1], "ticket_health_unavailable")
			tag := rec.Header().Get("ETag")
			require.NotEmpty(t, tag)
			require.Equal(t, 304, get(tag).Code)
			h.Streak, h.AutoPaused = 3, true
			s.data[100] = h
			changed := get(tag)
			require.Equal(t, 200, changed.Code)
			newTag := changed.Header().Get("ETag")
			require.NotEqual(t, tag, newTag)
			require.Equal(t, true, items(changed)[0]["ticket_health"].(map[string]any)["auto_paused"])
			delete(s.data, 102)
			partial := get(newTag)
			require.Equal(t, 200, partial.Code)
			require.Equal(t, true, items(partial)[2]["ticket_health_unavailable"])
			s.err = errors.New("storage unavailable")
			failed := get(partial.Header().Get("ETag"))
			require.Equal(t, 200, failed.Code)
			row := items(failed)[0]
			require.NotContains(t, row, "ticket_health")
			require.Equal(t, true, row["ticket_health_unavailable"])
		})
	}
}

type ticketSettingRepo struct {
	service.SettingRepository
	value             *string
	readErr, writeErr error
	writes            int
}

func (s *ticketSettingRepo) GetValue(_ context.Context, key string) (string, error) {
	if key != service.SettingKeyTicketHealthThreshold {
		panic("unexpected key")
	}
	if s.readErr != nil {
		return "", s.readErr
	}
	if s.value == nil {
		return "", service.ErrSettingNotFound
	}
	return *s.value, nil
}

func (s *ticketSettingRepo) Set(_ context.Context, key, raw string) error {
	if key != service.SettingKeyTicketHealthThreshold {
		panic("unexpected key")
	}
	s.writes++
	if s.writeErr != nil {
		return s.writeErr
	}
	s.value = &raw
	return nil
}

func TestAdminTicketHealthSettings(t *testing.T) {
	repo := &ticketSettingRepo{}
	h := &SettingHandler{settingService: service.NewSettingService(repo, &config.Config{})}
	r := gin.New()
	const path = "/api/v1/admin/settings/ticket-health"
	r.GET(path, h.GetTicketHealthSettings)
	r.PUT(path, h.UpdateTicketHealthSettings)
	call := func(method, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(rec, req)
		return rec
	}
	assertThreshold := func(rec *httptest.ResponseRecorder, value int) {
		t.Helper()
		require.Equal(t, 200, rec.Code)
		var payload struct{ Data struct{ Threshold *int } }
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &payload))
		require.NotNil(t, payload.Data.Threshold)
		require.Equal(t, value, *payload.Data.Threshold)
	}
	assertThreshold(call("GET", ""), 3)
	for _, body := range []string{"{}", `{"threshold":null}`, `{"threshold":"0"}`, `{"threshold":false}`, `{"threshold":1.5}`, `{"threshold":-1}`, `{"threshold":21}`, `{"threshold":0,"extra":true}`, `{"threshold":0} {}`} {
		require.Equal(t, 400, call("PUT", body).Code, body)
	}
	require.Zero(t, repo.writes)
	assertThreshold(call("PUT", `{"threshold":0}`), 0)
	assertThreshold(call("GET", ""), 0)
	assertThreshold(call("PUT", `{"threshold":20}`), 20)
	assertThreshold(call("GET", ""), 20)
	repo.writeErr = errors.New("failed setting write")
	require.Equal(t, 500, call("PUT", `{"threshold":1}`).Code)
	assertThreshold(call("GET", ""), 20)
	repo.readErr = errors.New("failed setting read")
	require.Equal(t, 500, call("GET", "").Code)
	repo.readErr = nil
	bad := "bad"
	repo.value = &bad
	require.Equal(t, 500, call("GET", "").Code)
}

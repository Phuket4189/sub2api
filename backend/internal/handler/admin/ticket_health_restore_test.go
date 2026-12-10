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

type restoredHealthAdmin struct {
	service.AdminService
	ids  []int64
	data map[int64]service.AccountTicketHealth
	err  error
}

func (s *restoredHealthAdmin) TicketHealthSummaries(_ context.Context, ids []int64, _ time.Time) (map[int64]service.AccountTicketHealth, error) {
	s.ids = append([]int64(nil), ids...)
	return s.data, s.err
}
func TestRestoredTicketHealthListAttachment(t *testing.T) {
	health := service.EmptyAccountTicketHealth(time.Now())
	s := &restoredHealthAdmin{data: map[int64]service.AccountTicketHealth{1: health}}
	h := &AccountHandler{adminService: s}
	accounts := []service.Account{
		{ID: 1, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth},
		{ID: 2, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey},
		{ID: 3, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth},
	}
	items := make([]AccountWithConcurrency, len(accounts))
	h.attachTicketHealth(context.Background(), accounts, items)
	require.Equal(t, []int64{1, 3}, s.ids)
	require.NotNil(t, items[0].TicketHealth)
	require.Len(t, items[0].TicketHealth.Buckets, 6)
	require.False(t, items[0].TicketHealthUnavailable)
	require.Nil(t, items[1].TicketHealth)
	require.False(t, items[1].TicketHealthUnavailable)
	require.True(t, items[2].TicketHealthUnavailable)
	s.err = errors.New("storage unavailable")
	items = make([]AccountWithConcurrency, len(accounts))
	h.attachTicketHealth(context.Background(), accounts, items)
	require.True(t, items[0].TicketHealthUnavailable)
	require.Nil(t, items[0].TicketHealth)
}

type restoredHealthSettings struct {
	service.SettingRepository
	value  *string
	writes int
}

func (s *restoredHealthSettings) GetValue(_ context.Context, key string) (string, error) {
	if key != service.SettingKeyTicketHealthThreshold {
		return "", errors.New("unexpected setting")
	}
	if s.value == nil {
		return "", service.ErrSettingNotFound
	}
	return *s.value, nil
}
func (s *restoredHealthSettings) Set(_ context.Context, key, value string) error {
	if key != service.SettingKeyTicketHealthThreshold {
		return errors.New("unexpected setting")
	}
	s.value = &value
	s.writes++
	return nil
}
func TestRestoredTicketHealthSettings(t *testing.T) {
	repo := &restoredHealthSettings{}
	h := &SettingHandler{settingService: service.NewSettingService(repo, &config.Config{})}
	r := gin.New()
	r.GET("/health-settings", h.GetTicketHealthSettings)
	r.PUT("/health-settings", h.UpdateTicketHealthSettings)
	call := func(method, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, "/health-settings", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(rec, req)
		return rec
	}
	for _, body := range []string{`{}`, `{"threshold":null}`, `{"threshold":-1}`, `{"threshold":21}`, `{"threshold":1.5}`, `{"threshold":0,"extra":true}`, `{"threshold":0} {}`} {
		require.Equal(t, 400, call(http.MethodPut, body).Code, body)
	}
	require.Zero(t, repo.writes)
	for _, value := range []int{0, 3, 20} {
		body, err := json.Marshal(map[string]int{"threshold": value})
		require.NoError(t, err)
		require.Equal(t, 200, call(http.MethodPut, string(body)).Code)
		response := call(http.MethodGet, "")
		require.Equal(t, 200, response.Code)
		var data struct{ Data struct{ Threshold int } }
		require.NoError(t, json.Unmarshal(response.Body.Bytes(), &data))
		require.Equal(t, value, data.Data.Threshold)
	}
}

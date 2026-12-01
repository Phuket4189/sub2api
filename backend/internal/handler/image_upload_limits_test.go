package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/testutil/imageuploadtest"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func uploadTestKey(platform string) *service.APIKey {
	group := &service.Group{ID: 1, Platform: platform, AllowImageGeneration: true, Status: service.StatusActive}
	return &service.APIKey{ID: 2, UserID: 3, Key: "test-key", Status: service.StatusActive, GroupID: &group.ID, Group: group}
}

// No upstream transport, account repository or billing cache backend is wired:
// reaching any of them cannot produce the expected client validation errors.
func uploadTestGateway() *OpenAIGatewayHandler {
	return &OpenAIGatewayHandler{
		gatewayService:      &service.OpenAIGatewayService{},
		apiKeyService:       &service.APIKeyService{},
		billingCacheService: &service.BillingCacheService{},
		concurrencyHelper:   &ConcurrencyHelper{concurrencyService: &service.ConcurrencyService{}},
	}
}

func serveImageRequest(t *testing.T, key *service.APIKey, f gin.HandlerFunc, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	c, _ := gin.CreateTestContext(w)
	c.Request = r
	c.Set(string(middleware.ContextKeyAPIKey), key)
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: key.UserID})
	f(c)
	c.Writer.WriteHeaderNow()
	_, selected := c.Get(opsAccountIDKey)
	require.False(t, selected, "invalid upload reached account selection")
}

func requireImageClientError(t *testing.T, w *httptest.ResponseRecorder, status int, message string) {
	t.Helper()
	require.Equal(t, status, w.Code, w.Body.String())
	require.Contains(t, w.Header().Get("Content-Type"), "application/json")
	var envelope struct {
		Error struct{ Type, Message string }
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
	require.Equal(t, "invalid_request_error", envelope.Error.Type)
	require.Contains(t, envelope.Error.Message, message)
}

// Exercise the same boundary violations through each HTTP entry point. Build
// one request per subtest so large buffers do not accumulate in the test table.
func rejectedImageUploads(t *testing.T, maxRefs int, serve func(*http.Request) *httptest.ResponseRecorder) {
	t.Helper()
	const mib = 1 << 20
	for _, tc := range []struct {
		name, mime, want string
		sizes            []int
	}{
		{"count", "image/png", "more than 10 items", nil},
		{"single", "image/png", "exceeds the 20 MB per-image limit", []int{20*mib + 1}},
		{"total", "image/png", "total image upload size exceeds the 50 MB limit", []int{20 * mib, 20 * mib, 10*mib + 1}},
		{"empty", "image/png", "image is empty", []int{0}},
		{"text", "text/plain", "must declare a PNG, JPEG or WebP", []int{4}},
		{"gif", "image/gif", "must declare a PNG, JPEG or WebP", []int{4}},
		{"spoofed-image", "image/png", "must contain PNG, JPEG or WebP", []int{4}},
		{"spoofed-text", "text/plain", "must declare a PNG, JPEG or WebP", []int{128}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var files []imageuploadtest.File
			if tc.name == "count" {
				if maxRefs == 3 {
					tc.want = "maximum of 3 source images"
				}
				for range maxRefs + 1 {
					tc.sizes = append(tc.sizes, 128)
				}
			}
			for _, size := range tc.sizes {
				f := imageuploadtest.File{Field: "image[]", MIME: tc.mime}
				switch size {
				case 0:
				case 4:
					f.Data = []byte("text")
				default:
					f.Data = imageuploadtest.PNG(t, size)
				}
				files = append(files, f)
			}
			model := "gpt-image-2"
			if maxRefs == 3 {
				model = "grok-imagine"
			}
			ct, body := imageuploadtest.Multipart(t, map[string]string{"model": model}, files...)
			req := httptest.NewRequest(http.MethodPost, "/v1/images/edits", bytes.NewReader(body))
			req.Header.Set("Content-Type", ct)
			requireImageClientError(t, serve(req), http.StatusBadRequest, tc.want)
		})
	}
}

func TestOpenAIImagesRejectsInvalidUploads(t *testing.T) {
	h, key := uploadTestGateway(), uploadTestKey(service.PlatformOpenAI)
	rejectedImageUploads(t, 10, func(req *http.Request) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		serveImageRequest(t, key, h.Images, w, req)
		return w
	})
}

func TestGrokImagesRejectsInvalidUploads(t *testing.T) {
	h, key := uploadTestGateway(), uploadTestKey(service.PlatformGrok)
	for _, path := range []string{"/v1/images/edits", "/images/generations"} {
		t.Run(path, func(t *testing.T) {
			rejectedImageUploads(t, 3, func(req *http.Request) *httptest.ResponseRecorder {
				req.URL.Path = path
				w := httptest.NewRecorder()
				serveImageRequest(t, key, h.GrokImages, w, req)
				return w
			})
		})
	}
}

type workbenchUploadKey struct{ key *service.APIKey }

func (k workbenchUploadKey) GetByID(context.Context, int64) (*service.APIKey, error) {
	return k.key, nil
}

func workbenchUpload(t *testing.T, key *service.APIKey, gateway http.HandlerFunc, req *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	req.URL.Path = "/api/v1/image-workbench/edits"
	req.Header.Set("X-API-Key-ID", strconv.FormatInt(key.ID, 10))
	w := httptest.NewRecorder()
	h := NewImageWorkbenchHandler(workbenchUploadKey{key}, gateway, nil)
	serveImageRequest(t, key, h.Edits, w, req)
	return w
}

func TestImageWorkbenchEditsPassesThroughImageErrors(t *testing.T) {
	h, key := uploadTestGateway(), uploadTestKey(service.PlatformComposite)
	rejectedImageUploads(t, 10, func(req *http.Request) *httptest.ResponseRecorder {
		return workbenchUpload(t, key, func(w http.ResponseWriter, r *http.Request) {
			require.Equal(t, "/v1/images/edits", r.URL.Path)
			require.Equal(t, "Bearer "+key.Key, r.Header.Get("Authorization"))
			r = r.WithContext(service.WithResolvedTargetPlatform(r.Context(), service.PlatformOpenAI))
			serveImageRequest(t, key, h.Images, w, r)
		}, req)
	})
}

// Generates a known number of wire bytes without allocating the request body.
type uploadByteSource struct{ read int64 }

func (s *uploadByteSource) Read(p []byte) (int, error) {
	clear(p)
	s.read += int64(len(p))
	return len(p), nil
}

func TestImageWorkbenchEditsBodyCaps(t *testing.T) {
	h, key := uploadTestGateway(), uploadTestKey(service.PlatformOpenAI)
	for _, tc := range []struct {
		name, ct string
		limit    int64
	}{
		{"multipart", "multipart/form-data; boundary=test", 52 << 20},
		{"json", "application/json; charset=utf-8", 72 << 20},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, known := range []bool{true, false} {
				t.Run(fmt.Sprintf("known_length=%t", known), func(t *testing.T) {
					source := new(uploadByteSource)
					r := httptest.NewRequest(http.MethodPost, "/", io.LimitReader(source, tc.limit+1024))
					r.ContentLength = -1
					if known {
						r.ContentLength = tc.limit + 1
					}
					r.Header.Set("Content-Type", tc.ct)
					calls := 0
					w := workbenchUpload(t, key, func(w http.ResponseWriter, r *http.Request) {
						calls++
						serveImageRequest(t, key, h.Images, w, r)
					}, r)
					requireImageClientError(t, w, http.StatusRequestEntityTooLarge, buildBodyTooLargeMessage(tc.limit))
					if known {
						require.Zero(t, calls)
						require.Zero(t, source.read)
					} else {
						require.Equal(t, 1, calls)
						require.Equal(t, tc.limit+1, source.read)
					}
				})
			}
			source := new(uploadByteSource)
			r := httptest.NewRequest(http.MethodPost, "/", io.LimitReader(source, tc.limit))
			r.ContentLength = tc.limit
			r.Header.Set("Content-Type", tc.ct)
			w := workbenchUpload(t, key, func(w http.ResponseWriter, r *http.Request) {
				n, err := io.Copy(io.Discard, r.Body)
				require.NoError(t, err)
				require.Equal(t, tc.limit, n)
				w.WriteHeader(http.StatusNoContent)
			}, r)
			require.Equal(t, http.StatusNoContent, w.Code)
		})
	}
}

func TestOpenAIImagesJSONValidationErrors(t *testing.T) {
	h, key := uploadTestGateway(), uploadTestKey(service.PlatformOpenAI)
	for _, tc := range []struct{ path, body, want string }{
		{"/images/edits", `{"images":[` + strings.Repeat(`{"image_url":"https://example.test"},`, 10) + `{"image_url":"https://example.test"}]}`, "more than 10 items"},
		{"/images/generations", `{"n":11}`, "n must be an integer between 1 and 10"},
		{"/images/generations", `{"n":1,"n":11}`, "unique fields"},
		{"/images/edits", `{"images":[{"image_url":"https://example.test","image_url":"data:image/png;base64,"}]}`, "unique fields"},
		{"/images/edits", `{"images":[{"image_url":"https://example.test"}],"mask":{"image_url":"DATA:image/png;base64,dGV4dA=="}}`, "must contain PNG, JPEG or WebP"},
	} {
		r := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		serveImageRequest(t, key, h.Images, w, r)
		requireImageClientError(t, w, http.StatusBadRequest, tc.want)
	}
}

type untouchedTaskStore struct{ service.ImageTaskStore }

func TestAsyncImageRejectsInvalidEditBeforeCreatingTask(t *testing.T) {
	// Any store call panics; a 400 must precede even the processing record.
	tasks := service.NewImageTaskServiceWithUploader(untouchedTaskStore{}, nil, 0, 0)
	h := NewAsyncImageHandler(tasks, uploadTestGateway())
	for _, platform := range []string{service.PlatformGrok, service.PlatformOpenAI, service.PlatformComposite} {
		t.Run(platform, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/v1/images/edits/async", strings.NewReader(`{"model":"model","images":[{"image_url":"data:image/png;base64,dGV4dA=="}]}`))
			r.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			if platform == service.PlatformComposite {
				r = r.WithContext(service.WithResolvedTargetPlatform(r.Context(), service.PlatformOpenAI))
			}
			serveImageRequest(t, uploadTestKey(platform), h.Submit, w, r)
			requireImageClientError(t, w, http.StatusBadRequest, "must contain PNG, JPEG or WebP")
		})
	}
}

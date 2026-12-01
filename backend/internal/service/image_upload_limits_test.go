package service

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/jpeg"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/testutil/imageuploadtest"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func parseTestImages(path, contentType string, body []byte) (*OpenAIImagesRequest, error) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", path, bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", contentType)
	return new(OpenAIGatewayService).ParseOpenAIImagesRequest(c, body)
}

func TestOpenAIImagesReferenceCount(t *testing.T) {
	png := imageuploadtest.PNG(t, 128)
	for _, count := range []int{10, 11} {
		t.Run(strconv.Itoa(count), func(t *testing.T) {
			var files []imageuploadtest.File
			var images []string
			for i := range count {
				name := []string{"image", "image[]", "image[2]"}[i%3]
				files = append(files, imageuploadtest.File{Field: name, MIME: "application/octet-stream", Data: png})
				images = append(images, `{"image_url":"https://example.test/image"}`)
			}
			// Masks and markup consume bytes, not source-image slots.
			for _, field := range []string{"mask", "markup"} {
				files = append(files, imageuploadtest.File{Field: field, Data: png})
			}
			ct, body := imageuploadtest.Multipart(t, map[string]string{"prompt": "edit", "quality": "high"}, files...)
			mp, mpErr := parseTestImages("/images/edits", ct, body)
			js, jsErr := parseTestImages("/v1/images/edits/async", "application/json", []byte(`{"images":[`+strings.Join(images, ",")+`]}`))
			if count > 10 {
				require.EqualError(t, mpErr, "images cannot contain more than 10 items")
				require.EqualError(t, jsErr, "images cannot contain more than 10 items")
				return
			}
			require.NoError(t, mpErr)
			require.NoError(t, jsErr)
			require.Len(t, js.InputImageURLs, count)
			require.Len(t, mp.Uploads, count)
			require.Equal(t, "edit", mp.Prompt)
			require.Equal(t, "high", mp.Quality)
			require.Equal(t, "image/png", mp.MaskUpload.ContentType)
			require.Equal(t, "image/png", mp.MarkupUpload.ContentType)
		})
	}
}

func TestOpenAIImagesOutputCount(t *testing.T) {
	for _, n := range []string{"1", "10", "11", "0", "-1", "10.5", "99999999999999999999999"} {
		t.Run(n, func(t *testing.T) {
			ct, body := imageuploadtest.Multipart(t, map[string]string{"n": n})
			mp, mpErr := parseTestImages("/images/generations", ct, body)
			js, jsErr := parseTestImages("/v1/images/generations", "application/json", []byte(`{"n":`+n+`}`))
			if n == "1" || n == "10" {
				require.NoError(t, mpErr)
				require.NoError(t, jsErr)
				require.Equal(t, n, strconv.Itoa(mp.N))
				require.Equal(t, mp.N, js.N)
			} else {
				require.EqualError(t, mpErr, "n must be an integer between 1 and 10")
				require.EqualError(t, jsErr, mpErr.Error())
			}
		})
	}
}

func TestOpenAIImagesMultipartSize(t *testing.T) {
	const mib = 1 << 20
	for _, tc := range []struct {
		name   string
		sizes  []int
		fields []string
		want   string
	}{
		{"empty", []int{0}, nil, "image is empty"},
		{"20MiB", []int{20 * mib}, nil, ""},
		{"20MiB+1", []int{20*mib + 1}, nil, "exceeds the 20 MB per-image limit"},
		{"50MiB", []int{20 * mib, 20 * mib, 10 * mib}, nil, ""},
		{"50MiB+1", []int{20 * mib, 20 * mib, 10*mib + 1}, nil, "total image upload size exceeds the 50 MB limit"},
		{"including-mask-and-markup", []int{20 * mib, 20 * mib, 10*mib + 1}, []string{"mask", "image", "markup"}, "total image upload size exceeds the 50 MB limit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var files []imageuploadtest.File
			for i, size := range tc.sizes {
				f := imageuploadtest.File{Field: "image[]", MIME: "image/png"}
				if tc.fields != nil {
					f.Field = tc.fields[i]
				}
				if size != 0 {
					f.Data = imageuploadtest.PNG(t, size)
				}
				files = append(files, f)
			}
			ct, body := imageuploadtest.Multipart(t, nil, files...)
			r, err := parseTestImages("/v1/images/edits", ct, body)
			if tc.want != "" {
				require.ErrorContains(t, err, tc.want)
				return
			}
			require.NoError(t, err)
			for i, upload := range r.Uploads {
				require.Len(t, upload.Data, tc.sizes[i])
			}
		})
	}
}

func TestOpenAIImagesFileFormat(t *testing.T) {
	png := imageuploadtest.PNG(t, 128)
	var jpg bytes.Buffer
	require.NoError(t, jpeg.Encode(&jpg, image.NewGray(image.Rect(0, 0, 1, 1)), nil))
	webp, err := base64.StdEncoding.DecodeString("UklGRiIAAABXRUJQVlA4IBYAAAAwAQCdASoBAAEADsD+JaQAA3AAAAAA")
	require.NoError(t, err)
	for _, tc := range []struct {
		name, declared string
		data           []byte
		canonical      string
	}{
		{"png", "Image/PNG; source=test", png, "image/png"},
		{"jpeg", "image/jpeg", jpg.Bytes(), "image/jpeg"},
		{"jpg-alias", "image/jpg", jpg.Bytes(), "image/jpeg"},
		{"webp", "image/webp", webp, "image/webp"},
		{"octet-stream", "application/octet-stream", png, "image/png"},
		{"undeclared", "", png, "image/png"},
		{"text", "text/plain", []byte("plain text"), ""},
		{"gif", "image/gif", []byte("GIF89a"), ""},
		{"spoofed-png", "image/png", []byte("plain text"), ""},
		{"spoofed-text", "text/plain", png, ""},
		{"gif-as-octet-stream", "application/octet-stream", []byte("GIF89a"), ""},
		{"riff-wave-not-webp", "image/webp", []byte("RIFF....WAVEfmt "), ""},
		{"mismatched-image-type", "image/jpeg", png, ""},
		{"malformed-header", "image/png;?", png, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ct, body := imageuploadtest.Multipart(t, nil, imageuploadtest.File{Field: "image", MIME: tc.declared, Data: tc.data})
			req, err := parseTestImages("/v1/images/edits", ct, body)
			if tc.canonical == "" {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				require.Equal(t, tc.canonical, req.Uploads[0].ContentType)
			}
		})
	}
}

// Encode directly into the JSON buffer to avoid holding multiple full-sized
// base64 strings while exercising the real decoded-byte boundaries.
func inlineSizeRequest(t *testing.T, sizes ...int) []byte {
	t.Helper()
	var body bytes.Buffer
	capacity := 512
	for _, size := range sizes {
		capacity += base64.StdEncoding.EncodedLen(size)
	}
	body.Grow(capacity)
	body.WriteString(`{"images":[`)
	for i, size := range sizes {
		switch i {
		case 1:
			body.WriteString(`],"mask":`)
		case 2:
			body.WriteString(`,"markup":`)
		}
		body.WriteString(`{"image_url":"DATA:image/png;BASE64,`)
		w := base64.NewEncoder(base64.StdEncoding, &body)
		_, err := w.Write(imageuploadtest.PNG(t, size))
		require.NoError(t, err)
		require.NoError(t, w.Close())
		body.WriteString(`"}`)
	}
	if len(sizes) == 1 {
		body.WriteByte(']')
	}
	body.WriteByte('}')
	return body.Bytes()
}

func TestOpenAIImagesInlineSize(t *testing.T) {
	const mib = 1 << 20
	for _, tc := range []struct {
		name  string
		sizes []int
		want  string
	}{
		{"20MiB", []int{20 * mib}, ""},
		{"20MiB+1", []int{20*mib + 1}, "exceeds the 20 MB per-image limit"},
		{"50MiB", []int{20 * mib, 20 * mib, 10 * mib}, ""},
		{"50MiB+1", []int{20 * mib, 20 * mib, 10*mib + 1}, "total image upload size exceeds the 50 MB limit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := inlineSizeRequest(t, tc.sizes...)
			_, err := parseTestImages("/v1/images/edits", "application/json", body)
			if tc.want != "" {
				require.ErrorContains(t, err, tc.want)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestOpenAIImagesInlineFormat(t *testing.T) {
	raw := base64.StdEncoding.EncodeToString(imageuploadtest.PNG(t, 2048))
	for _, tc := range []struct{ name, url, want string }{
		{"valid", "DaTa:IMAGE/PNG;bAsE64," + raw, ""},
		{"empty", "data:image/png;base64,", "image is empty"},
		{"bad-magic", "data:image/png;base64,dGV4dA==", "must contain PNG, JPEG or WebP"},
		{"bad-type", "data:image/gif;base64," + raw, "must declare a PNG, JPEG or WebP"},
		{"generic-type", "data:application/octet-stream;base64," + raw, "must declare a PNG, JPEG or WebP"},
		{"missing-type", "data:;base64," + raw, "must declare a PNG, JPEG or WebP"},
		{"not-base64", "data:image/png," + raw, "must be a base64"},
		{"bad-base64-at-end", "data:image/png;base64," + raw[:len(raw)-4] + "%%%?", "invalid base64"},
		{"data-after-padding", "data:image/png;base64," + raw + "AAAA", "invalid base64"},
		{"truncated-base64", "data:image/png;base64," + raw[:len(raw)-1], "invalid base64"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, field := range []string{"images", "mask", "markup"} {
				body := fmt.Sprintf(`{"images":[{"image_url":%q}]}`, tc.url)
				if field != "images" {
					body = fmt.Sprintf(`{"images":[{"image_url":"http://example.test/ref"}],%q:{"image_url":%q}}`, field, tc.url)
				}
				_, err := parseTestImages("/images/edits", "application/json", []byte(body))
				if tc.want != "" {
					require.ErrorContains(t, err, tc.want, field)
				} else {
					require.NoError(t, err, field)
				}
			}
		})
	}
}

func TestGrokMediaImageAdmission(t *testing.T) {
	png := imageuploadtest.PNG(t, 128)
	inline := "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
	fields := map[string]string{"image_url": inline, "model": "grok-imagine"}
	files := []imageuploadtest.File{{Field: "image", Data: png}, {Field: "image[]", MIME: "application/octet-stream", Data: png}, {Field: "mask", Data: png}}
	ct, body := imageuploadtest.Multipart(t, fields, files...)
	parsed, err := ParseGrokImageRequest(ct, body)
	require.NoError(t, err)
	require.Len(t, parsed.InputImageURLs, 1)
	require.Len(t, parsed.Uploads, 2)
	require.Equal(t, "image/png", parsed.MaskUpload.ContentType)
	forward, _, err := prepareGrokMediaForwardBody(GrokMediaEndpointImagesEdits, body, ct, parsed)
	require.NoError(t, err)
	require.NotContains(t, string(forward), "octet-stream")

	ct, body = imageuploadtest.Multipart(t, fields, append(files, files[0])...)
	_, err = ParseGrokImageRequest(ct, body)
	require.ErrorContains(t, err, "maximum of 3 source images")

	for _, field := range []string{"image", "images", "reference_images", "mask"} {
		body := fmt.Sprintf(`{%q:{"image_url":{"url":"DATA:image/png;base64,dGV4dA=="}}}`, field)
		_, err := ParseGrokImageRequest("application/json", []byte(body))
		require.ErrorContains(t, err, "must contain PNG, JPEG or WebP", field)
	}
	for _, tc := range []struct{ extra, want string }{
		{`"image":"data:image/png;base64,"`, "image is empty"},
		{`"images":["a","b","c","d"]`, "maximum of 3 source images"},
		{`"n":11`, "between 1 and 10"},
		{`"n":1,"n":11`, "unique fields"},
		{`"mask":[{"url":"data:image/png;base64,"}]`, "image URL is required"},
	} {
		_, err := ParseGrokImageRequest("application/json", []byte("{"+tc.extra+"}"))
		require.ErrorContains(t, err, tc.want)
	}
	_, err = ParseGrokImageRequest(ct, body[:len(body)-10])
	require.Error(t, err, "a malformed multipart request must not be partially admitted")
}

func TestGrokMediaMixedUploadTotal(t *testing.T) {
	const mib = 1 << 20
	p := imageuploadtest.PNG(t, 20*mib)
	ct, body := imageuploadtest.Multipart(t, map[string]string{
		"image_url": "data:image/png;base64," + base64.StdEncoding.EncodeToString(imageuploadtest.PNG(t, 10*mib+1)),
	}, imageuploadtest.File{Field: "image", Data: p}, imageuploadtest.File{Field: "mask", Data: p})
	_, err := ParseGrokImageRequest(ct, body)
	require.EqualError(t, err, "total image upload size exceeds the 50 MB limit")
}

func TestGrokMediaVideoInputsDoNotUseImageLimits(t *testing.T) {
	ct, body := imageuploadtest.Multipart(t, map[string]string{"model": "video"},
		imageuploadtest.File{Field: "video", MIME: "video/mp4", Data: []byte("video")},
		imageuploadtest.File{Field: "image", MIME: "image/gif", Data: []byte("GIF89a")})
	info := ParseGrokMediaRequest(ct, body)
	require.Equal(t, "video", info.Model)
	require.Len(t, info.Uploads, 1)
	require.Equal(t, "image/gif", info.Uploads[0].ContentType)
}

// Package imageuploadtest builds image request fixtures in memory.
package imageuploadtest

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"image"
	"image/png"
	"mime/multipart"
	"net/textproto"
	"testing"
)

// PNG returns a real one-pixel PNG of exactly size bytes, using an ancillary
// chunk for padding so even the multi-MiB boundary fixtures are valid images.
func PNG(t testing.TB, size int) []byte {
	t.Helper()
	var pixel bytes.Buffer
	if err := png.Encode(&pixel, image.NewGray(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	if size < pixel.Len()+12 {
		t.Fatal("not enough space for padded PNG")
	}
	out := make([]byte, size)
	iend := pixel.Len() - 12
	copy(out, pixel.Bytes()[:iend])
	chunk := out[iend : size-12]
	binary.BigEndian.PutUint32(chunk, uint32(len(chunk)-12))
	copy(chunk[4:], "paDd")
	binary.BigEndian.PutUint32(chunk[len(chunk)-4:], crc32.ChecksumIEEE(chunk[4:len(chunk)-4]))
	copy(out[size-12:], pixel.Bytes()[iend:])
	return out
}

type File struct {
	Field, MIME string
	Data        []byte
}

func Multipart(t testing.TB, fields map[string]string, files ...File) (string, []byte) {
	t.Helper()
	var body bytes.Buffer
	size := 1024 * (1 + len(files) + len(fields))
	for _, f := range files {
		size += len(f.Data)
	}
	body.Grow(size)
	w := multipart.NewWriter(&body)
	for k, v := range fields {
		if err := w.WriteField(k, v); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range files {
		h := make(textproto.MIMEHeader)
		h.Set("Content-Disposition", fmt.Sprintf(`form-data; name=%q; filename="upload"`, f.Field))
		if f.MIME != "" {
			h.Set("Content-Type", f.MIME)
		}
		p, err := w.CreatePart(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.Write(f.Data); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return w.FormDataContentType(), body.Bytes()
}

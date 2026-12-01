package service

import (
	"encoding/base64"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"
)

func parseImageOutputCount(raw string) (int, error) {
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > openAIImageMaxOutputCount {
		return 0, fmt.Errorf("n must be an integer between 1 and %d", openAIImageMaxOutputCount)
	}
	return n, nil
}

func isReferenceImageField(name string) bool {
	return name == "image" || strings.HasPrefix(name, "image[")
}

func imageTooLarge(fieldName string) error {
	return fmt.Errorf("%s exceeds the %d MB per-image limit", fieldName, openAIImageMaxUploadPartSize>>20)
}

// A generic or absent multipart Content-Type is common with FormData. A data
// URL, in contrast, must explicitly declare an allowed image media type.
func declaredImageMIME(fieldName, raw string, allowGeneric bool) (string, error) {
	mediaType, _, err := mime.ParseMediaType(raw)
	if allowGeneric && (raw == "" || (err == nil && mediaType == "application/octet-stream")) {
		return "", nil
	}
	if err == nil {
		switch mediaType {
		case "image/png", "image/jpeg", "image/webp":
			return mediaType, nil
		case "image/jpg":
			return "image/jpeg", nil
		}
	}
	return "", fmt.Errorf("%s must declare a PNG, JPEG or WebP content type", fieldName)
}

func validateUploadedImageBytes(fieldName, declaredContentType string, data []byte) (string, error) {
	if len(data) == 0 {
		return "", fmt.Errorf("%s image is empty", fieldName)
	}
	if len(data) > openAIImageMaxUploadPartSize {
		return "", imageTooLarge(fieldName)
	}
	declared, err := declaredImageMIME(fieldName, strings.TrimSpace(declaredContentType), true)
	if err != nil {
		return "", err
	}
	actual := http.DetectContentType(data)
	switch actual {
	case "image/png", "image/jpeg", "image/webp":
	default:
		return "", fmt.Errorf("%s must contain PNG, JPEG or WebP image data", fieldName)
	}
	if declared != "" && declared != actual {
		return "", fmt.Errorf("%s content type does not match the image data", fieldName)
	}
	return actual, nil
}

// Only inline images contribute bytes. Stream the entire base64 payload to
// check its encoding and decoded size without retaining another image buffer.
func validateInlineImageDataURL(fieldName, raw string) (int, error) {
	if len(raw) < 5 || !strings.EqualFold(raw[:5], "data:") {
		return 0, nil
	}
	meta, payload, ok := strings.Cut(raw[5:], ",")
	marker := strings.LastIndexByte(meta, ';')
	if !ok || marker < 0 || !strings.EqualFold(meta[marker+1:], "base64") {
		return 0, fmt.Errorf("%s must be a base64 image data URL", fieldName)
	}
	declared, err := declaredImageMIME(fieldName, meta[:marker], false)
	if err != nil {
		return 0, err
	}
	if pad := strings.IndexByte(payload, '='); pad >= 0 && strings.Trim(payload[pad:], "=\r\n") != "" {
		return 0, fmt.Errorf("%s contains invalid base64 image data", fieldName)
	}
	decoder := base64.NewDecoder(base64.StdEncoding, strings.NewReader(payload))
	var header [512]byte // http.DetectContentType uses at most 512 bytes.
	n, err := io.ReadFull(decoder, header[:])
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return 0, fmt.Errorf("%s contains invalid base64 image data", fieldName)
	}
	if _, err := validateUploadedImageBytes(fieldName, declared, header[:n]); err != nil {
		return 0, err
	}
	rest, err := io.Copy(io.Discard, io.LimitReader(decoder, int64(openAIImageMaxUploadPartSize+1-n)))
	if err != nil {
		return 0, fmt.Errorf("%s contains invalid base64 image data", fieldName)
	}
	size := n + int(rest)
	if size > openAIImageMaxUploadPartSize {
		return 0, imageTooLarge(fieldName)
	}
	return size, nil
}

type imageUploadBudget struct{ totalBytes int }

func (b *imageUploadBudget) add(size int) error {
	b.totalBytes += size
	if b.totalBytes > openAIImageMaxTotalUploadBytes {
		return fmt.Errorf("total image upload size exceeds the %d MB limit", openAIImageMaxTotalUploadBytes>>20)
	}
	return nil
}

func (b *imageUploadBudget) addURL(field, raw string) error {
	size, err := validateInlineImageDataURL(field, raw)
	if err != nil {
		return err
	}
	return b.add(size)
}

func (b *imageUploadBudget) readUpload(field string, part *multipart.Part) (OpenAIImagesUpload, error) {
	data, err := io.ReadAll(io.LimitReader(part, openAIImageMaxUploadPartSize+1))
	if err != nil {
		return OpenAIImagesUpload{}, fmt.Errorf("read multipart field %s: %w", field, err)
	}
	contentType, err := validateUploadedImageBytes(field, part.Header.Get("Content-Type"), data)
	if err != nil {
		return OpenAIImagesUpload{}, err
	}
	if err := b.add(len(data)); err != nil {
		return OpenAIImagesUpload{}, err
	}
	return OpenAIImagesUpload{FieldName: field, FileName: part.FileName(), ContentType: contentType, Data: data}, nil
}

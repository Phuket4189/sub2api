package service

import (
	"fmt"
	"mime"
	"strings"

	"github.com/tidwall/sjson"
)

// AccountExtraImagesAutoSizeFallback is an explicit compatibility option for
// providers that reject the OpenAI Images API's auto/omitted size. Other accounts
// and explicit client dimensions retain their original behavior.
const AccountExtraImagesAutoSizeFallback = "images_auto_size_fallback"

func rewriteOpenAIImagesAutoSize(account *Account, parsed *OpenAIImagesRequest, body []byte, contentType string) ([]byte, string, error) {
	if account == nil || parsed == nil {
		return body, contentType, nil
	}
	requested := strings.TrimSpace(parsed.Size)
	if requested != "" && !strings.EqualFold(requested, "auto") {
		return body, contentType, nil
	}
	fallback, _ := account.Extra[AccountExtraImagesAutoSizeFallback].(string)
	fallback = strings.TrimSpace(fallback)
	if fallback == "" {
		return body, contentType, nil
	}
	width, height, ok := parseImageBillingDimensions(fallback)
	if !ok || width > 8192 || height > 8192 {
		return nil, "", fmt.Errorf("invalid account images auto-size fallback: expected widthxheight")
	}
	fallback = fmt.Sprintf("%dx%d", width, height)
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err == nil && strings.EqualFold(mediaType, "multipart/form-data") {
		return rewriteOpenAIImagesMultipartTextField(body, contentType, "size", fallback)
	}
	rewritten, err := sjson.SetBytes(body, "size", fallback)
	if err != nil {
		return nil, "", fmt.Errorf("rewrite image auto size: %w", err)
	}
	return rewritten, contentType, nil
}

package service

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// This opt-in keeps OpenAI-style third-party video tasks separate from native xAI.
func usesOpenAIVideoProtocol(a *Account) bool {
	return a != nil && a.Platform == PlatformGrok && a.Type == AccountTypeAPIKey && a.GetExtraString("video_api_format") == "openai"
}

type openAIVideoRule struct {
	DefaultDuration   int                `json:"default_duration"`
	MinDuration       int                `json:"min_duration"`
	MaxDuration       int                `json:"max_duration"`
	DefaultResolution string             `json:"default_resolution"`
	FixedResolution   string             `json:"fixed_resolution"`
	Prices            map[string]float64 `json:"prices"`
}

func prepareOpenAIVideoBody(a *Account, endpoint GrokMediaEndpoint, body []byte) ([]byte, error) {
	if endpoint != GrokMediaEndpointVideosGenerations {
		return nil, fmt.Errorf("this video account supports generation and task lookup only")
	}
	if !gjson.ValidBytes(body) || !gjson.ParseBytes(body).IsObject() {
		return nil, fmt.Errorf("video requests require a JSON object")
	}
	model := gjson.GetBytes(body, "model").String()
	raw, err := json.Marshal(a.Extra["video_model_rules"])
	if err != nil {
		return nil, err
	}
	var rules map[string]openAIVideoRule
	if err = json.Unmarshal(raw, &rules); err != nil {
		return nil, fmt.Errorf("video pricing rules unavailable")
	}
	rule, ok := rules[model]
	if !ok {
		return nil, fmt.Errorf("video model has no verified pricing rule")
	}
	if t := gjson.GetBytes(body, "task").String(); t != "" && t != "generate" {
		return nil, fmt.Errorf("video editing and extension are not enabled on this account")
	}
	duration := rule.DefaultDuration
	d, secs := gjson.GetBytes(body, "duration"), gjson.GetBytes(body, "seconds")
	if d.Exists() && secs.Exists() {
		return nil, fmt.Errorf("provide duration or seconds, not both")
	}
	if !d.Exists() {
		d = secs
	}
	if d.Exists() {
		var number float64
		if err = json.Unmarshal([]byte(d.String()), &number); err != nil || number != float64(int(number)) {
			return nil, fmt.Errorf("video duration must be an integer number of seconds")
		}
		duration = int(number)
	}
	if duration < rule.MinDuration || duration > rule.MaxDuration || duration <= 0 {
		return nil, fmt.Errorf("video duration must be between %d and %d seconds", rule.MinDuration, rule.MaxDuration)
	}
	resolution := strings.ToLower(strings.TrimSpace(gjson.GetBytes(body, "resolution").String()))
	if resolution == "" {
		resolution = rule.DefaultResolution
	}
	if rule.FixedResolution != "" {
		if gjson.GetBytes(body, "resolution").Exists() && resolution != rule.FixedResolution {
			return nil, fmt.Errorf("this model uses fixed resolution %s", rule.FixedResolution)
		}
		resolution = rule.FixedResolution
	}
	if price, ok := rule.Prices[resolution]; !ok || price <= 0 {
		return nil, fmt.Errorf("resolution %q has no verified video price", resolution)
	}
	// Do not let alternate geometry or nested billing fields disagree with the recorded units.
	if n := gjson.GetBytes(body, "n"); n.Exists() && n.Int() != 1 {
		return nil, fmt.Errorf("submit one video per task")
	}
	for _, field := range []string{"metadata.duration", "metadata.seconds", "metadata.resolution"} {
		if gjson.GetBytes(body, field).Exists() {
			return nil, fmt.Errorf("use top-level duration and resolution for video billing")
		}
	}
	if size := gjson.GetBytes(body, "size").String(); size != "" {
		var width, height int
		if _, e := fmt.Sscanf(size, "%dx%d", &width, &height); e == nil && width > 0 && height > 0 {
			short := width
			if height < short {
				short = height
			}
			tier, known := LookupVideoBillingResolution(fmt.Sprintf("%dp", short))
			if !known || tier != resolution {
				return nil, fmt.Errorf("size and resolution must select the same video tier")
			}
		}
	}
	// Wan charges reference-video input seconds as well as output. Do not guess those units.
	if strings.HasPrefix(strings.ToLower(model), "wan") {
		for _, field := range []string{"video", "videos", "metadata.referenceVideos", "metadata.reference_videos", "referenceVideos", "reference_videos"} {
			if v := gjson.GetBytes(body, field); v.Exists() && v.Raw != "null" && v.Raw != "[]" && v.String() != "" {
				return nil, fmt.Errorf("Wan reference-video billing is not enabled; use text or image input")
			}
		}
		for _, item := range gjson.GetBytes(body, "media").Array() {
			if strings.Contains(strings.ToLower(item.Raw), "video") {
				return nil, fmt.Errorf("Wan reference-video billing is not enabled; use text or image input")
			}
		}
	}
	out, err := sjson.DeleteBytes(body, "seconds")
	if err != nil {
		return nil, err
	}
	out, err = sjson.SetBytes(out, "duration", duration)
	if err != nil {
		return nil, err
	}
	return sjson.SetBytes(out, "resolution", resolution)
}

// Normalize a private copy for existing ownership/deferred billing machinery.
// The original OpenAI response, including its completed status, is returned to clients.
func openAIVideoBillingBody(body []byte) []byte {
	if gjson.GetBytes(body, "status").String() != "completed" {
		return body
	}
	videoURL := ""
	for _, path := range []string{"url", "video_url", "result_url"} {
		if v := gjson.GetBytes(body, path).String(); v != "" {
			videoURL = v
			break
		}
	}
	if videoURL == "" {
		return body
	}
	out, err := sjson.SetBytes(body, "status", "done")
	if err != nil {
		return body
	}
	out, err = sjson.SetBytes(out, "video.url", videoURL)
	if err != nil {
		return body
	}
	// Request snapshots contain the agreed billable seconds; CDN output length is not a tariff.
	return out
}

func NormalizeVideoBillingDurationForModel(model string, seconds int) int {
	m := strings.ToLower(strings.TrimSpace(model))
	if strings.HasPrefix(m, "sd2.") || strings.HasPrefix(m, "seedance-") || strings.HasPrefix(m, "wan3.") {
		if seconds > 0 && seconds <= 30 {
			return seconds
		}
	}
	return NormalizeVideoBillingDurationSecondsOrDefault(seconds)
}

// A configured CDN allowlist is required; upstream responses cannot select arbitrary hosts.
// Content requests deliberately carry no upstream API credential and never follow redirects.
func openAIVideoContentURL(account *Account, body []byte) (string, error) {
	raw := strings.TrimSpace(gjson.GetBytes(body, "video.url").String())
	if raw == "" {
		return "", nil
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.User != nil || (parsed.Port() != "" && parsed.Port() != "443") {
		return "", fmt.Errorf("unsupported video content URL")
	}
	encoded, err := json.Marshal(account.Extra["video_content_hosts"])
	if err != nil {
		return "", err
	}
	var allowed []string
	if json.Unmarshal(encoded, &allowed) != nil {
		return "", fmt.Errorf("video content host allowlist unavailable")
	}
	for _, host := range allowed {
		if strings.EqualFold(strings.TrimSpace(host), parsed.Hostname()) {
			return parsed.String(), nil
		}
	}
	return "", fmt.Errorf("video content host is not allowed")
}

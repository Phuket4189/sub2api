package service

import (
	"context"
	"strings"
	"sync"

	"github.com/Wei-Shaw/sub2api/internal/pkg/xai"
)

type workbenchVideoSnapshotKey struct{}
type workbenchVideoSnapshot struct {
	groupID  int64
	once     sync.Once
	accounts []Account
	err      error
}

// A catalog may contain many public aliases. Share one account snapshot within
// that read-only request rather than querying the repository for each alias.
func WithWorkbenchVideoCapabilitySnapshot(ctx context.Context, groupID int64) context.Context {
	return context.WithValue(ctx, workbenchVideoSnapshotKey{}, &workbenchVideoSnapshot{groupID: groupID})
}

// WorkbenchVideoCapabilities describes the supported native-workbench subset,
// after composite routing and account model mappings have been applied. It does
// not advertise a model: model discovery still comes from the gateway catalog.
type WorkbenchVideoCapabilities struct {
	Known                bool     `json:"-"`
	TextToVideo          bool     `json:"text_to_video"`
	ImageToVideo         bool     `json:"image_to_video"`
	ReferenceImages      bool     `json:"reference_images"`
	MaxReferenceImages   int      `json:"max_reference_images"`
	VideoReference       bool     `json:"video_reference"`
	VideoReferenceMode   string   `json:"video_reference_mode,omitempty"`
	VideoReferenceReason string   `json:"video_reference_reason"`
	Resolutions          []string `json:"resolutions"`
	ReferenceResolutions []string `json:"reference_resolutions"`
	MaxDuration          int      `json:"max_duration"`
	MaxReferenceDuration int      `json:"max_reference_duration"`
	VideoMaxBytes        int      `json:"video_max_bytes"`
	VideoMaxDuration     float64  `json:"video_max_duration"`
}

// NativeGrokVideoCapabilities is deliberately conservative for unknown IDs.
// Source: docs.x.ai/developers/model-capabilities/video/{generation,editing,
// reference-to-video}, checked 2026-10-21. Editing is documented only for the
// classic model, and is a dedicated /videos/edits operation.
func NativeGrokVideoCapabilities(model string) WorkbenchVideoCapabilities {
	c := WorkbenchVideoCapabilities{
		Resolutions: []string{}, ReferenceResolutions: []string{},
		VideoReferenceReason: "该渠道模型未确认支持视频参考；请选择支持视频编辑的模型",
		VideoMaxBytes:        20 << 20, VideoMaxDuration: 8.7,
	}
	model = strings.ToLower(xai.StripGrokProviderPrefix(strings.TrimSpace(model)))
	switch model {
	case "grok-imagine-video":
		c.Known, c.TextToVideo, c.ImageToVideo, c.ReferenceImages = true, true, true, true
		c.MaxReferenceImages, c.MaxDuration, c.MaxReferenceDuration = 7, 15, 10
		c.Resolutions, c.ReferenceResolutions = []string{"480p", "720p"}, []string{"480p", "720p"}
		c.VideoReference, c.VideoReferenceMode, c.VideoReferenceReason = true, "edit", "视频编辑保留源视频时长与画幅，源 MP4 最长 8.7 秒，输出最高 720p"
	case "grok-imagine-video-1.5", "grok-imagine-video-1.5-preview", "grok-imagine-video-1.5-2026-05-30":
		c.Known, c.TextToVideo, c.ImageToVideo, c.ReferenceImages = true, true, true, true
		c.MaxReferenceImages, c.MaxDuration, c.MaxReferenceDuration = 14, 15, 15
		c.Resolutions, c.ReferenceResolutions = []string{"480p", "720p", "1080p"}, []string{"480p", "720p"}
		c.VideoReferenceReason = "该模型支持图片参考；xAI 视频编辑目前仅支持 grok-imagine-video"
	case "grok-imagine-video-1.5-lite":
		c.Known, c.TextToVideo, c.ImageToVideo = true, true, true
		c.MaxDuration = 15
		c.Resolutions = []string{"480p", "720p", "1080p"}
		c.VideoReferenceReason = "该 Lite 模型支持文本或首帧图片生成，不支持多图参考和视频编辑"
	}
	return c
}

// WorkbenchVideoCapabilities resolves every eligible account mapping. Taking
// the intersection is essential: scheduling may select any of these accounts,
// so one account's support must not authorize a different mapped model.
func (s *GatewayService) WorkbenchVideoCapabilities(ctx context.Context, groupID int64, platform, model string) (WorkbenchVideoCapabilities, error) {
	unknown := NativeGrokVideoCapabilities("")
	if s == nil || s.accountRepo == nil || groupID <= 0 || platform != PlatformGrok {
		return unknown, nil
	}
	var accounts []Account
	var err error
	if snapshot, ok := ctx.Value(workbenchVideoSnapshotKey{}).(*workbenchVideoSnapshot); ok && snapshot.groupID == groupID {
		snapshot.once.Do(func() { snapshot.accounts, snapshot.err = s.accountRepo.ListSchedulableByGroupID(ctx, groupID) })
		accounts, err = snapshot.accounts, snapshot.err
	} else {
		accounts, err = s.accountRepo.ListSchedulableByGroupID(ctx, groupID)
	}
	if err != nil {
		return unknown, err
	}
	var found bool
	var result WorkbenchVideoCapabilities
	for _, account := range accounts {
		if account.Platform != platform || !account.IsModelSupportedInGroup(&groupID, model) {
			continue
		}
		// The public model name does not establish the provider's wire protocol.
		// Any eligible OpenAI-compatible account could be selected by scheduling;
		// it must not inherit native xAI image/reference/editing capabilities.
		if usesOpenAIVideoProtocol(&account) {
			unknown.VideoReferenceReason = "当前渠道包含 OpenAI 兼容视频协议账号；原生工作台尚未验证该协议的生成和参考能力，请使用视频工作室"
			return unknown, nil
		}
		current := NativeGrokVideoCapabilities(account.GetMappedModel(model))
		if !found {
			result, found = current, true
			continue
		}
		result.Known = result.Known && current.Known
		result.TextToVideo = result.TextToVideo && current.TextToVideo
		result.ImageToVideo = result.ImageToVideo && current.ImageToVideo
		result.ReferenceImages = result.ReferenceImages && current.ReferenceImages
		result.VideoReference = result.VideoReference && current.VideoReference
		result.MaxReferenceImages = min(result.MaxReferenceImages, current.MaxReferenceImages)
		result.MaxDuration = min(result.MaxDuration, current.MaxDuration)
		result.MaxReferenceDuration = min(result.MaxReferenceDuration, current.MaxReferenceDuration)
		result.Resolutions = intersectWorkbenchValues(result.Resolutions, current.Resolutions)
		result.ReferenceResolutions = intersectWorkbenchValues(result.ReferenceResolutions, current.ReferenceResolutions)
	}
	if !found {
		return unknown, nil
	}
	if !result.VideoReference {
		result.VideoReferenceMode = ""
		result.VideoReferenceReason = "当前渠道的实际模型映射不统一支持视频编辑；可选择支持该能力的其他渠道或模型"
	}
	return result, nil
}

func intersectWorkbenchValues(a, b []string) []string {
	out := make([]string, 0, len(a))
	for _, v := range a {
		for _, other := range b {
			if v == other {
				out = append(out, v)
				break
			}
		}
	}
	return out
}

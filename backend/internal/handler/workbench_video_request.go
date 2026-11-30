package handler

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

const (
	workbenchVideoMaxRequestBytes = 72 << 20
	workbenchVideoMaxFileBytes    = 20 << 20
	workbenchVideoMaxTotalBytes   = 50 << 20
)

type workbenchVideoInput struct {
	Model           string            `json:"model"`
	Prompt          string            `json:"prompt"`
	Mode            string            `json:"mode,omitempty"`
	Duration        *int              `json:"duration,omitempty"`
	Resolution      string            `json:"resolution,omitempty"`
	AspectRatio     string            `json:"aspect_ratio,omitempty"`
	Image           json.RawMessage   `json:"image,omitempty"`
	ReferenceImages []json.RawMessage `json:"reference_images,omitempty"`
	Video           json.RawMessage   `json:"video,omitempty"`
}

func (h *WorkbenchMediaHandler) videoCapabilities(ctx context.Context, key *service.APIKey, model string) (service.WorkbenchVideoCapabilities, error) {
	platform, upstream := key.Group.Platform, model
	if platform == service.PlatformComposite {
		if h.resolver == nil {
			return service.NativeGrokVideoCapabilities(""), nil
		}
		d, err := h.resolver.Resolve(ctx, key.Group.ID, model, service.CompositeRouteEndpointAny)
		if err != nil {
			return service.WorkbenchVideoCapabilities{}, err
		}
		if !d.Matched {
			return service.NativeGrokVideoCapabilities(""), nil
		}
		platform, upstream = d.TargetPlatform, d.UpstreamModel
	}
	if platform != service.PlatformGrok {
		return service.NativeGrokVideoCapabilities(""), nil
	}
	if h.capabilities != nil {
		return h.capabilities.WorkbenchVideoCapabilities(ctx, key.Group.ID, platform, upstream)
	}
	return service.NativeGrokVideoCapabilities(upstream), nil
}

func (h *WorkbenchMediaHandler) prepareVideo(c *gin.Context, key *service.APIKey) ([]byte, string, bool) {
	input, err := readWorkbenchVideoInput(c)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			response.Error(c, 413, "视频参考请求超过 72 MB 限制")
		} else {
			response.BadRequest(c, err.Error())
		}
		return nil, "", false
	}
	input.Model, input.Prompt = strings.TrimSpace(input.Model), strings.TrimSpace(input.Prompt)
	if input.Model == "" || len(input.Model) > 256 || input.Prompt == "" || len([]rune(input.Prompt)) > 16000 {
		response.BadRequest(c, "请选择模型并填写 16,000 字符以内的视频描述")
		return nil, "", false
	}
	caps, err := h.videoCapabilities(c.Request.Context(), key, input.Model)
	if err != nil {
		response.InternalError(c, "Failed to resolve channel model capabilities")
		return nil, "", false
	}
	if input.Mode == "" {
		if len(input.Video) > 0 {
			input.Mode = "edit"
		} else {
			input.Mode = "generate"
		}
	}
	if input.Mode != "generate" && input.Mode != "edit" {
		response.BadRequest(c, "视频模式须为 generate 或 edit")
		return nil, "", false
	}
	unsupported := func(message string) ([]byte, string, bool) {
		response.ErrorWithDetails(c, 422, message, "WORKBENCH_VIDEO_UNSUPPORTED", nil)
		return nil, "", false
	}
	if !caps.Known {
		return unsupported("当前渠道模型尚未确认支持原生视频接口，请更换模型或渠道")
	}
	payload := map[string]any{"model": input.Model, "prompt": input.Prompt}
	target := "/v1/videos/generations"
	total := 0
	if input.Mode == "edit" {
		if !caps.VideoReference {
			return unsupported(caps.VideoReferenceReason)
		}
		if input.Duration != nil || input.Resolution != "" || input.AspectRatio != "" || len(input.Image) > 0 || len(input.ReferenceImages) > 0 {
			response.BadRequest(c, "视频编辑保留源视频参数；不能设置时长、分辨率、画幅或混用图片参考")
			return nil, "", false
		}
		ref, err := workbenchMediaReference(input.Video, true, &total)
		if err != nil {
			response.BadRequest(c, err.Error())
			return nil, "", false
		}
		payload["video"], target = map[string]string{"url": ref}, "/v1/videos/edits"
	} else {
		if len(input.Video) > 0 {
			response.BadRequest(c, "视频参考需要 edit 模式，不能混入普通视频生成")
			return nil, "", false
		}
		if len(input.Image) > 0 && len(input.ReferenceImages) > 0 {
			response.BadRequest(c, "首帧图片与多图参考请分别提交")
			return nil, "", false
		}
		isRefs := len(input.ReferenceImages) > 0
		if len(input.Image) > 0 && !caps.ImageToVideo {
			return unsupported("当前渠道模型不支持首帧图片生成视频")
		}
		if isRefs && (!caps.ReferenceImages || len(input.ReferenceImages) > caps.MaxReferenceImages) {
			return unsupported(fmt.Sprintf("当前渠道模型最多支持 %d 张参考图片", caps.MaxReferenceImages))
		}
		if len(input.Image) == 0 && !isRefs && !caps.TextToVideo {
			return unsupported("当前渠道模型不支持纯文本生成视频")
		}
		maxDuration, resolutions := caps.MaxDuration, caps.Resolutions
		if isRefs {
			maxDuration, resolutions = caps.MaxReferenceDuration, caps.ReferenceResolutions
		}
		duration := 8
		if input.Duration != nil {
			duration = *input.Duration
		}
		if duration < 1 || duration > maxDuration {
			response.BadRequest(c, fmt.Sprintf("当前模式视频时长须为 1 至 %d 秒", maxDuration))
			return nil, "", false
		}
		resolution := input.Resolution
		if resolution == "" {
			resolution = "480p"
		}
		if !workbenchContains(resolutions, resolution) {
			response.BadRequest(c, "当前渠道模型或参考模式不支持所选分辨率")
			return nil, "", false
		}
		if input.AspectRatio != "" && !workbenchContains([]string{"16:9", "9:16", "1:1", "4:3", "3:4", "3:2", "2:3", "21:9", "5:2"}, input.AspectRatio) {
			response.BadRequest(c, "不支持的视频画幅")
			return nil, "", false
		}
		payload["duration"], payload["resolution"] = duration, resolution
		if input.AspectRatio != "" {
			payload["aspect_ratio"] = input.AspectRatio
		}
		if len(input.Image) > 0 {
			ref, err := workbenchMediaReference(input.Image, false, &total)
			if err != nil {
				response.BadRequest(c, err.Error())
				return nil, "", false
			}
			payload["image"] = map[string]string{"url": ref}
		}
		if isRefs {
			refs := make([]map[string]string, 0, len(input.ReferenceImages))
			for _, raw := range input.ReferenceImages {
				ref, err := workbenchMediaReference(raw, false, &total)
				if err != nil {
					response.BadRequest(c, err.Error())
					return nil, "", false
				}
				refs = append(refs, map[string]string{"url": ref})
			}
			payload["reference_images"] = refs
		}
	}
	body, err := json.Marshal(payload)
	if err != nil {
		response.InternalError(c, "Failed to encode video request")
		return nil, "", false
	}
	return body, target, true
}

func readWorkbenchVideoInput(c *gin.Context) (workbenchVideoInput, error) {
	var input workbenchVideoInput
	body := http.MaxBytesReader(c.Writer, c.Request.Body, workbenchVideoMaxRequestBytes)
	mediaType, params, _ := mime.ParseMediaType(c.GetHeader("Content-Type"))
	if mediaType != "multipart/form-data" {
		if mediaType != "application/json" && mediaType != "" {
			return input, errors.New("视频请求须使用 JSON 或 multipart/form-data")
		}
		decoder := json.NewDecoder(body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&input); err != nil {
			return input, fmt.Errorf("无效的视频参数: %w", err)
		}
		var extra any
		if err := decoder.Decode(&extra); err != io.EOF {
			if err == nil {
				err = errors.New("multiple JSON values")
			}
			return input, fmt.Errorf("无效的视频请求: %w", err)
		}
		return input, nil
	}
	reader := multipart.NewReader(body, params["boundary"])
	seen := map[string]bool{}
	for count := 0; ; count++ {
		part, err := reader.NextPart()
		if err == io.EOF {
			return input, nil
		}
		if err != nil {
			return input, fmt.Errorf("无效的参考文件请求: %w", err)
		}
		if count >= 20 {
			_ = part.Close()
			return input, errors.New("参考文件字段过多")
		}
		name := part.FormName()
		limit := int64(64 << 10)
		if part.FileName() != "" {
			limit = workbenchVideoMaxFileBytes
		}
		data, err := io.ReadAll(io.LimitReader(part, limit+1))
		_ = part.Close()
		if err != nil {
			return input, err
		}
		if int64(len(data)) > limit {
			return input, errors.New("单个参考文件最大 20 MB，文本字段最大 64 KB")
		}
		if name != "reference_images" && seen[name] {
			return input, errors.New("视频请求含重复字段")
		}
		seen[name] = true
		if part.FileName() != "" {
			if name != "image" && name != "reference_images" && name != "video" {
				return input, errors.New("不支持的参考文件字段")
			}
			mimeType, _, _ := mime.ParseMediaType(part.Header.Get("Content-Type"))
			if name == "video" {
				mimeType = "video/mp4"
			} else if mimeType == "" || mimeType == "application/octet-stream" {
				mimeType = http.DetectContentType(data)
			}
			value, _ := json.Marshal("data:" + mimeType + ";base64," + base64.StdEncoding.EncodeToString(data))
			switch name {
			case "image":
				input.Image = value
			case "reference_images":
				input.ReferenceImages = append(input.ReferenceImages, value)
			case "video":
				input.Video = value
			}
			continue
		}
		value := strings.TrimSpace(string(data))
		switch name {
		case "model":
			input.Model = value
		case "prompt":
			input.Prompt = value
		case "mode":
			input.Mode = value
		case "duration":
			n, err := strconv.Atoi(value)
			if err != nil {
				return input, errors.New("视频时长须为整数")
			}
			input.Duration = &n
		case "resolution":
			input.Resolution = value
		case "aspect_ratio":
			input.AspectRatio = value
		case "image", "video", "reference_images":
			encoded, _ := json.Marshal(value)
			switch name {
			case "image":
				input.Image = encoded
			case "video":
				input.Video = encoded
			case "reference_images":
				input.ReferenceImages = append(input.ReferenceImages, encoded)
			}
		default:
			return input, errors.New("不支持的视频参数字段")
		}
	}
}

// References are passed to the trusted upstream as URL/data URI. This server
// never downloads a submitted URL, follows its redirects, or attaches secrets.
func workbenchMediaReference(raw json.RawMessage, video bool, total *int) (string, error) {
	var ref string
	if len(raw) == 0 {
		return "", errors.New("缺少参考媒体")
	}
	if json.Unmarshal(raw, &ref) != nil {
		var object struct {
			URL string `json:"url"`
		}
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&object); err != nil {
			return "", errors.New("参考媒体格式须为 URL 或 {url}")
		}
		ref = object.URL
	}
	ref = strings.TrimSpace(ref)
	if strings.HasPrefix(ref, "data:") {
		comma := strings.IndexByte(ref, ',')
		if comma < 0 {
			return "", errors.New("无效的参考媒体 data URI")
		}
		header := ref[5:comma]
		if !strings.HasSuffix(header, ";base64") {
			return "", errors.New("参考媒体须使用 base64 data URI")
		}
		mimeType := strings.TrimSuffix(header, ";base64")
		if (video && mimeType != "video/mp4") || (!video && !workbenchContains([]string{"image/png", "image/jpeg", "image/webp"}, mimeType)) {
			return "", errors.New("图片仅支持 PNG/JPEG/WebP，视频仅支持 MP4")
		}
		if base64.StdEncoding.DecodedLen(len(ref)-comma-1) > workbenchVideoMaxFileBytes+2 {
			return "", errors.New("单个参考媒体最大 20 MB")
		}
		data, err := base64.StdEncoding.DecodeString(ref[comma+1:])
		if len(data) > workbenchVideoMaxFileBytes {
			return "", errors.New("单个参考媒体最大 20 MB")
		}
		if err != nil || len(data) == 0 {
			return "", errors.New("无效或过大的参考媒体")
		}
		*total += len(data)
		if *total > workbenchVideoMaxTotalBytes {
			return "", errors.New("参考媒体总大小最大 50 MB")
		}
		if video {
			duration, err := workbenchMP4Duration(data)
			if err != nil || duration <= 0 || duration > 8.7 {
				return "", errors.New("参考视频须为包含有效时长的 MP4，最长 8.7 秒")
			}
		} else if http.DetectContentType(data) != mimeType {
			return "", errors.New("参考图片内容与文件类型不符")
		}
		return ref, nil
	}
	if len(ref) > 4096 {
		return "", errors.New("参考媒体 URL 过长")
	}
	parsed, err := url.Parse(ref)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil || parsed.Fragment != "" || (parsed.Port() != "" && parsed.Port() != "443") {
		return "", errors.New("参考媒体须使用公开 HTTPS URL 或上传文件")
	}
	host := strings.ToLower(strings.TrimSuffix(parsed.Hostname(), "."))
	if host == "localhost" || !strings.Contains(host, ".") || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return "", errors.New("参考媒体 URL 不能指向本地或内部地址")
	}
	if ip := net.ParseIP(host); ip != nil && (!ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast()) {
		return "", errors.New("参考媒体 URL 不能指向本地或内部地址")
	}
	return parsed.String(), nil
}

func workbenchContains(values []string, value string) bool {
	for _, item := range values {
		if item == value {
			return true
		}
	}
	return false
}

// Read only ISO-BMFF container metadata; media bytes are never executed. A
// bounded box walk avoids scanning arbitrary payload bytes for fake headers.
func workbenchMP4Duration(data []byte) (float64, error) {
	if len(data) < 12 || string(data[4:8]) != "ftyp" {
		return 0, errors.New("missing MP4 ftyp")
	}
	var walk func([]byte, bool) (float64, error)
	walk = func(boxes []byte, inMoov bool) (float64, error) {
		for len(boxes) >= 8 {
			size, header := uint64(binary.BigEndian.Uint32(boxes[:4])), uint64(8)
			kind := string(boxes[4:8])
			if size == 1 {
				if len(boxes) < 16 {
					return 0, io.ErrUnexpectedEOF
				}
				size, header = binary.BigEndian.Uint64(boxes[8:16]), 16
			}
			if size == 0 {
				size = uint64(len(boxes))
			}
			if size < header || size > uint64(len(boxes)) {
				return 0, errors.New("invalid MP4 box")
			}
			content := boxes[header:size]
			if kind == "moov" && !inMoov {
				return walk(content, true)
			}
			if kind == "mvhd" && inMoov {
				if len(content) < 20 {
					return 0, io.ErrUnexpectedEOF
				}
				var timescale uint32
				var duration uint64
				switch content[0] {
				case 0:
					timescale, duration = binary.BigEndian.Uint32(content[12:16]), uint64(binary.BigEndian.Uint32(content[16:20]))
				case 1:
					if len(content) < 32 {
						return 0, io.ErrUnexpectedEOF
					}
					timescale, duration = binary.BigEndian.Uint32(content[20:24]), binary.BigEndian.Uint64(content[24:32])
				default:
					return 0, errors.New("unsupported MP4 mvhd")
				}
				if timescale == 0 || duration == math.MaxUint64 || duration == math.MaxUint32 {
					return 0, errors.New("unknown MP4 duration")
				}
				return float64(duration) / float64(timescale), nil
			}
			boxes = boxes[size:]
		}
		return 0, errors.New("missing MP4 duration")
	}
	return walk(data, false)
}

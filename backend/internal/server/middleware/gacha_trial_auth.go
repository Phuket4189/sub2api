package middleware

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// prepareGachaTrialAuth runs before all ordinary balance/subscription shortcuts.
// Unknown endpoints fail closed; async jobs and websocket sessions need their own
// budget/deadline protocol and cannot borrow a text trial credential.
func prepareGachaTrialAuth(c *gin.Context, keys *service.APIKeyService, key *service.APIKey, cfg *config.Config, google bool) (func(), bool) {
	fail := func(status int, message string) (func(), bool) {
		if google {
			abortWithGoogleError(c, status, message)
		} else {
			AbortWithError(c, status, "TRIAL_KEY_RESTRICTED", message)
		}
		return nil, false
	}
	if keys == nil || keys.GachaService().Retired() {
		return fail(http.StatusForbidden, "扭蛋机体验密钥已随奖励功能下架")
	}
	if cfg == nil || cfg.RunMode == config.RunModeSimple || keys.GachaService() == nil {
		return fail(403, "体验 Key 在当前运行模式不可用")
	}
	if c.Request.Method == http.MethodGet {
		path := strings.TrimRight(c.Request.URL.Path, "/")
		if strings.HasSuffix(path, "/models") {
			list := make([]gin.H, 0, len(key.Trial.TrialConfig.Models))
			for _, model := range key.Trial.TrialConfig.Models {
				if google {
					list = append(list, gin.H{"name": "models/" + model, "displayName": model, "supportedGenerationMethods": []string{"generateContent", "streamGenerateContent"}})
				} else {
					list = append(list, gin.H{"id": model, "object": "model", "owned_by": "trial"})
				}
			}
			if google {
				c.JSON(200, gin.H{"models": list})
			} else {
				c.JSON(200, gin.H{"object": "list", "data": list})
			}
			c.Abort()
			return nil, false
		}
		return fail(403, "体验 Key 不支持此接口")
	}
	if c.Request.Method != http.MethodPost || strings.EqualFold(c.GetHeader("Upgrade"), "websocket") {
		return fail(403, "体验 Key 仅支持 HTTP 文字对话接口")
	}
	body, err := httputil.ReadRequestBodyWithPreallocLimit(c.Request, 2<<20)
	if err != nil {
		return fail(400, "体验请求内容无效或超过 2 MB")
	}
	prepared, model, err := service.PrepareGachaTrialTextRequest(c.Request.URL.Path, body)
	if err != nil {
		return fail(400, err.Error())
	}
	// Both original model and group policy are checked before consuming the timer.
	allowed := false
	for _, candidate := range key.Trial.TrialConfig.Models {
		if model == candidate {
			allowed = true
			break
		}
	}
	if !allowed {
		return fail(403, "该模型不在此体验道具的允许范围内")
	}
	if key.Group == nil || (key.Group.ModelAllowlistEnabled() && !key.Group.ModelAllowlist.Allows(model)) || service.FirstUserGroupDeniedModel(key.DeniedModelsInGroup(), []string{model}) != "" {
		return fail(403, "该模型当前不可用")
	}
	admission, err := keys.GachaService().AdmitTrial(c.Request.Context(), key.ID, model)
	if err != nil {
		return fail(429, err.Error())
	}
	key.Trial = admission.Item
	key.TrialLeaseID = admission.LeaseID
	key.ExpiresAt = admission.Item.ExpiresAt
	ctx, cancel := context.WithCancel(c.Request.Context())
	trialRequest := service.NewGachaTrialRequest(keys.GachaService(), key.ID, admission.LeaseID)
	ctx = service.WithGachaTrialRequest(ctx, trialRequest)
	c.Request = c.Request.WithContext(ctx)
	c.Request.Body = httputil.NewPrereadBody(prepared)
	c.Request.ContentLength = int64(len(prepared))
	c.Request.Header.Del("Content-Encoding")
	done := make(chan struct{})
	go watchTrialDeadline(ctx, keys.GachaService(), key.ID, admission.LeaseID, admission.Item.ExpiresAt, trialRequest.StartedSignal(), cancel, done)
	return func() { cancel(); <-done; admission.Release() }, true
}

func watchTrialDeadline(ctx context.Context, s *service.GachaService, keyID int64, lease string, expires *time.Time, started <-chan struct{}, cancel context.CancelFunc, done chan<- struct{}) {
	defer close(done)
	if expires == nil {
		waiting := time.NewTicker(20 * time.Second)
	waitForStart:
		for {
			select {
			case <-ctx.Done():
				waiting.Stop()
				return
			case <-started:
				break waitForStart
			case <-waiting.C:
				check, stop := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
				err := s.TouchTrialLease(check, lease)
				stop()
				if err != nil {
					waiting.Stop()
					cancel()
					return
				}
			}
		}
		waiting.Stop()
		check, stop := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		item, err := s.TrialItem(check, keyID)
		stop()
		if err != nil || item == nil || item.ExpiresAt == nil {
			cancel()
			return
		}
		expires = item.ExpiresAt
	}
	deadline := *expires
	for {
		wait := time.Until(deadline)
		if wait > 20*time.Second {
			wait = 20 * time.Second
		}
		if wait < 0 {
			wait = 0
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		// At the deadline this fresh read also observes any atomic extension.
		check, stop := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		item, err := s.TrialItem(check, keyID)
		if err == nil {
			err = s.TouchTrialLease(check, lease)
		}
		stop()
		if err != nil || item == nil || item.Status != "active" || item.ExpiresAt == nil || !item.ExpiresAt.After(time.Now()) {
			cancel()
			return
		}
		deadline = *item.ExpiresAt
	}
}

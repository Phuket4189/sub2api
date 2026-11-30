package service

import (
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/requestmodel"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"io"
	"net/http"
	"strings"
)

// ValidateOperatingUpstreamHTTP is the last check before a real HTTP send.
// It examines the serialized request, after account aliases and native protocol
// rewrites. Read-only polling is permitted; generation with an unreadable or
// model-less payload fails closed when per-model restrictions are active.
func ValidateOperatingUpstreamHTTP(req *http.Request) error {
	if req == nil {
		return nil
	}
	r, ok := operatingRequestFromContext(req.Context())
	if !ok {
		return nil
	}
	p := r.policy
	var err error
	if p == nil {
		p, err = r.settings.GetOperatingPolicy(req.Context())
		if err != nil {
			return err
		}
	}
	region, err := operatingContextRegion(req.Context(), r, p)
	if err != nil {
		return err
	}
	a := p.GroupAccess(region, r.group)
	if err = OperatingPolicyError(p, a); err != nil {
		return err
	}
	if p.Mode == "all_models" && !a.ModelRestrictions {
		return nil
	}
	if req.Method == http.MethodGet || req.Method == http.MethodHead || req.Method == http.MethodDelete {
		return nil
	}
	models := []string{}
	path := req.URL.Path
	for _, marker := range []string{"/models/", "/model/"} {
		if at := strings.Index(path, marker); at >= 0 {
			model := strings.SplitN(path[at+len(marker):], "/", 2)[0]
			for _, action := range []string{":generateContent", ":streamGenerateContent", ":predict", ":countTokens"} {
				model = strings.TrimSuffix(model, action)
			}
			if model != "" {
				models = append(models, model)
			}
		}
	}
	if req.Body != nil {
		var body io.ReadCloser
		if req.GetBody != nil {
			body, err = req.GetBody()
		} else {
			body = req.Body
		}
		if err != nil {
			return operatingRoutingDenied()
		}
		raw, readErr := io.ReadAll(io.LimitReader(body, (100<<20)+1))
		_ = body.Close()
		if req.GetBody == nil {
			requestmodel.ResetRequestBody(req, raw)
		}
		if readErr != nil || len(raw) > 100<<20 {
			return operatingRoutingDenied()
		}
		if (p.RestrictsOperatingClasses(region) || a.ModelRestrictions) && OperatingHostedGenerationTools(raw) {
			return operatingRoutingDenied()
		}
		models = append(models, requestmodel.FromBodyCandidates("", req.Header.Get("Content-Type"), raw)...)
		models = append(models, requestmodel.FromBodyCandidates("/v1/live", req.Header.Get("Content-Type"), raw)...)
		if request := gjson.GetBytes(raw, "request"); request.IsObject() {
			models = append(models, requestmodel.FromBodyCandidates("", "application/json", []byte(request.Raw))...)
			models = append(models, requestmodel.FromBodyCandidates("/v1/live", "application/json", []byte(request.Raw))...)
		}
	}
	if len(models) == 0 {
		return operatingRoutingDenied()
	}
	for _, model := range models {
		if err = OperatingPolicyError(p, p.ModelAccess(region, r.group, model)); err != nil {
			return err
		}
	}
	return nil
}

// Local operating denials must not be reported as supplier/network failures.
func handleOperatingPolicyTransportError(c *gin.Context, err error) bool {
	reason := infraerrors.Reason(err)
	if !strings.HasPrefix(reason, "OPERATING_") {
		return false
	}
	MarkOpsClientBusinessLimited(c, OpsClientBusinessLimitedReasonLocalPolicyDenied)
	if c != nil && !c.Writer.Written() {
		c.JSON(infraerrors.Code(err), gin.H{"error": gin.H{"type": reason, "code": reason, "message": infraerrors.Message(err)}})
		MarkResponseCommitted(c)
	}
	return true
}

// Function tools are executed by the caller and remain supported. Hosted
// image/video generation can select a second, implicit model, so restricted
// scopes use native generation endpoints with an explicitly classified model.
func OperatingHostedGenerationTools(body []byte) bool {
	if !gjson.ValidBytes(body) {
		return false
	}
	var visit func(gjson.Result, int, bool) bool
	visit = func(v gjson.Result, depth int, inTools bool) bool {
		if depth > 128 {
			return true
		}
		blocked := false
		if !v.IsObject() && !v.IsArray() {
			return false
		}
		v.ForEach(func(k, value gjson.Result) bool {
			key := strings.ToLower(k.String())
			if inTools && key == "type" && value.Type == gjson.String {
				kind := strings.ToLower(value.String())
				if (strings.Contains(kind, "image") || strings.Contains(kind, "video")) && strings.Contains(kind, "generat") {
					blocked = true
					return false
				}
			}
			childTools := inTools || key == "tools" || key == "additional_tools" || key == "tool"
			if visit(value, depth+1, childTools) {
				blocked = true
				return false
			}
			return true
		})
		return blocked
	}
	return visit(gjson.ParseBytes(body), 0, false)
}

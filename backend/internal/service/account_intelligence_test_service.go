package service

import (
	"context"
	"errors"
	"regexp"
	"time"

	"github.com/gin-gonic/gin"
)

var textChallengeModelID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:/@-]{0,199}$`)

// Validate the same text-only account scope as the retained diagnostic panel.
// Real prompts go through the current provider adapters and admission controls.
func (s *AccountTestService) validateTextChallenge(ctx context.Context, id int64, model string) error {
	if !textChallengeModelID.MatchString(model) {
		return errors.New("select a supported text model")
	}
	account, err := s.accountRepo.GetByID(ctx, id)
	if err != nil || account == nil || account.IsShadow() || account.IsSyntheticUITest() || account.IsCredentialShadow() || account.IsOpenAIAgentIdentity() {
		return errors.New("account unavailable")
	}
	if !((account.IsOpenAI() && (account.Type == AccountTypeAPIKey || account.IsOpenAIOAuth())) || (account.Platform == PlatformAnthropic && account.Type == AccountTypeAPIKey)) {
		return errors.New("text probes require an OpenAI API key/OAuth or Anthropic API key account")
	}
	return validateIntelligentTextModel(account.GetMappedModel(model))
}

func (s *AccountTestService) runAccountTextChallenge(c *gin.Context, accountID int64, modelID, prompt, _ string) error {
	if err := s.validateTextChallenge(c.Request.Context(), accountID, modelID); err != nil {
		return s.sendErrorAndEnd(c, err.Error())
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 180*time.Second)
	defer cancel()
	c.Request = c.Request.WithContext(ctx)
	// This explicit prompt path supports both Responses and Anthropic, unlike
	// ordinary connection probes, whose payload is deliberately fixed.
	return s.TestPelicanAccountConnection(c, accountID, modelID, prompt, "")
}

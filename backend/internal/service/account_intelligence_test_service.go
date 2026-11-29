package service

import (
	"context"
	"errors"
	"regexp"
	"time"

	"github.com/gin-gonic/gin"
)

const (
	AccountTestModeIntelligence = "intelligence_test"
	maxTextChallengeStreamBytes = 2 << 20
	candyChallengePrompt        = `袋子里装着苹果、桃子、西瓜三种口味的糖。每颗糖是圆形或五角星形。你可以凭手感选择形状，但不知道口味。数量如下：
形状 | 苹果 | 桃子 | 西瓜
圆形 | 7 | 9 | 8
五角星形 | 7 | 6 | 4
你须预先决定要摸出多少颗糖。要保证同时拿到不同形状的苹果糖和桃子糖（圆形苹果配五角星桃子，或圆形桃子配五角星苹果），最少需要摸多少颗？只输出最终整数。`
	pelicanChallengePrompt = `请创作一个展示鹈鹕骑自行车的二维 SVG 动画。交付一个独立的 HTML 文档，使用内联 SVG 以及 CSS 或 SVG 动画，无需脚本或外部资源。请直接输出完整 HTML，不使用 Markdown 代码块或解释。`
)

var textChallengeModelID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:/@-]{0,199}$`)

func (s *AccountTestService) ValidateCandyAccount(ctx context.Context, id int64, model string) error {
	if !textChallengeModelID.MatchString(model) {
		return errors.New("select a text model")
	}
	account, err := s.accountRepo.GetByID(ctx, id)
	if err != nil || account == nil || account.IsShadow() || account.IsSyntheticUITest() || account.IsCredentialShadow() || account.IsOpenAIAgentIdentity() {
		return errors.New("account unavailable")
	}
	if account.IsOpenAI() && (account.Type == AccountTypeOAuth || account.Type == AccountTypeAPIKey) && !isOpenAIImageModel(account.GetMappedModel(model)) {
		return nil
	}
	if account.Platform == PlatformAnthropic && account.Type == AccountTypeAPIKey {
		return nil
	}
	return errors.New("select a supported text account and model")
}

func (s *AccountTestService) TestIntelligence(c *gin.Context, accountID int64, modelID, challenge string) error {
	setSSEHeaders(c)
	initAccountTestLogger(c, accountID, modelID, AccountTestModeIntelligence)
	var prompt string
	switch challenge {
	case "candy":
		prompt = candyChallengePrompt
	case "pelican":
		prompt = pelicanChallengePrompt
	default:
		return s.sendErrorAndEnd(c, "Select a supported intelligence test")
	}
	return s.runAccountTextChallenge(c, accountID, modelID, prompt, AccountTestModeIntelligence)
}

// Send one fixed challenge through the selected account, without connection-test recovery.
func (s *AccountTestService) runAccountTextChallenge(c *gin.Context, accountID int64, modelID, prompt, mode string) error {
	if !textChallengeModelID.MatchString(modelID) {
		return s.sendErrorAndEnd(c, "Select a text model for this account")
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 3*time.Minute)
	defer cancel()
	c.Request = c.Request.WithContext(ctx)
	account, err := s.accountRepo.GetByID(ctx, accountID)
	if err != nil || account == nil {
		return s.sendErrorAndEnd(c, "Account not found")
	}
	bindAccountTestPlatform(c, account)
	if account.IsSyntheticUITest() || account.IsCredentialShadow() || account.IsOpenAIAgentIdentity() {
		return s.sendErrorAndEnd(c, "This account cannot run a text challenge")
	}
	if account.IsOpenAI() && (account.Type == AccountTypeAPIKey || account.Type == AccountTypeOAuth) {
		if isOpenAIImageModel(account.GetMappedModel(modelID)) {
			return s.sendErrorAndEnd(c, "Select a text model for this account")
		}
		return s.testOpenAIAccountConnection(c, account, modelID, prompt, mode)
	}
	if account.Platform == PlatformAnthropic && account.Type == AccountTypeAPIKey {
		return s.testClaudeTextConnection(c, account, modelID, prompt)
	}
	return s.sendErrorAndEnd(c, "Text challenges support OpenAI API key or OAuth accounts and Anthropic API key accounts")
}

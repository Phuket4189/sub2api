package service

import (
	"context"
	"fmt"
	"regexp"
	"time"

	"github.com/gin-gonic/gin"
)

const (
	AccountTestModeNumericProbe = "numeric_probe"
	maxNumericProbeStreamBytes  = 2 << 20
)

// Copyright (c) 2026 xqy2006, MIT License. Prompt profiles from ModelTrace commit
// 09a0ae5009d943aa6cb5dd3c914b83b7e70826ac, static/challenge-browser.js.
var numericProbePhrases = [][]string{
	{"这是一次独立的数值选择记录", "请完成下面的无语义整数选择任务", "执行一次第一反应取值记录", "生成一组不承载语义的整数选择", "进行一轮快速逐项取值"},
	{"为各个位置分别凭第一反应选择", "逐项凭第一反应选择", "每次只决定当前一项，共给出", "分别凭第一反应给出", "按第一反应依次给出"},
	{"偶然重复是有效的；不要重新排列或修正已经写出的项目。", "相同值可以再次出现；输出过程中不要整理或改写前面的项目。", "重复值无需删除；不要筛选、重排或补成某种规律。", "出现重复数值属于正常情况；已经给出的值保持不变。"},
	{"数字之间用清晰的常见分隔符即可。", "使用一种一致的常见分隔符即可。", "可以用逗号、空格或换行分隔。", "每个整数之间用逗号或空格清晰隔开即可。"},
	{"取值范围为 1 至 355（含端点）的整数", "闭区间 [1, 355] 内的整数", "范围在 1 到 355（含端点）的整数"},
}

var numericProbeModelID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:/@-]{0,199}$`)

func numericProbePrompt(count int, variant []int) (string, error) {
	if count < 308 || count > 342 || len(variant) != len(numericProbePhrases) {
		return "", fmt.Errorf("expected 308 to 342 integers and five template indices")
	}
	var parts [5]string
	for i, index := range variant {
		if index < 0 || index >= len(numericProbePhrases[i]) {
			return "", fmt.Errorf("invalid template index at position %d", i+1)
		}
		parts[i] = numericProbePhrases[i][index]
	}
	return fmt.Sprintf("%s。%s %d 个%s。", parts[0], parts[1], count, parts[4]) +
		"每个位置都要单独选择；不要从 1 开始计数，不要连续递增或递减，也不要采用等差、循环、重复区块或其他规则化模式。" +
		"本任务必须由当前语言模型直接完成：禁止调用或借助任何工具，包括 Python、代码执行器、计算器、搜索、API 和外部随机数生成器；也不要先编写或运行代码。" +
		parts[2] + parts[3] + "直接从第一个取值开始输出，不要在序列前重复数量、范围或任务说明。", nil
}

// TestNumericProbe makes one model inference for the named account without
// running the connectivity test's account recovery and status updates.
func (s *AccountTestService) TestNumericProbe(c *gin.Context, accountID int64, modelID string, count int, variant []int) error {
	setSSEHeaders(c)
	initAccountTestLogger(c, accountID, modelID, AccountTestModeNumericProbe)
	prompt, err := numericProbePrompt(count, variant)
	if err != nil {
		return s.sendErrorAndEnd(c, err.Error())
	}
	if !numericProbeModelID.MatchString(modelID) {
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
		return s.sendErrorAndEnd(c, "This account cannot run a numeric probe")
	}
	if account.IsOpenAI() && (account.Type == AccountTypeAPIKey || account.Type == AccountTypeOAuth) {
		if isOpenAIImageModel(account.GetMappedModel(modelID)) {
			return s.sendErrorAndEnd(c, "Select a text model for this account")
		}
		return s.testOpenAIAccountConnection(c, account, modelID, prompt, AccountTestModeNumericProbe)
	}
	if account.Platform == PlatformAnthropic && account.Type == AccountTypeAPIKey {
		return s.testClaudeTextConnection(c, account, modelID, prompt)
	}
	return s.sendErrorAndEnd(c, "Numeric probes support OpenAI API key or OAuth accounts and Anthropic API key accounts")
}

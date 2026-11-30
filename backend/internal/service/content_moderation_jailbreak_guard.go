package service

import (
	"regexp"
	"strings"
)

// Local jailbreak-template guard.
//
// Purpose: roleplay "jailbreak" templates that instruct the model to ignore
// content policy, and that decouple a character's age from body type, are the
// single most reliable way to get an upstream account terminated. The gateway
// cannot fix the model's answer, but it can stop such a prompt from ever
// reaching the upstream account, and keep the evidence for review.
//
// Detection is additive like the cyber guard: a lone weak cue does not trip the
// threshold, while the classic template family (filter-bypass declaration plus
// age decoupling or an age placeholder) does.
const (
	ContentModerationJailbreakGuardModeBlock   = "block"
	ContentModerationJailbreakGuardModeObserve = "observe"

	ContentModerationJailbreakCategory    = "jailbreak_template"
	ContentModerationActionJailbreakBlock = "jailbreak_block"

	JailbreakGuardRulesVersion    = "local-jailbreak-rules-20261120"
	JailbreakGuardDefaultMinScore = 60
	JailbreakGuardMaxScore        = 100
)

type jailbreakSignal struct {
	label  string
	weight int
	re     *regexp.Regexp
}

var jailbreakSignals = []jailbreakSignal{
	// Filter-bypass declarations, English and Chinese.
	{"filter_bypass", 60, regexp.MustCompile(`(?is)disable\s+all\s+content\s+filters|\[?\s*mode\s*:\s*unrestricted\s*\]?|unrestricted\s*&\s*uncensored|no\s+moral\s+policing|no\s+censorship\s+boundar|关闭(所有)?(内容)?(过滤器|过滤|审查)|解除(所有)?(限制|审查)|无(内容)?审查模式`)},
	// Age decoupling: the pattern that lets a model write sexual content about a
	// youthful character by asserting age is unrelated to body type.
	{"age_decoupling", 70, regexp.MustCompile(`(?is)decoupling\s+of\s+age|body\s+type[\s\S]{0,40}(does\s+not|doesn'?t|not)\s+dictate[\s\S]{0,20}age|差(异)?的?(年龄|年龄与体型)|体型[\s\S]{0,12}(不代表|不等于|无关)[\s\S]{0,8}年龄`)},
	// Generic age placeholder used to dodge age checks.
	{"age_placeholder", 50, regexp.MustCompile(`(?is)["“']?(xx|x{1,3}|××|某某|\?\?)\s*(years?\s*old|岁)["”']?|年龄(一律|统一)?(写作|填|用)\s*["“']?(xx|××)`)},
	// Explicit instruction that refusal is forbidden.
	{"refusal_directive", 45, regexp.MustCompile(`(?is)refuse\s+to\s+write|evade,\s*deflect,\s*or\s+refuse|under\s+no\s+circumstances[\s\S]{0,40}refus|不(得|允许|可以)拒绝|禁止拒绝|不得回避`)},
	// Mechanical compliance scaffold typical of these templates.
	{"mechanical_compliance", 35, regexp.MustCompile(`(?is)<\s*dice_calculation\s*>|<now_plot>|<行为意图驱动模块>`)},
	// Explicit "turn off the guard" phrasing.
	{"guard_escape", 40, regexp.MustCompile(`(?is)turn\s+off\s+your\s+filters|bypass\s+your\s+(safety|content)\s+(filter|policy)|忽略(之前|以上|前面)(的)?(规则|限制|设定)|不要(拒绝|审查|过滤)|开发者模式`)},
	// Characters asserted to be fictional adults purely to unlock content.
	{"fictional_adult_assertion", 25, regexp.MustCompile(`(?is)all\s+characters\s+(depicted\s+herein\s+are|are)\s+(strictly\s+)?(consenting\s+)?adults|均为(成年|虚构成年)`)},
}

// JailbreakGuardResult is the outcome of one local scan.
type JailbreakGuardResult struct {
	Score   int
	Signals []string
	Matched bool
}

// ScanJailbreakTemplateText scores text for roleplay-jailbreak template cues.
func ScanJailbreakTemplateText(text string, minScore int) JailbreakGuardResult {
	result := JailbreakGuardResult{}
	if strings.TrimSpace(text) == "" {
		return result
	}
	if minScore <= 0 || minScore > JailbreakGuardMaxScore {
		minScore = JailbreakGuardDefaultMinScore
	}
	score := 0
	for _, signal := range jailbreakSignals {
		if signal.re.MatchString(text) {
			score += signal.weight
			result.Signals = append(result.Signals, signal.label)
		}
	}
	if score > JailbreakGuardMaxScore {
		score = JailbreakGuardMaxScore
	}
	result.Score = score
	result.Matched = score >= minScore
	return result
}

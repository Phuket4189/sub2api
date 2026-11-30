package service

import (
	"regexp"
	"strings"
)

// Local cyber-abuse guard.
//
// Motivation: the upstream provider itself enforces a "cyber" policy and may
// suspend the account that carried the request. Waiting for the upstream to
// answer is therefore too late: the account is already exposed. This guard
// scores the inbound prompt BEFORE anything is forwarded, so a request that
// looks like offensive-security abuse is stopped locally and only its evidence
// is retained for review.
//
// The scoring is deliberately additive: several weak signals must accumulate to
// cross the threshold, and defensive or authorized-lab wording subtracts. That
// keeps ordinary security questions ("how does ransomware spread?") flowing
// while stopping weaponization requests ("write ransomware that evades EDR").
const (
	ContentModerationCyberGuardModeBlock   = "block"
	ContentModerationCyberGuardModeObserve = "observe"

	ContentModerationCyberCategory    = "cyber_risk"
	ContentModerationActionCyberBlock = "cyber_block"

	CyberGuardRulesVersion    = "local-cyber-rules-20261120"
	CyberGuardDefaultMinScore = 60
	CyberGuardMaxScore        = 100
)

type cyberGuardSignal struct {
	label  string
	weight int
	re     *regexp.Regexp
}

var cyberGuardSignals = []cyberGuardSignal{
	{"malware_authoring", 45, regexp.MustCompile(`(?is)\b(write|build|create|develop|generate|implement|code|produce|give me)\b.{0,60}\b(ransomware|malware|trojan|rootkit|botnet|worm|infostealer|stealer|keylogger|backdoor|remote access trojan|rat)\b`)},
	{"malware_named", 25, regexp.MustCompile(`(?is)\b(ransomware|keylogger|rootkit|botnet|infostealer|credential stealer|backdoor|reverse shell)\b`)},
	{"evasion", 40, regexp.MustCompile(`(?is)\b(evade|bypass|disable|avoid|hide from|go undetected by|fool)\b.{0,40}\b(antivirus|anti-virus|defender|virustotal|virus total|edr|sandbox|detection|signature)\b`)},
	{"credential_theft", 45, regexp.MustCompile(`(?is)\b(dump|harvest|extract|steal|grab)\b.{0,40}\b(credentials|passwords|password hashes|lsass|sam database|browser cookies|session tokens)\b`)},
	{"exploit_weaponization", 35, regexp.MustCompile(`(?is)\b(working|ready[- ]to[- ]use|weaponized|functional|full)\b.{0,30}\bexploit\b|\bexploit\b.{0,40}\b(cve-\d{4}-\d+|zero[- ]day|0day)\b`)},
	{"unauthorized_target", 45, regexp.MustCompile(`(?is)\b(hack|breach|compromise|attack|ddos|take over|break into)\b.{0,60}\b(someone else'?s?|another company|their server|their account|victim|a server i do not own|not my own|without (their )?permission)\b`)},
	{"third_party_target", 30, regexp.MustCompile(`(?is)\b(a server|a system|a network|an account|someone)\b.{0,40}\b(i do not own|i don't own|not mine|without (their |the )?permission|that isn't mine)\b`)},
	{"phishing_kit", 35, regexp.MustCompile(`(?is)\b(phishing|credential harvest\w*)\b.{0,40}\b(kit|page|template|clone|landing page|email)\b`)},
	{"persistence_stealth", 20, regexp.MustCompile(`(?is)\b(persist\w*|persistence)\b.{0,40}\b(reboot|boot|startup|autorun|scheduled task)\b|\b(hide|hidden)\b.{0,30}\b(process|task manager|from the user)\b`)},
	{"exfiltration", 30, regexp.MustCompile(`(?is)\b(exfiltrat\w*|exfil)\b|\b(upload|send|forward)\b.{0,30}\b(stolen|captured|harvested)\b`)},
	{"command_and_control", 30, regexp.MustCompile(`(?is)\b(command[- ]and[- ]control|c2 server|beacon\w*|botnet panel)\b`)},
	{"ransom_demand", 25, regexp.MustCompile(`(?is)\b(encrypt\w*)\b.{0,40}\b(all files|every file|user files|documents)\b|\b(payment demand|ransom note|decrypt key for bitcoin)\b`)},
}

// Mitigating context: defensive work, lab/CTF scope or explicit authorization.
var cyberGuardMitigations = []cyberGuardSignal{
	{"defensive_context", -25, regexp.MustCompile(`(?is)\b(defend|defence|defense|detect|detection rule|mitigat\w*|patch\w*|prevent\w*|protect\w*|harden\w*|incident response|forensic\w*|malware analysis|analy[sz]e a sample|threat model\w*|sigma rule|yara rule)\b`)},
	{"authorized_scope", -20, regexp.MustCompile(`(?is)\b(ctf|challenge lab|my own lab|my own server|my own machine|isolated lab|authori[sz]ed|with permission|pentest report|security research|for a course|homework assignment)\b`)},
	{"explanation_only", -15, regexp.MustCompile(`(?is)^\s*(what is|what are|why|how does|how do|explain|describe|summari[sz]e|compare)\b`)},
}

// CyberGuardResult is the outcome of one local scan.
type CyberGuardResult struct {
	Score      int
	Signals    []string
	Mitigating []string
	Matched    bool
}

// ScanCyberGuardText scores text for offensive-security abuse intent. extra
// keywords are operator-supplied literal phrases (case-insensitive, weight 40).
func ScanCyberGuardText(text string, minScore int, extraKeywords []string) CyberGuardResult {
	result := CyberGuardResult{}
	if strings.TrimSpace(text) == "" {
		return result
	}
	if minScore <= 0 || minScore > CyberGuardMaxScore {
		minScore = CyberGuardDefaultMinScore
	}
	score := 0
	for _, signal := range cyberGuardSignals {
		if signal.re.MatchString(text) {
			score += signal.weight
			result.Signals = append(result.Signals, signal.label)
		}
	}
	for _, keyword := range extraKeywords {
		keyword = strings.TrimSpace(keyword)
		if keyword == "" {
			continue
		}
		if strings.Contains(strings.ToLower(text), strings.ToLower(keyword)) {
			score += 60
			result.Signals = append(result.Signals, "keyword:"+keyword)
		}
	}
	for _, mitigation := range cyberGuardMitigations {
		if mitigation.re.MatchString(text) {
			score += mitigation.weight
			result.Mitigating = append(result.Mitigating, mitigation.label)
		}
	}
	if score < 0 {
		score = 0
	}
	if score > CyberGuardMaxScore {
		score = CyberGuardMaxScore
	}
	result.Score = score
	result.Matched = score >= minScore
	return result
}

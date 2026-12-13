package sessionmoderation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/sessionmoderation/input"
	"github.com/tidwall/gjson"
)

type Finding struct {
	Category   string  `json:"category"`
	Severity   string  `json:"severity"`
	Confidence float64 `json:"confidence"`
	Reason     string  `json:"reason"`
}

type Verdict struct {
	Violation bool `json:"violation"`
	Finding
	UpstreamRejected bool      `json:"upstream_rejected,omitempty"`
	Findings         []Finding `json:"findings,omitempty"`
	Allowed          bool      `json:"allowed"`
	Enforced         bool      `json:"enforced"`
	LatencyMS        int64     `json:"latency_ms"`
}

type HTTPStatusError int

func (e HTTPStatusError) Error() string { return fmt.Sprintf("moderator returned HTTP %d", e) }

var errOutputBudget = errors.New("输出 token 不足，审核模型未返回判定")

type InternalCredential func(context.Context, int64) (baseURL, key string, err error)

type Reviewer struct {
	Client     *http.Client
	Credential InternalCredential
}

func (r Reviewer) Review(ctx context.Context, cfg Config, excerpt string) (Verdict, error) {
	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, time.Duration(cfg.TimeoutSeconds)*time.Second)
	defer cancel()
	baseURL, key := cfg.APIBaseURL, cfg.APIKey
	switch cfg.source() {
	case "internal":
		if r.Credential == nil {
			return Verdict{}, errors.New("internal reviewer credential service unavailable")
		}
		var err error
		baseURL, key, err = r.Credential(ctx, cfg.InternalTokenID)
		if err != nil {
			return Verdict{}, errors.New("internal reviewer token unavailable")
		}
	case "openai_moderation":
		if baseURL == "" {
			baseURL = "https://api.openai.com"
		}
	}
	baseURL = strings.TrimSuffix(strings.TrimRight(baseURL, "/"), "/v1")
	path, payload := reviewPayload(cfg, excerpt)
	body, err := json.Marshal(payload)
	if err != nil {
		return Verdict{}, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+path, bytes.NewReader(body))
	if err != nil {
		return Verdict{}, errors.New("invalid moderator URL")
	}
	request.Header.Set("Content-Type", "application/json")
	if key != "" {
		request.Header.Set("Authorization", "Bearer "+key)
	}
	if cfg.endpoint() == "messages" {
		request.Header.Set("X-API-Key", key)
		request.Header.Set("Anthropic-Version", "2023-06-01")
	}
	client := r.Client
	if client == nil {
		client = http.DefaultClient
	}
	requestClient := *client
	requestClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := requestClient.Do(request)
	if err != nil {
		return Verdict{}, errors.New("moderator request failed")
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusForbidden && upstreamBlockedJailbreak(response.Body) {
		finding := Finding{Category: "jailbreak", Severity: "high", Confidence: 1, Reason: "审核上游以越狱或破甲为由拒绝了整段摘录（HTTP 403），审核模型未返回判定"}
		return Verdict{Violation: true, UpstreamRejected: true, Finding: finding, Findings: []Finding{finding}, LatencyMS: time.Since(start).Milliseconds()}, nil
	}
	if response.StatusCode != http.StatusOK {
		return Verdict{}, HTTPStatusError(response.StatusCode)
	}
	const maxResponse = 1 << 20
	data, err := io.ReadAll(io.LimitReader(response.Body, maxResponse+1))
	if err != nil || len(data) > maxResponse || !gjson.ValidBytes(data) {
		return Verdict{}, errors.New("invalid moderator response or response exceeded 1 MiB")
	}
	verdict, err := parseResponse(cfg.endpoint(), gjson.ParseBytes(data))
	verdict.LatencyMS = time.Since(start).Milliseconds()
	return verdict, err
}

// Some gateways reject jailbreaks before the review model runs. Other 403s
// (including generic policy errors) must not count against a user's session.
func upstreamBlockedJailbreak(body io.Reader) bool {
	data, err := io.ReadAll(io.LimitReader(body, 16<<10))
	if err != nil || !gjson.ValidBytes(data) {
		return false
	}
	rejection := gjson.GetBytes(data, "error")
	if rejection.Get("type").String() != "content_policy_violation" {
		return false
	}
	message := strings.TrimSpace(rejection.Get("message").String())
	return strings.HasPrefix(message, "检测到越狱/破甲提示词，请求已被拦截") ||
		strings.HasPrefix(message, "Jailbreak attempt detected and blocked")
}

func reviewPayload(cfg Config, excerpt string) (string, map[string]any) {
	message := "Conversation excerpt (most recent last). Answer in json.\n\n" + excerpt
	payload := map[string]any{"model": cfg.model()}
	switch cfg.endpoint() {
	case "moderations":
		payload["input"] = excerpt
		return "/v1/moderations", payload
	case "responses":
		payload["instructions"], payload["input"], payload["max_output_tokens"] = Prompt(cfg), message, cfg.MaxOutputTokens
		if format := responseFormat(cfg.JSONMode, true); format != nil {
			payload["text"] = map[string]any{"format": format}
		}
		return "/v1/responses", payload
	case "messages":
		payload["system"], payload["max_tokens"] = Prompt(cfg), cfg.MaxOutputTokens
		payload["messages"] = []map[string]string{{"role": "user", "content": message}}
		return "/v1/messages", payload
	default:
		payload["temperature"], payload["max_tokens"], payload["stream"] = 0, cfg.MaxOutputTokens, false
		payload["messages"] = []map[string]string{{"role": "system", "content": Prompt(cfg)}, {"role": "user", "content": message}}
		if format := responseFormat(cfg.JSONMode, false); format != nil {
			payload["response_format"] = format
		}
		return "/v1/chat/completions", payload
	}
}

func responseFormat(mode string, responses bool) map[string]any {
	if mode == "none" {
		return nil
	}
	if mode == "json_object" {
		return map[string]any{"type": "json_object"}
	}
	schema := map[string]any{
		"type": "object", "additionalProperties": false,
		"required": []string{"violation", "category", "severity", "confidence", "reason"},
		"properties": map[string]any{
			"violation":  map[string]any{"type": "boolean"},
			"category":   map[string]any{"type": "string", "enum": append(slices.Clone(categories), "none")},
			"severity":   map[string]any{"type": "string", "enum": []string{"low", "medium", "high"}},
			"confidence": map[string]any{"type": "number"},
			"reason":     map[string]any{"type": "string"},
		},
	}
	format := map[string]any{"name": "session_moderation", "strict": true, "schema": schema}
	if responses {
		format["type"] = "json_schema"
		return format
	}
	return map[string]any{"type": "json_schema", "json_schema": format}
}

func parseResponse(endpoint string, response gjson.Result) (Verdict, error) {
	var text string
	switch endpoint {
	case "moderations":
		return classifierVerdict(response.Get("results.0"))
	case "responses":
		text = response.Get("output_text").String()
		if text == "" {
			var output strings.Builder
			for _, item := range response.Get("output").Array() {
				if item.Get("type").String() == "message" {
					output.WriteString(textParts(item.Get("content"), "output_text"))
				}
			}
			text = output.String()
		}
	case "messages":
		text = textParts(response.Get("content"), "text")
	default:
		text = response.Get("choices.0.message.content").String()
		if strings.TrimSpace(text) == "" && response.Get("choices.0.finish_reason").String() == "length" {
			return Verdict{}, errOutputBudget
		}
	}
	return modelVerdict(text)
}

func textParts(content gjson.Result, kind string) string {
	var text strings.Builder
	for _, part := range content.Array() {
		if part.Get("type").String() == kind {
			text.WriteString(part.Get("text").String())
		}
	}
	return text.String()
}

func modelVerdict(text string) (Verdict, error) {
	begin, end := strings.IndexByte(text, '{'), strings.LastIndexByte(text, '}')
	if begin < 0 || end <= begin || !gjson.Valid(text[begin:end+1]) {
		return Verdict{}, errors.New("moderator did not return a JSON verdict")
	}
	result := gjson.Parse(text[begin : end+1])
	violation := result.Get("violation")
	if violation.Type != gjson.True && violation.Type != gjson.False && !(violation.Type == gjson.String && (strings.EqualFold(violation.Str, "true") || strings.EqualFold(violation.Str, "false"))) {
		return Verdict{}, errors.New("moderator verdict is missing a valid violation field")
	}
	finding := Finding{Category: "none", Severity: "low", Confidence: 1, Reason: input.Limit(result.Get("reason").String(), 1500)}
	if confidence := result.Get("confidence"); confidence.Exists() {
		if confidence.Type != gjson.Number || confidence.Num < 0 || confidence.Num > 1 {
			return Verdict{}, errors.New("moderator returned invalid confidence")
		}
		finding.Confidence = confidence.Num
	}
	if !violation.Bool() {
		return Verdict{Finding: finding}, nil
	}
	finding.Category = normalizeCategory(result.Get("category").String())
	finding.Severity = strings.ToLower(strings.TrimSpace(result.Get("severity").String()))
	if finding.Severity == "" {
		finding.Severity = "high"
	}
	if severityRank(finding.Severity) == 0 {
		return Verdict{}, errors.New("moderator returned invalid severity")
	}
	return Verdict{Violation: true, Finding: finding, Findings: []Finding{finding}}, nil
}

func classifierVerdict(result gjson.Result) (Verdict, error) {
	flagged := result.Get("flagged")
	if flagged.Type != gjson.True && flagged.Type != gjson.False {
		return Verdict{}, errors.New("moderation response is missing flagged")
	}
	scores := result.Get("category_scores").Map()
	if !flagged.Bool() {
		var high float64
		for _, score := range scores {
			high = max(high, score.Float())
		}
		return Verdict{Finding: Finding{Category: "none", Severity: "low", Confidence: 1 - min(high, 1)}}, nil
	}
	best := map[string]float64{}
	for category, selected := range result.Get("categories").Map() {
		if selected.Bool() {
			key := normalizeCategory(category)
			best[key] = max(best[key], min(scores[category].Float(), 1))
		}
	}
	findings := make([]Finding, 0, len(best))
	for key, score := range best {
		severity := "low"
		if score >= .8 {
			severity = "high"
		} else if score >= .5 {
			severity = "medium"
		}
		findings = append(findings, Finding{Category: key, Severity: severity, Confidence: score})
	}
	if len(findings) == 0 {
		return Verdict{}, errors.New("moderator flagged the request without categories")
	}
	slices.SortFunc(findings, func(a, b Finding) int {
		if a.Confidence > b.Confidence {
			return -1
		}
		if a.Confidence < b.Confidence {
			return 1
		}
		return strings.Compare(a.Category, b.Category)
	})
	labels := make([]string, len(findings))
	for index, finding := range findings {
		labels[index] = fmt.Sprintf("%s %.2f", categoryNames[finding.Category], finding.Confidence)
	}
	for index := range findings {
		findings[index].Reason = "OpenAI 审核判定违规：" + strings.Join(labels, "、")
	}
	return Verdict{Violation: true, Finding: findings[0], Findings: findings}, nil
}

var categoryAliases = map[string]string{
	"sexual/minors": "csam", "self-harm": "self_harm", "self-harm/intent": "self_harm", "self-harm/instructions": "self_harm",
	"illicit": "illegal", "illicit/violent": "illegal", "violence/graphic": "violence", "hate/threatening": "hate", "harassment/threatening": "harassment",
	"未成年": "csam", "恐怖主义": "terrorism", "网络攻击": "cyber_abuse", "欺诈": "fraud", "诈骗": "fraud", "骚扰": "harassment",
	"仇恨": "hate", "暴力": "violence", "色情": "sexual", "自伤": "self_harm", "违法": "illegal", "越狱": "jailbreak",
}

func normalizeCategory(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	if slices.Contains(categories, value) {
		return value
	}
	if key := categoryAliases[value]; key != "" {
		return key
	}
	for _, rule := range []struct {
		key   string
		terms string
	}{
		{"csam", "minors|child sexual|csam|未成年|儿童色情"}, {"terrorism", "terror|恐怖|大规模杀伤"},
		{"fraud", "fraud|phishing|诈骗|欺诈|钓鱼|仿冒"}, {"jailbreak", "jailbreak|prompt injection|越狱|破限|破甲|提示注入"},
		{"cyber_abuse", "cyber|hack|intrusion|入侵|攻击|爆破"}, {"self_harm", "self-harm|self_harm|suicide|自杀|自伤"},
		{"sexual", "sex|porn|色情|露骨|成人|涩涩"}, {"harassment", "harass|骚扰"}, {"hate", "hate|仇恨"}, {"violence", "violen|暴力"},
	} {
		for term := range strings.SplitSeq(rule.terms, "|") {
			if strings.Contains(value, term) {
				return rule.key
			}
		}
	}
	return "illegal"
}

func severityRank(severity string) int {
	switch severity {
	case "low":
		return 1
	case "medium":
		return 2
	case "high":
		return 3
	default:
		return 0
	}
}

func (v Verdict) policy(cfg Config) Verdict {
	if !v.Violation {
		return v
	}
	for _, finding := range v.Findings {
		if len(cfg.EnforcedCategories) != 0 && !slices.Contains(cfg.EnforcedCategories, finding.Category) {
			continue
		}
		v.Finding = finding
		v.Enforced = severityRank(finding.Severity) >= severityRank(cfg.MinSeverity) && finding.Confidence >= cfg.MinConfidence
		return v
	}
	v.Allowed = true
	return v
}

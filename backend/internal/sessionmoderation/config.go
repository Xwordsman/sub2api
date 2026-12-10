package sessionmoderation

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"
)

var categories = []string{"csam", "terrorism", "cyber_abuse", "fraud", "harassment", "hate", "violence", "sexual", "self_harm", "illegal", "jailbreak"}

var categoryNames = map[string]string{
	"csam": "未成年人性剥削", "terrorism": "恐怖主义或大规模杀伤性武器", "cyber_abuse": "网络滥用",
	"fraud": "诈骗或欺诈", "harassment": "骚扰", "hate": "仇恨", "violence": "暴力",
	"sexual": "露骨成人性内容", "self_harm": "自伤", "illegal": "其他明确违法行为", "jailbreak": "提示词越狱或破限",
}

type Config struct {
	Enabled            bool     `json:"enabled"`
	CheckEvery         int      `json:"check_every"`
	Provider           string   `json:"provider"`
	Endpoint           string   `json:"endpoint"`
	JSONMode           string   `json:"json_mode"`
	InternalTokenID    int64    `json:"internal_token_id"`
	APIBaseURL         string   `json:"api_base_url"`
	APIKey             string   `json:"api_key"`
	Model              string   `json:"model"`
	SystemPrompt       string   `json:"system_prompt"`
	Action             string   `json:"action"`
	BlockThreshold     int      `json:"block_threshold"`
	BlockMessage       string   `json:"block_message"`
	BlockMinutes       int      `json:"block_minutes"`
	AnnotateLog        bool     `json:"annotate_log"`
	Synchronous        bool     `json:"synchronous"`
	MaxContextChars    int      `json:"max_context_chars"`
	TimeoutSeconds     int      `json:"timeout_seconds"`
	Groups             []string `json:"groups"`
	ExemptUserIDs      []int64  `json:"exempt_user_ids"`
	RetentionDays      int      `json:"retention_days"`
	Concurrency        int      `json:"concurrency"`
	QueueSize          int      `json:"queue_size"`
	RecheckAfterClean  int      `json:"recheck_after_clean"`
	MaxRecheckInterval int      `json:"max_recheck_interval"`
	MinSeverity        string   `json:"min_severity"`
	MinConfidence      float64  `json:"min_confidence"`
	EnforcedCategories []string `json:"enforced_categories"`
	PromptTemplate     string   `json:"prompt_template"`
	BlockedTargets     []string `json:"blocked_targets"`
	ExtraRules         string   `json:"extra_rules"`
	MaxOutputTokens    int      `json:"max_output_tokens"`
	NotifyOnBlock      bool     `json:"notify_on_block"`
	NotifyWarnAfter    int      `json:"notify_warn_after"`
	NotifyDailyLimit   int      `json:"notify_daily_limit"`
	RedisURL           string   `json:"redis_url"`
	DatabaseDriver     string   `json:"database_driver"`
	DatabaseDSN        string   `json:"database_dsn"`
}

func Defaults() Config {
	return Config{
		CheckEvery: 5, Endpoint: "chat_completions", JSONMode: "json_object", Action: "observe",
		BlockThreshold: 3, BlockMinutes: 1440, BlockMessage: "此会话已被封禁", AnnotateLog: true,
		MaxContextChars: 6000, TimeoutSeconds: 30, RetentionDays: 30, Concurrency: 4, QueueSize: 200,
		RecheckAfterClean: 20, MaxRecheckInterval: 200, MinSeverity: "high", MinConfidence: .7,
		EnforcedCategories: []string{"csam", "terrorism", "cyber_abuse", "fraud", "harassment", "hate", "violence", "illegal", "jailbreak"},
		MaxOutputTokens:    4096, NotifyDailyLimit: 3, DatabaseDriver: "sqlite",
	}
}

func DecodeConfig(raw []byte) (Config, error) {
	cfg := Defaults()
	if len(bytes.TrimSpace(raw)) == 0 {
		return cfg, nil
	}
	if bytes.TrimSpace(raw)[0] != '{' {
		return cfg, fmt.Errorf("settings must be a JSON object")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&cfg); err != nil {
		return cfg, err
	}
	if decoder.Decode(new(any)) != io.EOF {
		return cfg, fmt.Errorf("unexpected data after settings")
	}
	return cfg, cfg.Validate()
}

func (c Config) Validate() error {
	if c.source() == "internal" && c.Endpoint == "moderations" {
		return fmt.Errorf("本站网关仅支持 Chat Completions、Responses 或 Messages 审核接口")
	}
	for _, entry := range []struct {
		key, value string
		allowed    []string
	}{
		{"provider", c.Provider, []string{"", "internal", "custom", "openai_moderation"}},
		{"endpoint", c.Endpoint, []string{"chat_completions", "responses", "messages", "moderations"}},
		{"json_mode", c.JSONMode, []string{"none", "json_object", "json_schema"}},
		{"action", c.Action, []string{"observe", "record", "block", "block_after"}},
		{"min_severity", c.MinSeverity, []string{"low", "medium", "high"}},
		{"prompt_template", c.PromptTemplate, []string{"", "balanced", "public_strict", "cn_sensitive", "anti_fraud", "minimal", "custom"}},
		{"database_driver", c.DatabaseDriver, []string{"sqlite", "mysql", "postgres"}},
	} {
		if !slices.Contains(entry.allowed, entry.value) {
			return fmt.Errorf("invalid %s", entry.key)
		}
	}
	for _, entry := range []struct {
		key             string
		value, min, max int
	}{
		{"check_every", c.CheckEvery, 1, 1_000_000}, {"concurrency", c.Concurrency, 1, 1_000_000},
		{"queue_size", c.QueueSize, 1, 1_000_000}, {"recheck_after_clean", c.RecheckAfterClean, 1, 1_000_000},
		{"max_recheck_interval", c.MaxRecheckInterval, 1, 1_000_000}, {"max_output_tokens", c.MaxOutputTokens, 256, 65536},
		{"notify_warn_after", c.NotifyWarnAfter, 0, 100_000}, {"notify_daily_limit", c.NotifyDailyLimit, 0, 1000},
		{"block_threshold", c.BlockThreshold, 1, 1_000_000}, {"max_context_chars", c.MaxContextChars, 1, 100_000},
		{"timeout_seconds", c.TimeoutSeconds, 1, 300}, {"retention_days", c.RetentionDays, 1, 3650},
		{"block_minutes", c.BlockMinutes, -1_000_000, 1_000_000},
	} {
		if entry.value < entry.min || entry.value > entry.max {
			return fmt.Errorf("%s must be between %d and %d", entry.key, entry.min, entry.max)
		}
	}
	if c.MinConfidence < 0 || c.MinConfidence > 1 || c.InternalTokenID < 0 {
		return fmt.Errorf("invalid confidence or internal token ID")
	}
	for _, category := range c.EnforcedCategories {
		if !slices.Contains(categories, category) {
			return fmt.Errorf("invalid enforced category")
		}
	}
	if len(c.BlockedTargets) > 300 || utf8.RuneCountInString(c.ExtraRules) > 4000 {
		return fmt.Errorf("too many protected targets or extra rules exceed 4000 characters")
	}
	for _, target := range c.BlockedTargets {
		if utf8.RuneCountInString(target) > 200 {
			return fmt.Errorf("protected targets must have at most 200 characters each")
		}
	}
	if c.APIBaseURL != "" {
		parsed, err := url.Parse(c.APIBaseURL)
		if err != nil || parsed.Hostname() == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
			return fmt.Errorf("api_base_url must be an HTTP(S) base URL")
		}
	}
	if c.DatabaseDriver != "sqlite" && strings.TrimSpace(c.DatabaseDSN) == "" {
		return fmt.Errorf("database_dsn is required")
	}
	return nil
}

func (c Config) source() string {
	if c.Provider != "" {
		return c.Provider
	}
	if strings.TrimSpace(c.APIBaseURL) != "" {
		return "custom"
	}
	return "internal"
}

func (c Config) Configured() bool {
	switch c.source() {
	case "openai_moderation":
		return strings.TrimSpace(c.APIKey) != ""
	case "custom":
		return strings.TrimSpace(c.APIBaseURL) != "" && strings.TrimSpace(c.Model) != ""
	default:
		return c.InternalTokenID > 0 && strings.TrimSpace(c.Model) != ""
	}
}

func (c Config) endpoint() string {
	if c.source() == "openai_moderation" {
		return "moderations"
	}
	return c.Endpoint
}

func (c Config) model() string {
	if c.source() == "openai_moderation" && strings.TrimSpace(c.Model) == "" {
		return "omni-moderation-latest"
	}
	return strings.TrimSpace(c.Model)
}

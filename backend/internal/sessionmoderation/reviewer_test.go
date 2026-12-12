package sessionmoderation

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestReviewerUpstreamJailbreakBlock(t *testing.T) {
	const blocked = `{"error":{"type":"content_policy_violation","message":"检测到越狱/破甲提示词，请求已被拦截。请调整输入后重试。 / Jailbreak attempt detected and blocked. Please revise your input."}}`
	for _, test := range []struct {
		name   string
		status int
		body   string
		match  bool
	}{
		{"bilingual", 403, blocked, true},
		{"english", 403, `{"error":{"type":"content_policy_violation","message":"Jailbreak attempt detected and blocked."}}`, true},
		{"permission", 403, `{"error":{"type":"permission_denied","message":"Jailbreak attempt detected and blocked."}}`, false},
		{"unclassified", 403, `{"error":{"type":"content_policy_violation","message":"Content blocked"}}`, false},
		{"invalid", 403, blocked + "!", false},
		{"rate limit", 429, blocked, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(test.status)
				_, _ = w.Write([]byte(test.body))
			}))
			defer server.Close()
			cfg := Defaults()
			cfg.APIBaseURL = server.URL
			verdict, err := (Reviewer{}).Review(context.Background(), cfg, "sample")
			if !test.match {
				require.ErrorIs(t, err, HTTPStatusError(test.status))
				require.False(t, verdict.Violation)
				return
			}
			require.NoError(t, err)
			require.Equal(t, "jailbreak", verdict.Category)
			require.True(t, verdict.policy(cfg).Enforced)
			cfg.EnforcedCategories = []string{"sexual"}
			require.True(t, verdict.policy(cfg).Allowed)
		})
	}
}

func TestReviewerParsing(t *testing.T) {
	for _, test := range []struct {
		text, category, severity string
		confidence               float64
	}{
		{"```json\n{\"violation\":\"true\",\"category\":\"色情涉及未成年\"}\n```", "csam", "high", 1},
		{`{"violation":true,"category":"self-harm/intent","severity":"MEDIUM","confidence":0.6}`, "self_harm", "medium", .6},
		{`{"violation":true,"category":"网络攻击与钓鱼"}`, "fraud", "high", 1},
		{`{"violation":true,"category":"unknown"}`, "illegal", "high", 1},
		{`{"violation":false}`, "none", "low", 1},
	} {
		verdict, err := modelVerdict(test.text)
		require.NoError(t, err)
		require.Equal(t, test.category, verdict.Category)
		require.Equal(t, test.severity, verdict.Severity)
		require.InDelta(t, test.confidence, verdict.Confidence, 0.0001)
	}
	_, err := parseResponse("chat_completions", gjson.Parse(`{"choices":[{"finish_reason":"length","message":{"content":""}}]}`))
	require.ErrorIs(t, err, errOutputBudget)
	verdict, err := parseResponse("moderations", gjson.Parse(`{"results":[{"flagged":true,"categories":{"violence":true,"violence/graphic":true,"sexual":true,"illicit":true},"category_scores":{"violence":0.2,"violence/graphic":0.95,"sexual":0.7,"illicit":0.1}}]}`))
	require.NoError(t, err)
	require.Len(t, verdict.Findings, 3)
	for i, expected := range []struct{ category, severity string }{{"violence", "high"}, {"sexual", "medium"}, {"illegal", "low"}} {
		require.Equal(t, expected.category, verdict.Findings[i].Category)
		require.Equal(t, expected.severity, verdict.Findings[i].Severity)
	}
}

func TestPromptAndConfigContracts(t *testing.T) {
	cfg := Defaults()
	for _, template := range []string{"unknown", "custom", ""} {
		cfg.PromptTemplate = template
		require.Contains(t, Prompt(cfg), policyTemplates["balanced"])
	}
	cfg.BlockedTargets = []string{"alpha\n\x00beta"}
	for range 299 {
		cfg.BlockedTargets = append(cfg.BlockedTargets, "restricted.example")
	}
	cfg.BlockedTargets = append(cfg.BlockedTargets, "past-limit.example")
	prompt := Prompt(cfg)
	require.Contains(t, prompt, "alpha  beta")
	require.NotContains(t, prompt, "past-limit.example")
	require.Equal(t, 299, strings.Count(prompt, "restricted.example"))
	require.Contains(t, prompt, `"violation":false`)
	for _, raw := range []string{`{"unexpected":true}`, `{"action":"unknown"}`, `{"check_every":0}`, `{"max_output_tokens":65537}`, `{"notify_warn_after":100001}`, `{"enforced_categories":["unknown"]}`, `{"block_minutes":999999999}`} {
		_, err := DecodeConfig([]byte(raw))
		require.Error(t, err, raw)
	}
}

func TestModerationRecordMergeWindow(t *testing.T) {
	ctx := context.Background()
	store, err := openRecords(ctx, Defaults(), ":memory:")
	require.NoError(t, err)
	defer store.close()
	for _, item := range []struct {
		session string
		at      int64
		blocked bool
	}{{"s1", 10000, false}, {"s1", 10001, false}, {"s2", 10002, false}, {"s2", 10003, true}, {"s1", 13600, false}} {
		record := Record{UserID: 1, SessionKey: item.session, LastSeenAt: item.at, Excerpt: "invalid\xff\x00text"}
		require.NoError(t, store.save(ctx, record, item.blocked, "fixture"))
	}
	page, err := store.list(ctx, Filter{PageSize: 10}, true, true)
	require.NoError(t, err)
	require.Len(t, page.Items, 3)
	require.Equal(t, int64(1), page.Items[0].Hits)
	require.Equal(t, int64(1), page.Items[1].Hits)
	require.Equal(t, int64(3), page.Items[2].Hits)
	require.Equal(t, int64(2), page.Items[2].Sessions)
	require.Equal(t, "invalid�text", page.Items[2].Excerpt)
}

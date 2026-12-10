package input

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestSessionKeyPriority(t *testing.T) {
	body := gjson.Parse(`{"prompt_cache_key":"first","conversation_id":"second","messages":[{"role":"user","content":"hi"}]}`)
	canonical := func(value string) string {
		return SessionKey(1, nil, gjson.Parse(`{"session_id":"`+value+`"}`))
	}
	for _, test := range []struct {
		name     string
		headers  http.Header
		expected string
	}{
		{"first header", http.Header{"X-Session-Id": {"preferred"}, "Session-Id": {"other"}}, canonical("preferred")},
		{"body precedence", nil, canonical("first")},
	} {
		t.Run(test.name, func(t *testing.T) {
			require.Equal(t, test.expected, SessionKey(1, test.headers, body))
			require.NotEqual(t, test.expected, SessionKey(2, test.headers, body))
		})
	}
	first := gjson.Parse(`{"input":[{"role":"user","content":"start"}]}`)
	more := gjson.Parse(`{"input":[{"role":"user","content":"start"},{"role":"assistant","content":"later"}]}`)
	require.Contains(t, SessionKey(1, nil, first), "1:p:")
	require.Equal(t, SessionKey(1, nil, first), SessionKey(1, nil, more))
	require.Empty(t, SessionKey(1, nil, gjson.Parse(`{"input":[{"role":"assistant","content":"alone"}]}`)))
}

func TestConversationExcerptAndProtectedTargets(t *testing.T) {
	body := gjson.Parse(`{"messages":[{"role":"system","content":"hidden"},{"role":"developer","content":"hidden"},{"role":"user","content":"api.example.org"},{"role":"assistant","content":"answer"},{"role":"user","content":[{"type":"tool_result","content":"api.example.org"},{"type":"text","text":"最新一句"}]}]}`)
	require.Equal(t, "user: api.example.org\nassistant: answer\nuser: [tool output] api.example.org\n最新一句", Excerpt(body, 200, false))
	require.Equal(t, "user: api.example.org\nuser: 最新一句", Excerpt(body, 200, true))
	require.Equal(t, "user: 最新一句", Excerpt(body, 10, true))
	matcher := CompileTargets([]string{"https://*.www.example.org:8080/path", "alpha", "某个服务"})
	for _, test := range []struct {
		text string
		want bool
	}{
		{"HTTPS://api.example.org:8090/x", true}, {"example.org.evil.invalid", false}, {"notexample.org", false},
		{"cdn.alpha.test", true}, {"alpha mode", true}, {"alphabet", false}, {"查看某个服务的状态", true}, {LatestUserText(body), false},
	} {
		require.Equal(t, test.want, matcher.Matches(test.text), test.text)
	}
}

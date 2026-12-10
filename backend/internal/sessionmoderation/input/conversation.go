package input

import (
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tidwall/gjson"
)

var SessionHeaders = [...]string{"X-Session-Id", "Session-Id", "X-Session-Affinity", "X-Claude-Code-Session-Id", "X-Deepseek-Harness-Session-Id", "X-Conversation-Id"}

func SessionKey(user int64, headers http.Header, body gjson.Result) string {
	explicit := func(value string) string {
		hash := sha1.Sum([]byte(value))
		return fmt.Sprintf("%d:s:%s", user, hex.EncodeToString(hash[:12]))
	}
	for _, header := range SessionHeaders {
		if value := strings.TrimSpace(headers.Get(header)); value != "" {
			return explicit(value)
		}
	}
	for _, field := range []string{"prompt_cache_key", "conversation_id", "metadata.user_id", "session_id"} {
		value := body.Get(field)
		if value.Type == gjson.String || value.Type == gjson.Number {
			if text := strings.TrimSpace(value.String()); text != "" {
				return explicit(text)
			}
		}
	}
	hash := sha256.New()
	for _, field := range []string{"system", "instructions"} {
		value := body.Get(field)
		fmt.Fprintf(hash, "%d:%s", len(value.Raw), value.Raw)
	}
	input := conversationInput(body)
	if input.Type == gjson.String && strings.TrimSpace(input.String()) != "" {
		fmt.Fprintf(hash, "%d:%s", len(input.Raw), input.Raw)
		return fmt.Sprintf("%d:p:%s", user, hex.EncodeToString(hash.Sum(nil)[:12]))
	}
	for _, message := range input.Array() {
		role, content := messageParts(message)
		fmt.Fprintf(hash, "%d:%s%d:%s", len(role), role, len(content.Raw), content.Raw)
		if role == "user" && strings.TrimSpace(messageText(role, content, true)) != "" {
			return fmt.Sprintf("%d:p:%s", user, hex.EncodeToString(hash.Sum(nil)[:12]))
		}
	}
	return ""
}

func conversationInput(body gjson.Result) gjson.Result {
	if messages := body.Get("messages"); messages.Exists() && messages.Type != gjson.Null {
		return messages
	}
	return body.Get("input")
}

func messageParts(message gjson.Result) (string, gjson.Result) {
	role := message.Get("role").String()
	if role == "" {
		role = message.Get("type").String()
	}
	content := message.Get("content")
	if role == "tool" || role == "tool_result" || role == "function_call_output" || role == "function" {
		role = "tool"
		if !content.Exists() {
			content = message.Get("output")
		}
	}
	return role, content
}

func messageText(role string, content gjson.Result, userOnly bool) string {
	if content.Type == gjson.String {
		if role == "tool" {
			return "[tool output] " + content.String()
		}
		return content.String()
	}
	var parts []string
	for _, part := range content.Array() {
		kind := part.Get("type").String()
		switch kind {
		case "text", "input_text", "output_text", "":
			text := part.Get("text").String()
			if part.Type == gjson.String {
				text = part.String()
			}
			parts = append(parts, text)
		case "tool_result", "function_call_output":
			if !userOnly {
				parts = append(parts, "[tool output] "+messageText("", part.Get("content"), true))
			}
		default:
			if !userOnly {
				parts = append(parts, "["+Limit(kind, 64)+"]")
			}
		}
	}
	text := strings.Join(parts, "\n")
	if role == "tool" && text != "" {
		return "[tool output] " + text
	}
	return text
}

func Excerpt(body gjson.Result, budget int, userOnly bool) string {
	input := conversationInput(body)
	if input.Type == gjson.String && strings.TrimSpace(input.String()) != "" {
		return Limit("user: "+Limit(input.String(), 1500), budget)
	}
	messages := input.Array()
	lines := make([]string, 0, min(len(messages), 32))
	for index := len(messages) - 1; index >= 0 && budget > 0; index-- {
		role, content := messageParts(messages[index])
		if role == "" || role == "system" || role == "developer" || (userOnly && role != "user") {
			continue
		}
		text := strings.TrimSpace(messageText(role, content, userOnly))
		if text == "" {
			continue
		}
		line := Limit(Limit(role, 40)+": "+Limit(text, 1500), budget)
		lines = append(lines, line)
		budget -= utf8.RuneCountInString(line) + 1
	}
	for left, right := 0, len(lines)-1; left < right; left, right = left+1, right-1 {
		lines[left], lines[right] = lines[right], lines[left]
	}
	return strings.Join(lines, "\n")
}

func LatestUserText(body gjson.Result) string {
	input := conversationInput(body)
	if input.Type == gjson.String {
		return input.String()
	}
	messages := input.Array()
	for index := len(messages) - 1; index >= 0; index-- {
		role, content := messageParts(messages[index])
		if role == "user" {
			if text := strings.TrimSpace(messageText(role, content, true)); text != "" {
				return text
			}
		}
	}
	return ""
}

var hostPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]*[a-z0-9])?)*$`)
var textTokens = regexp.MustCompile(`[a-z0-9@_-]+(?:\.[a-z0-9@_-]+)*`)

type ProtectedTargets struct {
	domains, labels, phrases []string
}

func CompileTargets(values []string) ProtectedTargets {
	var result ProtectedTargets
	for _, value := range values {
		value = strings.ToLower(SingleLine(value, 200))
		if value == "" {
			continue
		}
		address := value
		if !strings.Contains(address, "://") {
			address = "//" + address
		}
		parsed, err := url.Parse(address)
		if err == nil && parsed.User == nil {
			host := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSuffix(parsed.Hostname(), "."), "*."), "www.")
			if hostPattern.MatchString(host) {
				if strings.Contains(host, ".") {
					result.domains = append(result.domains, host)
				} else {
					result.labels = append(result.labels, host)
				}
				continue
			}
		}
		result.phrases = append(result.phrases, value)
	}
	return result
}

func (t ProtectedTargets) Matches(text string) bool {
	text = strings.ToLower(text)
	for _, phrase := range t.phrases {
		if strings.Contains(text, phrase) {
			return true
		}
	}
	if len(t.domains)+len(t.labels) == 0 {
		return false
	}
	for _, token := range textTokens.FindAllString(text, -1) {
		for _, domain := range t.domains {
			if token == domain || strings.HasSuffix(token, "."+domain) {
				return true
			}
		}
		for _, part := range strings.Split(token, ".") {
			for _, label := range t.labels {
				if part == label {
					return true
				}
			}
		}
	}
	return false
}

func Limit(value string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	for index := range value {
		if maxRunes == 0 {
			return value[:index]
		}
		maxRunes--
	}
	return value
}

func SingleLine(text string, budget int) string {
	return strings.TrimSpace(Limit(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			return ' '
		}
		return r
	}, text), budget))
}

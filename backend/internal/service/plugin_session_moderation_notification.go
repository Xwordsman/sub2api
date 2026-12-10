package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"html"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	apperrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	pluginv1 "github.com/Wei-Shaw/sub2api/pkg/pluginapi/v1"
)

const moderationNotificationNamespace = "notifications"

type ModerationNotificationPreference struct {
	Channel string `json:"channel"`
	URL     string `json:"url,omitempty"`
	Token   string `json:"token,omitempty"`
}

func (m *PluginManager) sessionModerationNotification(ctx context.Context, userID int64) (ModerationNotificationPreference, error) {
	preference := ModerationNotificationPreference{Channel: "email"}
	if m.kvStore == nil {
		return preference, nil
	}
	data, found, err := m.kvStore.Get(ctx, pluginv1.SessionModerationPluginID, moderationNotificationNamespace, strconv.FormatInt(userID, 10))
	if err != nil || !found {
		return preference, err
	}
	cleartext, err := m.encryptor.Decrypt(string(data))
	if err != nil || json.Unmarshal([]byte(cleartext), &preference) != nil {
		return ModerationNotificationPreference{}, errors.New("could not read notification preference")
	}
	return preference, nil
}

func (m *PluginManager) UserModerationNotification(ctx context.Context, userID int64, update *ModerationNotificationPreference) (ModerationNotificationPreference, error) {
	if m.moderationRoute.Load() == nil || m.kvStore == nil {
		return ModerationNotificationPreference{}, apperrors.NotFound("MODERATION_NOTIFICATIONS_UNAVAILABLE", "会话审核通知暂不可用")
	}
	if update == nil {
		preference, err := m.sessionModerationNotification(ctx, userID)
		return ModerationNotificationPreference{Channel: preference.Channel}, err
	}
	if err := update.validate(); err != nil {
		return ModerationNotificationPreference{}, apperrors.BadRequest("INVALID_MODERATION_NOTIFICATION", err.Error())
	}
	data, err := json.Marshal(update)
	if err != nil {
		return ModerationNotificationPreference{}, err
	}
	ciphertext, err := m.encryptor.Encrypt(string(data))
	if err != nil {
		return ModerationNotificationPreference{}, err
	}
	key := strconv.FormatInt(userID, 10)
	if err := m.kvStore.Set(ctx, pluginv1.SessionModerationPluginID, moderationNotificationNamespace, key, []byte(ciphertext), 0); err != nil {
		return ModerationNotificationPreference{}, err
	}
	return ModerationNotificationPreference{Channel: update.Channel}, nil
}

func (p *ModerationNotificationPreference) validate() error {
	switch p.Channel {
	case "off", "email":
		p.URL, p.Token = "", ""
		return nil
	case "webhook":
		p.Token = ""
	case "bark", "gotify":
		if strings.TrimSpace(p.Token) == "" || len(p.Token) > 512 || strings.ContainsAny(p.Token, "\r\n\x00") {
			return errors.New("A valid device or application token is required")
		}
		if p.Channel == "bark" && strings.TrimSpace(p.URL) == "" {
			p.URL = "https://api.day.app"
		}
	default:
		return errors.New("Invalid notification channel")
	}
	p.URL = strings.TrimSpace(p.URL)
	parsed, err := url.Parse(p.URL)
	if err != nil || len(p.URL) > 2048 || parsed.Scheme != "https" || parsed.User != nil || parsed.Fragment != "" ||
		isBlockedHostname(strings.TrimSuffix(parsed.Hostname(), ".")) || (p.Channel != "webhook" && parsed.RawQuery != "") {
		return errors.New("A public HTTPS notification URL is required")
	}
	if ip := net.ParseIP(parsed.Hostname()); ip != nil && isPrivateIP(ip) {
		return errors.New("A public HTTPS notification URL is required")
	}
	return nil
}

var moderationPushClient = func() *http.Client {
	client := newSSRFSafeHTTPClient(4 * time.Second)
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return client
}()

func moderationNotificationHTML(text string) string {
	return strings.ReplaceAll(html.EscapeString(text), "\n", "<br>")
}

func sendModerationPush(ctx context.Context, p ModerationNotificationPreference, n pluginv1.ModerationNotification) error {
	if err := p.validate(); err != nil {
		return err
	}
	target := p.URL
	var payload map[string]string
	switch p.Channel {
	case "webhook":
		payload = map[string]string{"title": html.EscapeString(n.Subject), "message": moderationNotificationHTML(n.Text)}
	case "bark":
		target = strings.TrimRight(target, "/") + "/push"
		payload = map[string]string{"title": n.Subject, "body": n.Text, "device_key": p.Token}
	case "gotify":
		target = strings.TrimRight(target, "/") + "/message"
		payload = map[string]string{"title": n.Subject, "message": n.Text}
	default:
		return errors.New("invalid push notification channel")
	}
	data, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(data))
	if err != nil {
		return errors.New("could not prepare moderation notification")
	}
	req.Header.Set("Content-Type", "application/json")
	if p.Channel == "gotify" {
		req.Header.Set("X-Gotify-Key", p.Token)
	}
	res, err := moderationPushClient.Do(req)
	if err != nil {
		return errors.New("could not deliver moderation notification")
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return errors.New("moderation notification destination rejected the request")
	}
	return nil
}

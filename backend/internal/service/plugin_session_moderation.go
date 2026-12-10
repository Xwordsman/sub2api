package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"sync/atomic"
	"time"

	apperrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/sessionmoderation/input"
	pluginv1 "github.com/Wei-Shaw/sub2api/pkg/pluginapi/v1"
	"github.com/tidwall/gjson"
)

func (s *moderationHost) redisURL() string {
	cfg := s.manager.cfg.Redis
	if cfg.Host == "" || cfg.Port <= 0 {
		return ""
	}
	address := url.URL{Scheme: "redis", Host: net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port)), Path: "/" + strconv.Itoa(cfg.DB)}
	if cfg.EnableTLS {
		address.Scheme = "rediss"
	}
	if cfg.Password != "" {
		address.User = url.UserPassword(cfg.Username, cfg.Password)
	} else if cfg.Username != "" {
		address.User = url.User(cfg.Username)
	}
	return address.String()
}

func (m *PluginManager) SessionModerationID(ctx context.Context) (int64, error) {
	if route := m.moderationRoute.Load(); route != nil {
		return route.pluginID, nil
	}
	installations, err := m.repo.List(ctx)
	if err != nil {
		return 0, err
	}
	for _, installation := range installations {
		if isModerationPlugin(installation) {
			return installation.ID, nil
		}
	}
	return 0, apperrors.NotFound("SESSION_MODERATION_NOT_INSTALLED", "请先安装会话审核插件")
}

type moderationRuntimeConfig struct {
	Enabled         bool     `json:"enabled"`
	Synchronous     bool     `json:"synchronous"`
	TimeoutSeconds  int      `json:"timeout_seconds"`
	InternalTokenID int64    `json:"internal_token_id"`
	Provider        string   `json:"provider"`
	BaseURL         string   `json:"api_base_url"`
	Endpoint        string   `json:"endpoint"`
	MaxContextChars int      `json:"max_context_chars"`
	BlockedTargets  []string `json:"blocked_targets"`
	targets         input.ProtectedTargets
}

func (c moderationRuntimeConfig) internal() bool {
	return c.Provider == "internal" || (c.Provider == "" && c.BaseURL == "")
}

func isModerationPlugin(installation *PluginInstallation) bool {
	return installation != nil && len(installation.Manifest.Capabilities) == 1 && installation.Manifest.Capabilities[0].ID == pluginv1.SessionModerationCapability
}

func moderationBinding(installation *PluginInstallation) *PluginBinding {
	if !isModerationPlugin(installation) {
		return nil
	}
	for i := range installation.Bindings {
		binding := &installation.Bindings[i]
		if binding.Enabled && binding.Capability == pluginv1.SessionModerationCapability && binding.Platform == "gateway" && binding.AccountType == "session" {
			return binding
		}
	}
	return nil
}

func (m *PluginManager) routeFor(installation *PluginInstallation) *atomic.Pointer[pluginRoute] {
	if isModerationPlugin(installation) {
		return &m.moderationRoute
	}
	return &m.route
}

func (m *PluginManager) detachModeration() {
	m.mu.Lock()
	var old []*pluginRuntime
	for id, runtime := range m.runtimes {
		if isModerationPlugin(runtime.installation) {
			runtime.draining.Store(true)
			old = append(old, m.removeRuntimeLocked(id))
		}
	}
	m.moderationRoute.Store(nil)
	m.mu.Unlock()
	for _, runtime := range old {
		runtime.drain(10 * time.Second)
	}
}

func (m *PluginManager) reconcileModeration(ctx context.Context, installations []*PluginInstallation) error {
	var enabled *PluginInstallation
	for _, item := range installations {
		if moderationBinding(item) != nil {
			enabled = item
			break
		}
	}
	if enabled == nil {
		m.detachModeration()
		return nil
	}
	if enabled.State == PluginStateStarting && !m.startingStateExpired(enabled) {
		return nil
	}
	current := m.moderationRoute.Load()
	rollout := moderationBinding(enabled).RolloutPercent
	if current != nil && current.pluginID == enabled.ID && current.runtime != nil && !current.runtime.client.Exited() &&
		current.runtime.installation.BinarySHA256 == enabled.BinarySHA256 && current.runtime.installation.ConfigEncrypted == enabled.ConfigEncrypted && current.rolloutPercent == rollout {
		return nil
	}
	m.detachModeration()
	local, err := m.ensureLocalInstallation(ctx, enabled)
	if err != nil {
		return err
	}
	runtime, err := m.prepareRuntime(ctx, local, true)
	if err != nil {
		return err
	}
	latest, err := m.repo.GetByID(ctx, enabled.ID)
	if err != nil || moderationBinding(latest) == nil || latest.BinarySHA256 != enabled.BinarySHA256 || latest.ConfigEncrypted != enabled.ConfigEncrypted || moderationBinding(latest).RolloutPercent != rollout {
		runtime.kill()
		return err
	}
	if err := m.repo.MarkRuntimeHealthy(ctx, enabled.ID, enabled.BinarySHA256, enabled.ConfigEncrypted); err != nil {
		runtime.kill()
		return err
	}
	m.mu.Lock()
	m.publishRuntimeLocked(latest, runtime)
	m.mu.Unlock()
	return nil
}

func (m *PluginManager) ConfigureModeration(keys *APIKeyService, users *UserService, email *EmailService) {
	m.moderationKeys = keys
	m.moderationNotify = func(ctx context.Context, n pluginv1.ModerationNotification) error {
		user, err := users.GetByID(ctx, n.UserID)
		if err != nil || user == nil || !user.IsActive() {
			return errors.New("notification recipient unavailable")
		}
		preference, err := m.sessionModerationNotification(ctx, n.UserID)
		if err != nil {
			return err
		}
		switch preference.Channel {
		case "off":
			return nil
		case "email":
			if user.Email == "" {
				return errors.New("notification recipient unavailable")
			}
			return email.SendEmail(ctx, user.Email, n.Subject, moderationNotificationHTML(n.Text))
		default:
			return sendModerationPush(ctx, preference, n)
		}
	}
}

type ModerationTokenOption struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

func (m *PluginManager) SessionModerationTokens(ctx context.Context, adminID int64) ([]ModerationTokenOption, error) {
	if m.moderationKeys == nil {
		return nil, errors.New("reviewer token service unavailable")
	}
	keys, _, err := m.moderationKeys.List(ctx, adminID, pagination.PaginationParams{Page: 1, PageSize: 100}, APIKeyListFilters{Status: StatusActive})
	if err != nil {
		return nil, err
	}
	result := make([]ModerationTokenOption, 0, len(keys))
	for _, key := range keys {
		if key.IsActive() && !key.IsExpired() {
			result = append(result, ModerationTokenOption{ID: key.ID, Name: key.Name})
		}
	}
	return result, nil
}

type moderationHost struct {
	pluginv1.HostServiceServer
	manager       *PluginManager
	approvedToken *atomic.Int64
}

func (s *moderationHost) ModerationCredential(ctx context.Context, id int64) (pluginv1.ModerationCredential, error) {
	if id <= 0 || id != s.approvedToken.Load() || s.manager.moderationKeys == nil {
		return pluginv1.ModerationCredential{}, errors.New("reviewer token has not been authorized")
	}
	key, err := s.manager.moderationKeys.GetByID(ctx, id)
	if err != nil || key == nil || !key.IsActive() || key.IsExpired() {
		return pluginv1.ModerationCredential{}, errors.New("reviewer token is unavailable")
	}
	return pluginv1.ModerationCredential{BaseURL: "http://127.0.0.1:" + strconv.Itoa(s.manager.cfg.Server.Port), Key: key.Key}, nil
}

func (s *moderationHost) ModerationNotify(ctx context.Context, request pluginv1.ModerationNotification) (struct{}, error) {
	if s.manager.moderationNotify == nil {
		return struct{}{}, errors.New("notification service unavailable")
	}
	if request.UserID <= 0 || len(request.Subject) > 160 || len(request.Text) > 8000 {
		return struct{}{}, errors.New("invalid moderation notification")
	}
	return struct{}{}, s.manager.moderationNotify(ctx, request)
}

func (m *PluginManager) CheckSessionModeration(ctx context.Context, request pluginv1.ModerationRequest, headers http.Header, body []byte) *pluginv1.ModerationDecision {
	if m == nil || len(body) == 0 || request.Path == "" || request.UserID <= 0 {
		return nil
	}
	route := m.moderationRoute.Load()
	if route == nil || route.runtime == nil || stablePluginBucket(request.UserID) >= uint64(route.rolloutPercent) {
		return nil
	}
	config := route.runtime.moderation.Load()
	if config == nil || !config.Enabled || (config.internal() && config.InternalTokenID == request.TokenID) {
		return nil
	}
	conversation := gjson.ParseBytes(body)
	if !conversation.IsObject() {
		return nil
	}
	request.SessionKey = input.SessionKey(request.UserID, headers, conversation)
	if request.SessionKey == "" {
		return nil
	}
	request.Priority = config.targets.Matches(input.LatestUserText(conversation))
	request.Excerpt = input.Excerpt(conversation, config.MaxContextChars, config.Endpoint == "moderations" || config.Provider == "openai_moderation")
	if !route.runtime.beginRequest() {
		return nil
	}
	defer route.runtime.finishRequest()
	limit := 200 * time.Millisecond
	if config.Synchronous {
		limit = time.Duration(min(max(config.TimeoutSeconds, 1), 300)+5) * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	result, err := route.runtime.transport.CheckModeration(ctx, request)
	if err != nil {
		return nil
	}
	return &result
}

func (m *PluginManager) SessionModerationAdmin(ctx context.Context, id int64, request pluginv1.ModerationAdminRequest) (json.RawMessage, error) {
	installation, err := m.repo.GetByID(ctx, id)
	if err != nil || !isModerationPlugin(installation) {
		return nil, errors.New("session moderation plugin not found")
	}
	m.mu.Lock()
	runtime := m.runtimes[id]
	m.mu.Unlock()
	if runtime != nil && runtime.beginRequest() {
		defer runtime.finishRequest()
		return runtime.transport.ModerationAdmin(ctx, request)
	}
	m.operationMu.Lock()
	defer m.operationMu.Unlock()
	m.mu.Lock()
	runtime = m.runtimes[id]
	m.mu.Unlock()
	if runtime != nil && runtime.beginRequest() {
		defer runtime.finishRequest()
		return runtime.transport.ModerationAdmin(ctx, request)
	}
	installation, err = m.repo.GetByID(ctx, id)
	if err != nil || !isModerationPlugin(installation) {
		return nil, errors.New("session moderation plugin not found")
	}
	local, err := m.ensureLocalInstallation(ctx, installation)
	if err != nil {
		return nil, err
	}
	runtime, err = m.prepareRuntime(ctx, local, true)
	if err != nil {
		return nil, fmt.Errorf("start session moderation: %w", err)
	}
	defer runtime.kill()
	return runtime.transport.ModerationAdmin(ctx, request)
}

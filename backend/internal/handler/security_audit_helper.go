package handler

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/securityaudit"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	pluginv1 "github.com/Wei-Shaw/sub2api/pkg/pluginapi/v1"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

func sessionModerationCheck(manager *service.PluginManager) func(context.Context, securityaudit.Request) *securityaudit.Decision {
	return func(ctx context.Context, request securityaudit.Request) *securityaudit.Decision {
		var groupID int64
		if request.GroupID != nil {
			groupID = *request.GroupID
		}
		result := manager.CheckSessionModeration(ctx, pluginv1.ModerationRequest{
			UserID: request.UserID, Username: request.Username, TokenID: request.APIKeyID, TokenName: request.APIKeyName,
			GroupID: groupID, Group: request.GroupName, Model: request.Model, Path: request.SessionModerationPath,
			RequestID: request.RequestID,
		}, request.SessionHeaders, request.Body)
		if result == nil {
			return nil
		}
		if result.Block {
			return &securityaudit.Decision{Kind: securityaudit.DecisionBlock, HTTPStatus: http.StatusForbidden,
				ErrorCode: securityaudit.ErrorCodeSessionModerationBlocked, ClientMessage: result.Message}
		}
		return &securityaudit.Decision{Kind: securityaudit.DecisionAllow, AllowNextStage: true, SessionAnnotation: result.Annotation}
	}
}

const securityAuditCompletedContextKey = "sub2api.security_audit.completed"
const securityAuditWSTurnContextKey = "sub2api.security_audit.ws_turn"
const securityAuditWSDedupeContextKey = "sub2api.security_audit.ws_dedupe"
const sessionModerationWSFirstContextKey = "sub2api.session_moderation.ws_first"
const sessionModerationWSTurnContextKey = "sub2api.session_moderation.ws_turn"

type sessionModerationTurnAnnotation struct {
	turn int
	data json.RawMessage
}

func storeSessionModerationAnnotation(c *gin.Context, stage string, decision securityaudit.Decision) {
	if !decision.AllowNextStage || len(decision.SessionAnnotation) == 0 {
		return
	}
	switch stage {
	case "first_turn":
		c.Set(sessionModerationWSFirstContextKey, decision.SessionAnnotation)
	case "subsequent_turn":
		if turn, ok := securityAuditWSTurn(c); ok {
			c.Set(sessionModerationWSTurnContextKey, sessionModerationTurnAnnotation{turn: turn, data: decision.SessionAnnotation})
		}
	default:
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), ctxkey.SessionModerationAnnotation, decision.SessionAnnotation))
	}
}

func sessionModerationWSTurnUsageContext(ctx context.Context, c *gin.Context, turn int) context.Context {
	var data json.RawMessage
	if turn == 1 {
		value, _ := c.Get(sessionModerationWSFirstContextKey)
		data, _ = value.(json.RawMessage)
	} else if value, ok := c.Get(sessionModerationWSTurnContextKey); ok {
		if snapshot, ok := value.(sessionModerationTurnAnnotation); ok && snapshot.turn == turn {
			data = snapshot.data
		}
	}
	if len(data) != 0 {
		return context.WithValue(ctx, ctxkey.SessionModerationAnnotation, data)
	}
	return ctx
}

type securityAuditWSDedupeEntry struct {
	stage    string
	turn     int
	bodyHash [sha256.Size]byte
	decision securityaudit.Decision
}

// cachesSecurityAuditCompletion reports whether a successful audit may be
// reused for the rest of the gin request. WebSocket turns share one Context
// across many response.create frames and must be audited independently.
func cachesSecurityAuditCompletion(stage string) bool {
	switch strings.TrimSpace(stage) {
	case "", "http":
		return true
	default:
		return false
	}
}

func isSecurityAuditWebSocketStage(stage string) bool {
	switch strings.TrimSpace(stage) {
	case "first_turn", "subsequent_turn":
		return true
	default:
		return false
	}
}

func (h *GatewayHandler) checkSecurityAudit(c *gin.Context, reqLog *zap.Logger, apiKey *service.APIKey, subject middleware2.AuthSubject, protocol, model string, body []byte) *securityaudit.Decision {
	if h == nil {
		return nil
	}
	return runSecurityAudit(c, reqLog, h.securityAuditCoordinator, h.contentModerationService, apiKey, subject, protocol, model, body, "http")
}

func (h *OpenAIGatewayHandler) checkSecurityAudit(c *gin.Context, reqLog *zap.Logger, apiKey *service.APIKey, subject middleware2.AuthSubject, protocol, model string, body []byte) *securityaudit.Decision {
	if h == nil {
		return nil
	}
	return runSecurityAudit(c, reqLog, h.securityAuditCoordinator, h.contentModerationService, apiKey, subject, protocol, model, body, "http")
}

func (h *OpenAIGatewayHandler) checkSecurityAuditStage(c *gin.Context, reqLog *zap.Logger, apiKey *service.APIKey, subject middleware2.AuthSubject, protocol, model string, body []byte, stage string) *securityaudit.Decision {
	if h == nil {
		return nil
	}
	return runSecurityAudit(c, reqLog, h.securityAuditCoordinator, h.contentModerationService, apiKey, subject, protocol, model, body, stage)
}

func runSecurityAudit(c *gin.Context, reqLog *zap.Logger, coordinator *securityaudit.Coordinator, legacy *service.ContentModerationService, apiKey *service.APIKey, subject middleware2.AuthSubject, protocol, model string, body []byte, stage string) *securityaudit.Decision {
	if c == nil || c.Request == nil {
		return nil
	}
	cacheCompletion := cachesSecurityAuditCompletion(stage)
	if cacheCompletion {
		if completed, exists := c.Get(securityAuditCompletedContextKey); exists && completed == true {
			return nil
		}
	}
	legacyInput := buildContentModerationInput(c, apiKey, subject, protocol, model, body)
	if strings.TrimSpace(stage) == "subsequent_turn" {
		legacyInput.AccountID = boundAccountIDFromGinContext(c)
	}
	deferredLegacy := deferAccountModerationIfNeeded(c, reqLog, legacy, legacyInput)
	if coordinator == nil {
		if deferredLegacy {
			if cacheCompletion {
				c.Set(securityAuditCompletedContextKey, true)
			}
			return &securityaudit.Decision{Kind: securityaudit.DecisionAllow, HTTPStatus: http.StatusOK, AllowNextStage: true}
		}
		legacyDecision := runContentModerationWithInput(c.Request.Context(), reqLog, legacy, legacyInput)
		if legacyDecision == nil {
			return nil
		}
		decision := securityaudit.Decision{Kind: securityaudit.DecisionAllow, HTTPStatus: http.StatusOK, AllowNextStage: true}
		decision.Legacy = &securityaudit.LegacyDecision{
			Allowed: legacyDecision.Allowed, Blocked: legacyDecision.Blocked, Flagged: legacyDecision.Flagged,
			Message: legacyDecision.Message, StatusCode: legacyDecision.StatusCode,
			ErrorCode: "content_policy_violation", Action: legacyDecision.Action,
		}
		if legacyDecision.Blocked {
			decision.Kind, decision.HTTPStatus, decision.ErrorCode, decision.ClientMessage, decision.AllowNextStage = securityaudit.DecisionBlock, contentModerationStatus(legacyDecision), "content_policy_violation", legacyDecision.Message, false
		}
		if decision.AllowNextStage && cacheCompletion {
			c.Set(securityAuditCompletedContextKey, true)
		}
		return &decision
	}
	request := buildSecurityAuditRequestFromLegacy(apiKey, legacyInput, body, stage)
	setSessionModerationRequest(c, &request)
	request.AccountID = legacyInput.AccountID
	request.SkipLegacy = deferredLegacy
	if isSecurityAuditWebSocketStage(request.Stage) {
		if turnNo, ok := securityAuditWSTurn(c); ok {
			bodyHash := sha256.Sum256(body)
			if cached, exists := c.Get(securityAuditWSDedupeContextKey); exists {
				if entry, ok := cached.(securityAuditWSDedupeEntry); ok &&
					entry.stage == request.Stage && entry.turn == turnNo && entry.bodyHash == bodyHash {
					decision := entry.decision
					logSecurityAuditDone(reqLog, request, decision, true)
					return &decision
				}
			}
			logSecurityAuditStart(reqLog, request, len(body), false)
			decision := coordinator.Check(c.Request.Context(), request)
			storeSessionModerationAnnotation(c, request.Stage, decision)
			if decision.Kind == securityaudit.DecisionAllow {
				c.Set(securityAuditWSDedupeContextKey, securityAuditWSDedupeEntry{
					stage: request.Stage, turn: turnNo, bodyHash: bodyHash, decision: decision,
				})
			}
			logSecurityAuditDone(reqLog, request, decision, false)
			return &decision
		}
	}
	logSecurityAuditStart(reqLog, request, len(body), false)
	decision := coordinator.Check(c.Request.Context(), request)
	storeSessionModerationAnnotation(c, request.Stage, decision)
	if decision.AllowNextStage && cacheCompletion {
		c.Set(securityAuditCompletedContextKey, true)
	}
	logSecurityAuditDone(reqLog, request, decision, false)
	return &decision
}

func setSessionModerationRequest(c *gin.Context, request *securityaudit.Request) {
	path := c.Request.URL.Path
	switch path {
	case "/v1/chat/completions", "/v1/messages", "/v1/responses":
	default:
		return
	}
	if c.Request.Method != http.MethodPost && !isSecurityAuditWebSocketStage(request.Stage) {
		return
	}
	request.SessionModerationPath = path
	for _, header := range []string{"X-Session-Id", "Session-Id", "X-Session-Affinity", "X-Claude-Code-Session-Id", "X-Deepseek-Harness-Session-Id", "X-Conversation-Id"} {
		if value := strings.TrimSpace(c.Request.Header.Get(header)); value != "" {
			request.SessionHeaders = http.Header{http.CanonicalHeaderKey(header): []string{value}}
			break
		}
	}
}

func logSecurityAuditStart(reqLog *zap.Logger, request securityaudit.Request, bodyBytes int, cached bool) {
	if reqLog == nil {
		return
	}
	reqLog.Info("security_audit.gateway_check_start",
		zap.String("request_id", request.RequestID), zap.Int64("user_id", request.UserID),
		zap.Int64("api_key_id", request.APIKeyID), zap.Int64p("group_id", request.GroupID),
		zap.String("endpoint", request.Endpoint), zap.String("provider", request.Provider),
		zap.String("protocol", request.Protocol), zap.String("model", request.Model), zap.String("stage", request.Stage),
		zap.Int("body_bytes", bodyBytes), zap.Bool("cached", cached))
}

func logSecurityAuditDone(reqLog *zap.Logger, request securityaudit.Request, decision securityaudit.Decision, cached bool) {
	if reqLog == nil {
		return
	}
	reqLog.Info("security_audit.gateway_check_done",
		zap.String("request_id", request.RequestID), zap.String("decision", string(decision.Kind)),
		zap.String("error_code", decision.ErrorCode), zap.Bool("allow_next_stage", decision.AllowNextStage),
		zap.String("stage", request.Stage), zap.Bool("cached", cached))
}

func securityAuditWSTurn(c *gin.Context) (int, bool) {
	turn, exists := c.Get(securityAuditWSTurnContextKey)
	if !exists {
		return 0, false
	}
	turnNo, ok := turn.(int)
	return turnNo, ok
}

func buildSecurityAuditRequestFromLegacy(apiKey *service.APIKey, legacy service.ContentModerationCheckInput, body []byte, stage string) securityaudit.Request {
	request := securityaudit.Request{
		RequestID: legacy.RequestID, AccountID: legacy.AccountID, UserID: legacy.UserID, UserEmail: legacy.UserEmail,
		APIKeyID: legacy.APIKeyID, APIKeyName: legacy.APIKeyName, GroupID: cloneSecurityAuditGroupID(legacy.GroupID),
		GroupName: legacy.GroupName, Provider: legacy.Provider, Endpoint: legacy.Endpoint,
		Protocol: legacy.Protocol, Model: legacy.Model, Body: body, Stage: strings.TrimSpace(stage),
	}
	if apiKey != nil && apiKey.User != nil {
		request.Username = apiKey.User.Username
		if request.UserEmail == "" {
			request.UserEmail = apiKey.User.Email
		}
	}
	if request.Stage == "" {
		request.Stage = "http"
	}
	return request
}

func securityAuditStatus(decision *securityaudit.Decision) int {
	if decision == nil || decision.HTTPStatus < 400 || decision.HTTPStatus > 599 {
		return http.StatusForbidden
	}
	return decision.HTTPStatus
}

func securityAuditErrorCode(decision *securityaudit.Decision) string {
	if decision == nil || strings.TrimSpace(decision.ErrorCode) == "" {
		return "content_policy_violation"
	}
	return decision.ErrorCode
}

func securityAuditMessage(decision *securityaudit.Decision) string {
	if decision == nil {
		return "Request blocked by content policy"
	}
	if decision.Legacy != nil && decision.Legacy.Blocked && strings.TrimSpace(decision.Legacy.Message) != "" {
		return decision.Legacy.Message
	}
	if strings.TrimSpace(decision.ClientMessage) != "" {
		return decision.ClientMessage
	}
	return "Request blocked by content policy"
}

func cloneSecurityAuditGroupID(value *int64) *int64 {
	if value == nil {
		return nil
	}
	cloned := *value
	return &cloned
}

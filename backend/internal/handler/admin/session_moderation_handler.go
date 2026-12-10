package admin

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	pluginv1 "github.com/Wei-Shaw/sub2api/pkg/pluginapi/v1"
	"github.com/gin-gonic/gin"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (h *PluginHandler) UserModerationNotification(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	subject, ok := middleware.GetAuthSubjectFromContext(c)
	if !ok || subject.UserID <= 0 {
		response.Forbidden(c, "需要登录")
		return
	}
	var update *service.ModerationNotificationPreference
	if c.Request.Method == http.MethodPut {
		decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 8<<10))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&update); err != nil || update == nil || decoder.Decode(new(json.RawMessage)) != io.EOF {
			response.BadRequest(c, "无效的通知配置")
			return
		}
		middleware.SetAuditAction(c, "user.session_moderation.notification")
	}
	result, err := h.manager.UserModerationNotification(c.Request.Context(), subject.UserID, update)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, result)
}

func (h *PluginHandler) SessionModeration(operation string) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		ctx := c.Request.Context()
		root := c.GetString("auth_method") == "jwt"
		principal := adminaccess.FromContext(ctx)
		permission := "session_moderation.view"
		switch operation {
		case "settings", "config", "test", "prompt_preview", "tokens":
			if !root {
				response.Forbidden(c, "需要管理员登录")
				return
			}
		case "unblock":
			permission = "session_moderation.unblock"
		}
		if principal != nil && !principal.Policy.FullAccess && !slices.Contains(principal.Policy.GlobalPermissions, permission) {
			response.Forbidden(c, "缺少会话审核权限")
			return
		}
		excerpts := root || (principal != nil && slices.Contains(principal.Policy.GlobalPermissions, "session_moderation.view_excerpts"))
		if operation == "tokens" {
			subject, ok := middleware.GetAuthSubjectFromContext(c)
			if !ok || subject.UserID <= 0 {
				response.Forbidden(c, "需要管理员登录")
				return
			}
			keys, err := h.manager.SessionModerationTokens(ctx, subject.UserID)
			if err != nil {
				response.ErrorFrom(c, err)
				return
			}
			response.Success(c, keys)
			return
		}
		id, err := h.manager.SessionModerationID(ctx)
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		payload := json.RawMessage(`{}`)
		if c.Request.Method == http.MethodGet {
			switch operation {
			case "records":
				var query struct {
					UserID     int64  `form:"user_id" json:"user_id"`
					SessionKey string `form:"session_key" json:"session_key"`
					Category   string `form:"category" json:"category"`
					Action     string `form:"action" json:"action"`
					Severity   string `form:"severity" json:"severity"`
					From       int64  `form:"from" json:"from"`
					To         int64  `form:"to" json:"to"`
					Page       int    `form:"page" json:"page"`
					PageSize   int    `form:"page_size" json:"page_size"`
				}
				query.Page, query.PageSize = 1, 25
				if err := c.ShouldBindQuery(&query); err != nil {
					response.BadRequest(c, "无效的记录筛选条件")
					return
				}
				payload, _ = json.Marshal(query)
			case "summary":
				var query struct {
					Days int `form:"days" json:"days"`
				}
				query.Days = 7
				if err := c.ShouldBindQuery(&query); err != nil {
					response.BadRequest(c, "无效的统计日期范围")
					return
				}
				payload, _ = json.Marshal(query)
			}
		} else {
			decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 512<<10))
			if err := decoder.Decode(&payload); err != nil || decoder.Decode(new(json.RawMessage)) != io.EOF {
				response.BadRequest(c, "请求需要一个有效的 JSON 对象")
				return
			}
			middleware.SetAuditAction(c, "admin.session_moderation."+operation)
		}
		if operation == "settings" {
			saved, err := h.manager.SaveConfig(ctx, id, payload)
			if err != nil {
				response.BadRequest(c, err.Error())
				return
			}
			var fields map[string]json.RawMessage
			_ = json.Unmarshal(payload, &fields)
			names := make([]string, 0, len(fields))
			for field := range fields {
				names = append(names, field)
			}
			slices.Sort(names)
			middleware.SetAuditExtra(c, map[string]any{"settings_fields": strings.Join(names, ",")})
			response.Success(c, saved)
			return
		}
		result, err := h.manager.SessionModerationAdmin(ctx, id, pluginv1.ModerationAdminRequest{
			Operation: operation, Payload: payload, Root: root, Excerpts: excerpts,
		})
		if err != nil {
			switch status.Code(err) {
			case codes.InvalidArgument, codes.FailedPrecondition:
				response.BadRequest(c, status.Convert(err).Message())
			case codes.PermissionDenied:
				response.Forbidden(c, "缺少会话审核权限")
			case codes.Unavailable:
				response.Error(c, http.StatusServiceUnavailable, status.Convert(err).Message())
			default:
				response.InternalError(c, "会话审核插件暂时无法处理请求")
			}
			return
		}
		response.Success(c, result)
	}
}

package pluginv1

import (
	"context"
	"encoding/json"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

const SessionModerationCapability = "gateway.session_moderation.v1"
const SessionModerationPluginID = "sub2api.session-moderation"

type ModerationRequest struct {
	UserID, TokenID, GroupID                           int64
	Username, TokenName, Group, Model, Path, RequestID string
	SessionKey, Excerpt                                string
	Priority                                           bool
}

type ModerationDecision struct {
	Block      bool            `json:"block"`
	Message    string          `json:"message,omitempty"`
	Annotation json.RawMessage `json:"annotation,omitempty"`
}

type ModerationAdminRequest struct {
	Operation string          `json:"operation"`
	Payload   json.RawMessage `json:"payload"`
	Root      bool            `json:"root"`
	Excerpts  bool            `json:"excerpts"`
}

type ModerationNotification struct {
	UserID  int64  `json:"user_id"`
	Subject string `json:"subject"`
	Text    string `json:"text"`
}

type ModerationCredential struct {
	BaseURL string `json:"base_url"`
	Key     string `json:"key"`
}

// The optional service uses protobuf BytesValue envelopes. The versioned JSON
// payload is independent of the existing transport plugin contract.
type ModerationServer interface {
	Check(context.Context, ModerationRequest) (ModerationDecision, error)
	Admin(context.Context, ModerationAdminRequest) (any, error)
}

type ModerationHostServer interface {
	ModerationCredential(context.Context, int64) (ModerationCredential, error)
	ModerationNotify(context.Context, ModerationNotification) (struct{}, error)
}

const moderationService = "sub2api.plugin.v1.SessionModeration"
const moderationHostService = "sub2api.plugin.v1.SessionModerationHost"

func registerModeration(server *grpc.Server, impl ModerationServer) {
	server.RegisterService(&grpc.ServiceDesc{
		ServiceName: moderationService,
		HandlerType: (*ModerationServer)(nil),
		Methods: []grpc.MethodDesc{
			jsonMethod(moderationService, "Check", impl.Check),
			jsonMethod(moderationService, "Admin", impl.Admin),
		},
	}, impl)
}

func RegisterModerationHost(server *grpc.Server, impl ModerationHostServer) {
	server.RegisterService(&grpc.ServiceDesc{
		ServiceName: moderationHostService,
		HandlerType: (*ModerationHostServer)(nil),
		Methods: []grpc.MethodDesc{
			jsonMethod(moderationHostService, "Credential", impl.ModerationCredential),
			jsonMethod(moderationHostService, "Notify", impl.ModerationNotify),
		},
	}, impl)
}

func (c *TransportClient) CheckModeration(ctx context.Context, request ModerationRequest) (ModerationDecision, error) {
	return callJSON[ModerationDecision](ctx, c.conn, moderationService, "Check", request)
}

func (c *TransportClient) ModerationAdmin(ctx context.Context, request ModerationAdminRequest) (json.RawMessage, error) {
	return callJSON[json.RawMessage](ctx, c.conn, moderationService, "Admin", request)
}

func ResolveModerationCredential(ctx context.Context, conn grpc.ClientConnInterface, id int64) (ModerationCredential, error) {
	return callJSON[ModerationCredential](ctx, conn, moderationHostService, "Credential", id)
}

func SendModerationNotification(ctx context.Context, conn grpc.ClientConnInterface, notification ModerationNotification) error {
	_, err := callJSON[struct{}](ctx, conn, moderationHostService, "Notify", notification)
	return err
}

func callJSON[T any](ctx context.Context, conn grpc.ClientConnInterface, service, method string, request any) (T, error) {
	var result T
	data, err := json.Marshal(request)
	if err != nil {
		return result, err
	}
	var response wrapperspb.BytesValue
	if err := conn.Invoke(ctx, "/"+service+"/"+method, wrapperspb.Bytes(data), &response); err != nil {
		return result, err
	}
	return result, json.Unmarshal(response.Value, &result)
}

func jsonMethod[In, Out any](service, name string, fn func(context.Context, In) (Out, error)) grpc.MethodDesc {
	return grpc.MethodDesc{MethodName: name, Handler: func(server any, ctx context.Context, decode func(any) error, interceptor grpc.UnaryServerInterceptor) (any, error) {
		var envelope wrapperspb.BytesValue
		if err := decode(&envelope); err != nil {
			return nil, err
		}
		handler := func(ctx context.Context, message any) (any, error) {
			var request In
			if err := json.Unmarshal(message.(*wrapperspb.BytesValue).Value, &request); err != nil {
				return nil, status.Error(codes.InvalidArgument, "invalid moderation request")
			}
			response, err := fn(ctx, request)
			if err != nil {
				return nil, err
			}
			data, err := json.Marshal(response)
			return wrapperspb.Bytes(data), err
		}
		if interceptor == nil {
			return handler(ctx, &envelope)
		}
		return interceptor(ctx, &envelope, &grpc.UnaryServerInfo{Server: server, FullMethod: "/" + service + "/" + name}, handler)
	}}
}

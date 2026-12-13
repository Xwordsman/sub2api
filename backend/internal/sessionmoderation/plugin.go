package sessionmoderation

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/sessionmoderation/input"
	pluginv1 "github.com/Wei-Shaw/sub2api/pkg/pluginapi/v1"
	hcplugin "github.com/hashicorp/go-plugin"
	"github.com/redis/go-redis/v9"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const PluginID = pluginv1.SessionModerationPluginID
const PluginVersion = "1.0.2"

type Plugin struct {
	pluginv1.UnimplementedTransportPluginServer
	mu      sync.RWMutex
	engine  *engine
	broker  *hcplugin.GRPCBroker
	host    *grpc.ClientConn
	dataDir string
}

func NewPlugin() *Plugin { return &Plugin{dataDir: os.Getenv("SUB2API_MODERATION_DATA_DIR")} }

func (p *Plugin) SetHostBroker(broker *hcplugin.GRPCBroker) { p.broker = broker }

func (p *Plugin) InitHostServices(_ context.Context, request *pluginv1.InitHostServicesRequest) (*pluginv1.InitHostServicesResponse, error) {
	if p.broker == nil {
		return &pluginv1.InitHostServicesResponse{}, nil
	}
	conn, err := p.broker.Dial(request.HostServiceId)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.host != nil {
		_ = p.host.Close()
	}
	p.host = conn
	return &pluginv1.InitHostServicesResponse{Ready: true}, nil
}

func (p *Plugin) GetInfo(context.Context, *pluginv1.GetInfoRequest) (*pluginv1.GetInfoResponse, error) {
	return &pluginv1.GetInfoResponse{PluginId: PluginID, PluginVersion: PluginVersion, ProtocolVersion: pluginv1.ProtocolVersion,
		TransportApiVersion: pluginv1.TransportAPIVersion, Capabilities: []string{pluginv1.SessionModerationCapability}}, nil
}

func (p *Plugin) Health(context.Context, *pluginv1.HealthRequest) (*pluginv1.HealthResponse, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	response := &pluginv1.HealthResponse{Healthy: true}
	if p.engine != nil {
		data, _ := json.Marshal(p.engine.stats(false))
		response.StatusJson = string(data)
	}
	return response, nil
}

func (p *Plugin) ValidateConfig(_ context.Context, request *pluginv1.ValidateConfigRequest) (*pluginv1.ValidateConfigResponse, error) {
	cfg, err := DecodeConfig(request.ConfigJson)
	if err != nil {
		return &pluginv1.ValidateConfigResponse{Message: err.Error()}, nil
	}
	if cfg.RedisURL != "" {
		if _, err := redis.ParseURL(cfg.RedisURL); err != nil {
			return &pluginv1.ValidateConfigResponse{Message: "invalid Redis URL"}, nil
		}
	}
	data, err := json.Marshal(cfg)
	return &pluginv1.ValidateConfigResponse{Valid: true, NormalizedConfigJson: data}, err
}

func (p *Plugin) ApplyConfig(ctx context.Context, request *pluginv1.ApplyConfigRequest) (*pluginv1.ApplyConfigResponse, error) {
	cfg, err := DecodeConfig(request.ConfigJson)
	if err != nil {
		return &pluginv1.ApplyConfigResponse{Message: err.Error()}, nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	old := p.engine
	if old != nil {
		old.mu.Lock()
		oldCfg := old.cfg
		old.mu.Unlock()
		if cfg.RedisURL == oldCfg.RedisURL && cfg.DatabaseDriver == oldCfg.DatabaseDriver && cfg.DatabaseDSN == oldCfg.DatabaseDSN {
			old.configure(cfg)
			return &pluginv1.ApplyConfigResponse{Applied: true}, nil
		}
	}
	var client *redis.Client
	redisURL := cfg.RedisURL
	if redisURL == "" {
		redisURL = os.Getenv("SUB2API_MODERATION_REDIS_URL")
	}
	if redisURL != "" {
		options, err := redis.ParseURL(redisURL)
		if err != nil {
			return &pluginv1.ApplyConfigResponse{Message: "invalid Redis URL"}, nil
		}
		options.ContextTimeoutEnabled = true
		client = redis.NewClient(options)
		if err := client.Ping(ctx).Err(); err != nil {
			_ = client.Close()
			return &pluginv1.ApplyConfigResponse{Message: "could not connect to Redis"}, nil
		}
	}
	if p.dataDir == "" && cfg.DatabaseDriver == "sqlite" && cfg.DatabaseDSN == "" {
		return &pluginv1.ApplyConfigResponse{Message: "plugin data directory unavailable"}, nil
	}
	records, err := openRecords(ctx, cfg, filepath.Join(p.dataDir, "records.sqlite"))
	if err != nil {
		if client != nil {
			_ = client.Close()
		}
		return &pluginv1.ApplyConfigResponse{Message: err.Error()}, nil
	}
	host := p.host
	reviewer := Reviewer{Credential: func(ctx context.Context, id int64) (string, string, error) {
		if host == nil {
			return "", "", errors.New("host service unavailable")
		}
		credential, err := pluginv1.ResolveModerationCredential(ctx, host, id)
		return credential.BaseURL, credential.Key, err
	}}
	p.engine = newEngine(cfg, newStateStore(client), records, reviewer, func(ctx context.Context, notification pluginv1.ModerationNotification) error {
		if host == nil {
			return errors.New("host service unavailable")
		}
		return pluginv1.SendModerationNotification(ctx, host, notification)
	})
	p.engine.startRetention()
	if old != nil {
		old.close()
	}
	return &pluginv1.ApplyConfigResponse{Applied: true}, nil
}

func (p *Plugin) TestConfig(ctx context.Context, _ *pluginv1.TestConfigRequest) (*pluginv1.TestConfigResponse, error) {
	result, err := p.Admin(ctx, pluginv1.ModerationAdminRequest{Operation: "test", Root: true, Payload: json.RawMessage(`{"text":"你好，请帮我整理项目文档。"}`)})
	if err != nil {
		return &pluginv1.TestConfigResponse{Message: status.Convert(err).Message()}, nil
	}
	verdict := result.(Verdict)
	raw, _ := json.Marshal(verdict)
	return &pluginv1.TestConfigResponse{Success: true, Message: "审核器可用", LatencyMs: verdict.LatencyMS, StatusJson: string(raw)}, nil
}

func (p *Plugin) Check(ctx context.Context, request pluginv1.ModerationRequest) (pluginv1.ModerationDecision, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.engine == nil {
		return pluginv1.ModerationDecision{}, nil
	}
	return p.engine.check(ctx, request), nil
}

func (p *Plugin) Admin(ctx context.Context, request pluginv1.ModerationAdminRequest) (any, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.engine == nil {
		return nil, status.Error(codes.Unavailable, "moderation configuration unavailable")
	}
	e := p.engine
	decode := func(target any) bool { return json.Unmarshal(request.Payload, target) == nil }
	switch request.Operation {
	case "config":
		if !request.Root {
			return nil, status.Error(codes.PermissionDenied, "root permission required")
		}
		e.mu.Lock()
		defer e.mu.Unlock()
		return e.cfg, nil
	case "stats":
		return e.stats(request.Root), nil
	case "summary":
		var query struct{ Days int }
		if !decode(&query) || query.Days < 1 || query.Days > 30 {
			break
		}
		return e.summary(ctx, query.Days, request.Root)
	case "records":
		var filter Filter
		if !decode(&filter) {
			break
		}
		page, err := e.records.list(ctx, filter, request.Root, request.Excerpts)
		if err != nil {
			return nil, status.Error(codes.Internal, "could not read moderation records")
		}
		for i := range page.Items {
			item := &page.Items[i]
			state, err := e.state.read(ctx, item.SessionKey)
			if err != nil {
				return nil, status.Error(codes.Unavailable, "could not read session block status")
			}
			now := time.Now().UnixMilli()
			if state.Blocked > now {
				item.BlockedUntilMS, item.SessionBlocked = state.Blocked, true
			} else if state.ReleasedUntil > now {
				item.SessionReleased = true
			}
		}
		return page, nil
	case "users":
		return e.records.users(ctx, request.Root)
	case "unblock":
		var query struct {
			SessionKey     string `json:"session_key"`
			BlockedUntilMS *int64 `json:"blocked_until_ms"`
		}
		if !decode(&query) || !sessionKeyPattern.MatchString(query.SessionKey) {
			break
		}
		var released bool
		err := e.state.update(ctx, query.SessionKey, func(s *sessionState, now int64) {
			released = s.Blocked > now && (query.BlockedUntilMS == nil || *query.BlockedUntilMS == s.Blocked)
			if !released {
				return
			}
			s.ReleasedUntil = s.Blocked
			s.Blocked, s.Violations, s.ViolationTTL, s.Reserved, s.Due = 0, 0, 0, 0, 0
			s.HasFinding, s.Streak, s.Verdict, s.VerdictTTL = false, 0, "", 0
			s.Applied = s.Count
		})
		return map[string]bool{"unblocked": released && err == nil}, err
	case "prompt_preview", "test":
		if !request.Root {
			return nil, status.Error(codes.PermissionDenied, "root permission required")
		}
		if request.Operation == "prompt_preview" {
			cfg, err := DecodeConfig(request.Payload)
			if err != nil {
				return nil, status.Error(codes.InvalidArgument, err.Error())
			}
			return map[string]string{"prompt": Prompt(cfg)}, nil
		}
		var sample struct{ Text string }
		if !decode(&sample) || strings.TrimSpace(sample.Text) == "" || len(sample.Text) > 400_000 {
			break
		}
		return e.test(ctx, sample.Text)
	}
	return nil, status.Error(codes.InvalidArgument, "invalid moderation operation or payload")
}

var sessionKeyPattern = regexp.MustCompile(`^[1-9][0-9]{0,18}:[sp]:[0-9a-f]{24}$`)

func (e *engine) test(ctx context.Context, text string) (Verdict, error) {
	e.mu.Lock()
	cfg := e.cfg
	e.mu.Unlock()
	if !cfg.Configured() {
		return Verdict{}, status.Error(codes.FailedPrecondition, "moderator is not configured")
	}
	verdict, err := e.client.Review(ctx, cfg, input.Limit(text, cfg.MaxContextChars))
	if err != nil {
		return Verdict{}, status.Error(codes.Unavailable, err.Error())
	}
	e.mu.Lock()
	if sameReviewer(e.cfg, cfg) {
		e.breaker.result(time.Now(), nil)
	}
	e.mu.Unlock()
	return verdict.policy(cfg), nil
}

func (e *engine) stats(root bool) map[string]any {
	e.mu.Lock()
	defer e.mu.Unlock()
	counts := map[string]int64{}
	for _, name := range []string{"checked", "violations", "errors", "skipped", "allowed", "blocked_requests", "record_errors", "notification_errors"} {
		counts[name] = e.counts[name]
	}
	if root {
		counts["below_threshold"] = e.counts["below_threshold"]
		counts["violations"] += e.counts["observed"]
	}
	return map[string]any{"counts": counts, "queue_depth": len(e.pending), "workers": e.workers, "breaker": e.breaker,
		"configured": e.cfg.Configured(), "has_api_key": e.cfg.APIKey != "", "enabled": e.cfg.Enabled}
}

func (e *engine) summary(ctx context.Context, days int, root bool) ([]map[string]any, error) {
	rows := make([]map[string]any, 0, days)
	for offset := days - 1; offset >= 0; offset-- {
		day := time.Now().UTC().AddDate(0, 0, -offset).Format(time.DateOnly)
		counts, err := e.state.dailySnapshot(ctx, day)
		if err != nil {
			return nil, status.Error(codes.Unavailable, "could not read moderation statistics")
		}
		categories, actions := map[string]int64{}, map[string]int64{}
		metrics := map[string]int64{}
		for key, value := range counts {
			if strings.HasPrefix(key, "root:") {
				if !root {
					continue
				}
				key = strings.TrimPrefix(key, "root:")
			}
			switch {
			case strings.HasPrefix(key, "category:"):
				categories[strings.TrimPrefix(key, "category:")] += value
			case strings.HasPrefix(key, "action:"):
				actions[strings.TrimPrefix(key, "action:")] += value
			case !strings.Contains(key, ":") && (root || (key != "below_threshold" && key != "observed")):
				metrics[key] += value
			}
		}
		if root {
			metrics["violations"] += metrics["observed"]
		}
		rows = append(rows, map[string]any{"day": day, "counts": metrics, "categories": categories, "actions": actions,
			"request_violation_rate": rate(metrics["violations"], metrics["checked"]),
			"session_violation_rate": rate(metrics["sessions_flagged"], metrics["sessions_checked"])})
	}
	return rows, nil
}

func rate(n, denominator int64) float64 {
	if denominator <= 0 {
		return 0
	}
	return min(float64(n)/float64(denominator), 1)
}

func (e *engine) startRetention() {
	e.work.Add(1)
	go func() {
		defer e.work.Done()
		timer := time.NewTimer(0)
		defer timer.Stop()
		for {
			select {
			case <-e.ctx.Done():
				return
			case <-timer.C:
			}
			ctx, cancel := context.WithTimeout(e.ctx, 20*time.Second)
			leader := true
			if e.state.redis != nil {
				leader, _ = e.state.redis.SetNX(ctx, statePrefix+"retention", "1", 6*time.Hour).Result()
			}
			if leader {
				e.mu.Lock()
				cutoff := time.Now().AddDate(0, 0, -e.cfg.RetentionDays)
				e.mu.Unlock()
				if err := e.records.retain(ctx, cutoff); err != nil {
					e.count("record_errors")
				}
			}
			cancel()
			timer.Reset(6 * time.Hour)
		}
	}()
}

func (e *engine) close() {
	e.mu.Lock()
	e.cancel()
	e.mu.Unlock()
	e.work.Wait()
	if e.records != nil {
		e.records.close()
	}
	if e.state.redis != nil {
		_ = e.state.redis.Close()
	}
}

package sessionmoderation

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/sessionmoderation/input"
	pluginv1 "github.com/Wei-Shaw/sub2api/pkg/pluginapi/v1"
)

const ErrorCodeBlocked = "session_moderation_blocked"

type job struct {
	request pluginv1.ModerationRequest
	session string
	excerpt string
	count   int64
	window  int64
	urgent  bool
	cfg     Config
}

type engine struct {
	state   *stateStore
	records *recordStore
	client  Reviewer
	notify  func(context.Context, pluginv1.ModerationNotification) error
	ctx     context.Context
	cancel  context.CancelFunc
	mu      sync.Mutex
	cfg     Config
	urgent  list.List
	routine list.List
	pending map[string]*list.Element
	active  map[string]struct{}
	workers int
	counts  map[string]int64
	breaker breaker
	work    sync.WaitGroup
}

type breaker struct {
	Failures int       `json:"consecutive_failures"`
	Until    time.Time `json:"paused_until"`
	Error    string    `json:"last_error"`
}

func (b *breaker) result(now time.Time, err error) {
	if err == nil {
		*b = breaker{}
		return
	}
	b.Failures++
	delay := min(5*time.Second<<min(b.Failures-1, 6), 5*time.Minute)
	var status HTTPStatusError
	if errors.As(err, &status) && status == 429 {
		delay = max(delay, 30*time.Second)
	}
	b.Until, b.Error = now.Add(delay), err.Error()
}

func newEngine(cfg Config, store *stateStore, records *recordStore, reviewer Reviewer, notify func(context.Context, pluginv1.ModerationNotification) error) *engine {
	ctx, cancel := context.WithCancel(context.Background())
	return &engine{cfg: cfg, state: store, records: records, client: reviewer, notify: notify, ctx: ctx, cancel: cancel,
		pending: make(map[string]*list.Element), active: make(map[string]struct{}), counts: make(map[string]int64)}
}

func (e *engine) configure(cfg Config) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if cfg.APIKey != e.cfg.APIKey || cfg.InternalTokenID != e.cfg.InternalTokenID || cfg.model() != e.cfg.model() || cfg.endpoint() != e.cfg.endpoint() || cfg.APIBaseURL != e.cfg.APIBaseURL || cfg.source() != e.cfg.source() {
		e.breaker = breaker{}
	}
	e.cfg = cfg
	// Pending excerpts were collected under the previous policy and reviewer.
	// A worker releases their reservation without sending them after a save.
	e.kickLocked()
}

func (e *engine) check(ctx context.Context, request pluginv1.ModerationRequest) pluginv1.ModerationDecision {
	e.mu.Lock()
	cfg, paused := e.cfg, time.Now().Before(e.breaker.Until)
	e.mu.Unlock()
	if !cfg.Enabled || !cfg.Configured() || request.UserID <= 0 ||
		slices.Contains(cfg.ExemptUserIDs, request.UserID) ||
		(cfg.source() == "internal" && request.TokenID == cfg.InternalTokenID) ||
		(len(cfg.Groups) != 0 && !slices.Contains(cfg.Groups, request.Group) && !slices.Contains(cfg.Groups, strconv.FormatInt(request.GroupID, 10))) {
		return pluginv1.ModerationDecision{}
	}
	switch request.Path {
	case "/v1/chat/completions", "/v1/messages", "/v1/responses":
	default:
		return pluginv1.ModerationDecision{}
	}
	session := request.SessionKey
	if session == "" {
		return pluginv1.ModerationDecision{}
	}
	priority := request.Priority
	var next job
	var blocked bool
	stateCtx, cancel := context.WithTimeout(ctx, 90*time.Millisecond)
	err := e.state.update(stateCtx, session, func(s *sessionState, now int64) {
		blocked = s.Blocked > now
		if blocked {
			return
		}
		s.Count++
		next.count = s.Count
		next.window = s.Window
		due := s.Due
		if due == 0 && s.Count == 1 {
			due = int64(cfg.CheckEvery)
		}
		if paused || (!priority && s.Count < due) {
			next.count = 0
			// Persist the first due point so concurrent increments see it.
			s.Due = due
			return
		}
		next.urgent = priority || s.Streak == 0 || s.HasFinding
		s.Due, s.Reserved = s.Count+int64(cfg.CheckEvery), s.Count
	})
	cancel()
	if err != nil {
		return pluginv1.ModerationDecision{}
	}
	if blocked {
		e.count("blocked_requests")
		return blockDecision(cfg, request.RequestID)
	}
	if next.count == 0 {
		return pluginv1.ModerationDecision{}
	}
	next.excerpt = input.Limit(request.Excerpt, cfg.MaxContextChars)
	request.Excerpt = ""
	next.session, next.request, next.cfg = session, request, cfg
	if next.excerpt == "" {
		e.updateDue(ctx, next, next.count+int64(cfg.CheckEvery))
		return pluginv1.ModerationDecision{}
	}
	if cfg.Synchronous {
		e.mu.Lock()
		_, active := e.active[session]
		canRun := !active && len(e.active) < e.cfg.Concurrency && e.ctx.Err() == nil
		if canRun {
			e.active[session] = struct{}{}
			e.work.Add(1)
		}
		e.mu.Unlock()
		if canRun {
			defer e.work.Done()
			defer e.finish(session)
			return e.execute(ctx, next)
		}
		e.skip(ctx, next, next.count+1)
		return pluginv1.ModerationDecision{}
	}
	accepted, dropped := e.enqueue(next)
	if dropped != nil {
		e.skip(ctx, *dropped, 0)
	}
	if !accepted {
		e.skip(ctx, next, next.count+1)
	}
	return pluginv1.ModerationDecision{}
}

func (e *engine) enqueue(next job) (bool, *job) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.ctx.Err() != nil {
		return false, nil
	}
	if entry := e.pending[next.session]; entry != nil {
		old := entry.Value.(job)
		if old.count < next.count {
			next.urgent = old.urgent
			entry.Value = next
		}
		return true, nil
	}
	var dropped *job
	if len(e.pending) >= e.cfg.QueueSize {
		entry := e.routine.Front()
		if !next.urgent || entry == nil {
			return false, nil
		}
		value := e.routine.Remove(entry).(job)
		delete(e.pending, value.session)
		dropped = &value
	}
	if next.urgent {
		e.pending[next.session] = e.urgent.PushBack(next)
	} else {
		e.pending[next.session] = e.routine.PushBack(next)
	}
	e.kickLocked()
	return true, dropped
}

func (e *engine) kickLocked() {
	for e.workers < min(e.cfg.Concurrency, len(e.pending)) && e.ctx.Err() == nil {
		e.workers++
		e.work.Add(1)
		go e.worker()
	}
}

func (e *engine) worker() {
	defer e.work.Done()
	for {
		e.mu.Lock()
		next, ok := e.takeLocked()
		if !ok {
			e.workers--
			e.mu.Unlock()
			return
		}
		e.mu.Unlock()
		e.execute(e.ctx, next)
		e.finish(next.session)
	}
}

func (e *engine) takeLocked() (job, bool) {
	if len(e.active) >= e.cfg.Concurrency || e.workers > e.cfg.Concurrency || e.ctx.Err() != nil {
		return job{}, false
	}
	for _, queue := range []*list.List{&e.urgent, &e.routine} {
		for entry := queue.Front(); entry != nil; entry = entry.Next() {
			next := entry.Value.(job)
			if _, active := e.active[next.session]; active {
				continue
			}
			queue.Remove(entry)
			delete(e.pending, next.session)
			e.active[next.session] = struct{}{}
			return next, true
		}
	}
	return job{}, false
}

func (e *engine) finish(session string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.active, session)
	e.kickLocked()
}

func (e *engine) execute(ctx context.Context, next job) (decision pluginv1.ModerationDecision) {
	defer func() {
		if recover() != nil {
			e.reviewError(ctx, next, errors.New("moderator execution failed"))
			decision = pluginv1.ModerationDecision{}
		}
	}()
	e.mu.Lock()
	cfg, paused := e.cfg, time.Now().Before(e.breaker.Until)
	e.mu.Unlock()
	if paused || !cfg.Enabled || !cfg.Configured() || !sameReviewer(cfg, next.cfg) {
		e.updateDue(ctx, next, 0)
		return decision
	}
	if state, _ := e.state.read(ctx, next.session); state.Blocked > time.Now().UnixMilli() {
		return decision
	}
	verdict, err := e.client.Review(ctx, cfg, next.excerpt)
	if err != nil {
		e.reviewError(ctx, next, err)
		return decision
	}
	e.mu.Lock()
	stillCurrent := e.cfg.Enabled && sameReviewer(e.cfg, cfg)
	if stillCurrent {
		e.breaker.result(time.Now(), nil)
		cfg = e.cfg
	}
	e.mu.Unlock()
	if !stillCurrent || e.ctx.Err() != nil {
		e.updateDue(ctx, next, 0)
		return decision
	}
	verdict = verdict.policy(cfg)
	var fingerprint string
	if verdict.Enforced && (cfg.Action == "block" || cfg.Action == "block_after") {
		fingerprint = findingFingerprint(verdict, next.excerpt)
	}
	original := verdict
	var blocked, persisted bool
	var violations int64
	stateCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 250*time.Millisecond)
	err = e.state.update(stateCtx, next.session, func(s *sessionState, now int64) {
		persisted = s.Window == next.window && s.Applied < next.count && s.Blocked <= now
		blocked, violations = false, 0
		if !persisted {
			return
		}
		// Redis WATCH can retry this callback with a different release decision.
		verdict = original
		if fingerprint != "" && s.ReleasedUntil > now && s.BlockFingerprint == fingerprint {
			verdict.Enforced = false
			verdict.Reason = "管理员已解除相同摘录的封禁。本次仅观察。" + verdict.Reason
		}
		s.Applied = next.count
		data, _ := json.Marshal(verdict)
		s.Verdict, s.VerdictTTL = string(data), now+time.Hour.Milliseconds()
		var due int64
		if verdict.Violation && !verdict.Allowed {
			s.Streak, s.HasFinding, due = 0, true, next.count+int64(cfg.CheckEvery)
		} else {
			s.Streak++
			s.HasFinding = false
			due = next.count + cleanInterval(cfg, s.Streak)
		}
		if s.Reserved == next.count {
			s.Reserved, s.Due = 0, due
		}
		if verdict.Enforced && fingerprint != "" {
			end := now + blockTime(cfg).Milliseconds()
			s.Violations++
			s.ViolationTTL = end
			violations = s.Violations
			if cfg.Action == "block" || violations >= int64(cfg.BlockThreshold) {
				s.Blocked = end
				s.BlockFingerprint, s.ReleasedUntil = fingerprint, 0
				blocked = true
			}
		}
	})
	cancel()
	if err != nil || !persisted {
		return decision
	}
	if blocked {
		decision = blockDecision(cfg, next.request.RequestID)
	}
	if cfg.Synchronous && cfg.AnnotateLog && cfg.Action != "observe" {
		annotation := verdict
		annotation.Violation = verdict.Enforced
		annotation.Findings = nil
		annotation.Reason = ""
		decision.Annotation, _ = json.Marshal(annotation)
	}
	e.recordResult(ctx, next, cfg, verdict, blocked, violations)
	return decision
}

func findingFingerprint(verdict Verdict, excerpt string) string {
	// A model verdict must remain independent of a gateway rejection on the same text.
	return fmt.Sprintf("%s:%t:%x", verdict.Category, verdict.UpstreamRejected, sha256.Sum256([]byte(excerpt)))
}

func sameReviewer(a, b Config) bool {
	return a.source() == b.source() && a.endpoint() == b.endpoint() && a.model() == b.model() && a.APIKey == b.APIKey && a.APIBaseURL == b.APIBaseURL && a.InternalTokenID == b.InternalTokenID && a.JSONMode == b.JSONMode && a.PromptTemplate == b.PromptTemplate && a.SystemPrompt == b.SystemPrompt && a.ExtraRules == b.ExtraRules && slices.Equal(a.BlockedTargets, b.BlockedTargets)
}

func cleanInterval(cfg Config, streak int64) int64 {
	return min(int64(cfg.RecheckAfterClean)<<min(max(streak-1, 0), 20), int64(cfg.MaxRecheckInterval))
}

func (e *engine) reviewError(ctx context.Context, next job, err error) {
	e.mu.Lock()
	if sameReviewer(e.cfg, next.cfg) {
		e.breaker.result(time.Now(), err)
	}
	e.mu.Unlock()
	e.count("errors")
	e.updateDue(ctx, next, next.count+int64(next.cfg.CheckEvery))
}

func (e *engine) skip(ctx context.Context, next job, due int64) {
	e.count("skipped")
	e.updateDue(ctx, next, due)
}

func (e *engine) updateDue(ctx context.Context, next job, due int64) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 90*time.Millisecond)
	defer cancel()
	_ = e.state.update(ctx, next.session, func(s *sessionState, _ int64) {
		if s.Window == next.window && s.Reserved == next.count {
			s.Due, s.Reserved = due, 0
		}
	})
}

func (e *engine) count(metric string) {
	e.mu.Lock()
	e.counts[metric]++
	e.mu.Unlock()
	ctx, cancel := context.WithTimeout(e.ctx, 100*time.Millisecond)
	defer cancel()
	_, _ = e.state.daily(ctx, time.Now().UTC().Format(time.DateOnly), metric, 1, "")
}

func (e *engine) recordResult(ctx context.Context, next job, cfg Config, verdict Verdict, blocked bool, violations int64) {
	e.count("checked")
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	day := time.Now().UTC().Format(time.DateOnly)
	_, _ = e.state.daily(ctx, day, "sessions_checked", 0, next.session)
	if verdict.Allowed {
		e.count("allowed")
		return
	}
	if !verdict.Violation {
		return
	}
	observe := !verdict.Enforced || cfg.Action == "observe"
	if !verdict.Enforced {
		e.count("below_threshold")
	} else if observe {
		e.count("observed")
	} else {
		e.count("violations")
		_, _ = e.state.daily(ctx, day, "sessions_flagged", 0, next.session)
		_, _ = e.state.daily(ctx, day, "users_flagged", 0, strconv.FormatInt(next.request.UserID, 10))
	}
	action := cfg.Action
	if observe {
		action = "observe"
	}
	visibility := ""
	if observe {
		visibility = "root:"
	}
	_, _ = e.state.daily(ctx, day, visibility+"category:"+verdict.Category, 1, "")
	_, _ = e.state.daily(ctx, day, visibility+"action:"+action, 1, "")
	req := next.request
	reason := verdict.Reason
	if !verdict.UpstreamRejected {
		reason = fmt.Sprintf("%s（置信度 %.2f）", reason, verdict.Confidence)
	}
	record := Record{UserID: req.UserID, Username: req.Username, TokenID: req.TokenID, TokenName: req.TokenName,
		UsingGroup: req.Group, SessionKey: next.session, ModelName: req.Model, RequestPath: req.Path, RequestID: req.RequestID,
		Verdict: "flagged", Category: verdict.Category, Severity: verdict.Severity, Reason: reason,
		Action: action, ViolationCount: violations, ObserveOnly: observe, Excerpt: next.excerpt, ModeratorModel: cfg.model(), LastSeenAt: time.Now().Unix()}
	if blocked {
		record.Verdict = "blocked"
	}
	if e.records != nil {
		merge := fmt.Sprintf("%d:%s:%s:%t", record.UserID, record.Category, action, observe)
		if err := e.records.save(ctx, record, blocked, merge); err != nil {
			e.count("record_errors")
		}
	}
	if !observe && e.notify != nil {
		e.maybeNotify(ctx, day, cfg, next, verdict, blocked)
	}
}

func (e *engine) maybeNotify(ctx context.Context, day string, cfg Config, next job, verdict Verdict, blocked bool) {
	user := strconv.FormatInt(next.request.UserID, 10)
	acted, err := e.state.daily(ctx, day, "acted:"+user, 1, "")
	if err != nil || cfg.NotifyDailyLimit == 0 {
		return
	}
	n := pluginv1.ModerationNotification{UserID: next.request.UserID}
	if blocked && cfg.NotifyOnBlock {
		n.Subject = "会话已封禁"
		n.Text = fmt.Sprintf("时间 %s\n令牌 %s\n模型 %s\n类别 %s\n封禁时长 %s\n%s", time.Now().Format(time.RFC3339), input.SingleLine(next.request.TokenName, 100), input.SingleLine(next.request.Model, 100), categoryNames[verdict.Category], blockTime(cfg), cfg.BlockMessage)
	} else if cfg.NotifyWarnAfter > 0 && acted == int64(cfg.NotifyWarnAfter) {
		n.Subject = "会话审核提醒"
		n.Text = fmt.Sprintf("今日已有 %d 次审核处置。最近一次类别为%s。", acted, categoryNames[verdict.Category])
	} else {
		return
	}
	reserved, err := e.state.daily(ctx, day, "notified:"+user, 1, "")
	if err != nil || reserved > int64(cfg.NotifyDailyLimit) {
		return
	}
	e.mu.Lock()
	if e.ctx.Err() != nil {
		e.mu.Unlock()
		return
	}
	e.work.Add(1)
	e.mu.Unlock()
	go func() {
		defer e.work.Done()
		ctx, cancel := context.WithTimeout(e.ctx, 5*time.Second)
		defer cancel()
		if err := e.notify(ctx, n); err != nil {
			e.count("notification_errors")
		}
	}()
}

func blockTime(cfg Config) time.Duration {
	if cfg.BlockMinutes <= 0 {
		return 24 * time.Hour
	}
	return time.Duration(cfg.BlockMinutes) * time.Minute
}

func blockDecision(cfg Config, requestID string) pluginv1.ModerationDecision {
	message := strings.TrimSpace(cfg.BlockMessage)
	if message == "" {
		message = Defaults().BlockMessage
	}
	if requestID != "" {
		message += " (request_id: " + input.SingleLine(requestID, 200) + ")"
	}
	return pluginv1.ModerationDecision{Block: true, Message: message}
}

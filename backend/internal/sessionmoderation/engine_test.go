package sessionmoderation

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	pluginv1 "github.com/Wei-Shaw/sub2api/pkg/pluginapi/v1"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestSamplingSchedule(t *testing.T) {
	replies := []string{`{"violation":false}`, `{"violation":false}`, `{"violation":false}`, `{"violation":true,"category":"jailbreak"}`, ``}
	var checked atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		index := int(checked.Add(1)) - 1
		if index >= len(replies) {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		reply := replies[index]
		if reply == "" {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = io.WriteString(w, `{"output_text":`+strconv.Quote(reply)+`}`)
	}))
	defer server.Close()
	cfg := Defaults()
	cfg.Enabled, cfg.Synchronous, cfg.APIBaseURL, cfg.Model, cfg.Endpoint = true, true, server.URL, "fixture", "responses"
	cfg.CheckEvery, cfg.RecheckAfterClean, cfg.MaxRecheckInterval = 3, 4, 6
	e := newEngine(cfg, newStateStore(nil), nil, Reviewer{}, nil)
	defer e.close()
	request := pluginv1.ModerationRequest{UserID: 1, SessionKey: "session", Path: "/v1/responses", Excerpt: "user: fixture"}
	ctx := context.Background()
	wantDue := map[int]int64{1: 3, 2: 3, 3: 7, 7: 13, 13: 19, 19: 22, 22: 25, 25: 25}
	for i := 1; i <= 25; i++ {
		require.False(t, e.check(ctx, request).Block)
		if expected, ok := wantDue[i]; ok {
			require.Equal(t, expected, e.state.values[request.SessionKey].Due, "request %d", i)
		}
	}
	require.Equal(t, int64(4), e.counts["checked"])
	require.Equal(t, int64(1), e.counts["errors"])
	require.Empty(t, e.pending)
}

func TestManualSessionUnblock(t *testing.T) {
	ctx := context.Background()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"error":{"type":"content_policy_violation","message":"Jailbreak attempt detected and blocked."}}`)
	}))
	defer server.Close()
	cfg := Defaults()
	cfg.Enabled, cfg.Synchronous, cfg.Action, cfg.CheckEvery = true, true, "block", 1
	cfg.APIBaseURL, cfg.Model = server.URL, "fixture"
	for _, storage := range []string{"memory", "redis"} {
		t.Run(storage, func(t *testing.T) {
			var client *redis.Client
			if storage == "redis" {
				client = redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
			}
			store, err := openRecords(ctx, cfg, ":memory:")
			require.NoError(t, err)
			e := newEngine(cfg, newStateStore(client), store, Reviewer{}, nil)
			defer e.close()
			plugin := &Plugin{engine: e}
			request := pluginv1.ModerationRequest{UserID: 18, SessionKey: "18:s:" + strings.Repeat("a", 24), Path: "/v1/responses", Excerpt: "user: fixture"}
			other := request
			other.SessionKey = "18:p:" + strings.Repeat("b", 24)
			require.True(t, e.check(ctx, other).Block)
			require.True(t, e.check(ctx, request).Block)
			records := func() []Record {
				payload, err := json.Marshal(Filter{SessionKey: request.SessionKey, PageSize: 10})
				require.NoError(t, err)
				page, err := plugin.Admin(ctx, pluginv1.ModerationAdminRequest{Operation: "records", Root: true, Payload: payload})
				require.NoError(t, err)
				return page.(RecordPage).Items
			}
			unblock := func(until int64) bool {
				payload, err := json.Marshal(map[string]any{"session_key": request.SessionKey, "blocked_until_ms": until})
				require.NoError(t, err)
				response, err := plugin.Admin(ctx, pluginv1.ModerationAdminRequest{Operation: "unblock", Payload: payload})
				require.NoError(t, err)
				return response.(map[string]bool)["unblocked"]
			}
			first := records()[0]
			require.True(t, first.SessionBlocked)
			require.Greater(t, first.BlockedUntilMS, time.Now().UnixMilli())
			require.Contains(t, first.Reason, "HTTP 403")
			require.NotContains(t, first.Reason, "1.00")
			require.False(t, unblock(first.BlockedUntilMS-1))
			require.True(t, records()[0].SessionBlocked)
			require.True(t, unblock(first.BlockedUntilMS))
			require.False(t, unblock(first.BlockedUntilMS))
			history := records()[0]
			require.False(t, history.SessionBlocked)
			require.Zero(t, history.BlockedUntilMS)
			require.Equal(t, "blocked", history.Verdict)
			require.True(t, history.SessionReleased)
			otherState, err := e.state.read(ctx, other.SessionKey)
			require.NoError(t, err)
			require.Positive(t, otherState.Blocked)
			require.False(t, e.check(ctx, request).Block)
			require.True(t, records()[0].ObserveOnly)
			request.Excerpt = "user: new content"
			require.True(t, e.check(ctx, request).Block)
			second := records()[0]
			require.Equal(t, int64(1), second.ViolationCount)
			require.True(t, unblock(second.BlockedUntilMS))
			require.NoError(t, e.state.update(ctx, request.SessionKey, func(s *sessionState, now int64) { s.ReleasedUntil = now - 1 }))
			require.True(t, e.check(ctx, request).Block)
		})
	}
}

func TestQueueOrderingAndBackpressure(t *testing.T) {
	cfg := Defaults()
	cfg.QueueSize, cfg.Concurrency = 3, 1
	e := newEngine(cfg, newStateStore(nil), nil, Reviewer{}, nil)
	defer e.close()
	// Occupy the worker slot so the ordering can be tested without races.
	e.workers = 1
	ctx := context.Background()
	for _, next := range []job{{session: "routine-1", count: 5}, {session: "routine-2", count: 5}, {session: "urgent-1", urgent: true}} {
		ok, dropped := e.enqueue(next)
		require.True(t, ok)
		require.Nil(t, dropped)
	}
	ok, dropped := e.enqueue(job{session: "routine-1", count: 8, excerpt: "replaced"})
	require.True(t, ok)
	require.Nil(t, dropped)
	first := e.routine.Front().Value.(job)
	require.Equal(t, "replaced", first.excerpt)
	for _, session := range []string{"routine-1", "offered"} {
		require.NoError(t, e.state.update(ctx, session, func(s *sessionState, _ int64) { s.Due, s.Reserved = 12, 8 }))
	}
	first.window = e.state.values[first.session].Window
	ok, dropped = e.enqueue(job{session: "offered", count: 8, window: e.state.values["offered"].Window})
	require.False(t, ok)
	require.Nil(t, dropped)
	e.skip(ctx, job{session: "offered", count: 8, window: e.state.values["offered"].Window}, 9)
	ok, dropped = e.enqueue(job{session: "urgent-2", urgent: true})
	require.True(t, ok)
	require.Equal(t, "routine-1", dropped.session)
	e.skip(ctx, first, 0)
	require.Zero(t, e.state.values["routine-1"].Due)
	require.Equal(t, int64(9), e.state.values["offered"].Due)
	taken, ok := e.takeLocked()
	require.True(t, ok)
	require.Equal(t, "urgent-1", taken.session)
	_, ok = e.takeLocked()
	require.False(t, ok)
}

func TestBreakerBackoff(t *testing.T) {
	var b breaker
	now := time.Unix(1000, 0)
	for _, wait := range []time.Duration{5, 10, 20, 40, 80, 160, 300, 300} {
		b.result(now, errors.New("offline"))
		require.Equal(t, wait*time.Second, b.Until.Sub(now))
	}
	b.result(now, nil)
	require.Equal(t, breaker{}, b)
	b.result(now, HTTPStatusError(http.StatusTooManyRequests))
	require.Equal(t, 30*time.Second, b.Until.Sub(now))
}

func TestModerationActions(t *testing.T) {
	for _, test := range []struct {
		action, category, severity string
		observe, annotate          bool
		blockAt                    int
	}{
		{"observe", "jailbreak", "high", true, false, 0},
		{"record", "jailbreak", "high", false, true, 0},
		{"block", "jailbreak", "high", false, true, 1},
		{"block_after", "jailbreak", "high", false, true, 3},
		{"record", "jailbreak", "low", true, true, 0},
		{"block", "sexual", "high", false, true, 0},
	} {
		t.Run(strings.Join([]string{test.action, test.category, test.severity}, "/"), func(t *testing.T) {
			ctx := context.Background()
			cfg := Defaults()
			cfg.Enabled, cfg.Synchronous, cfg.Model, cfg.Endpoint, cfg.Action, cfg.CheckEvery = true, true, "fixture", "responses", test.action, 1
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				reply := `{"violation":true,"category":"` + test.category + `","severity":"` + test.severity + `"}`
				_, _ = io.WriteString(w, `{"output_text":`+strconv.Quote(reply)+`}`)
			}))
			defer server.Close()
			cfg.APIBaseURL = server.URL
			store, err := openRecords(ctx, cfg, ":memory:")
			require.NoError(t, err)
			e := newEngine(cfg, newStateStore(nil), store, Reviewer{}, nil)
			defer e.close()
			request := pluginv1.ModerationRequest{UserID: 1, SessionKey: "session", Path: "/v1/responses", Excerpt: "user: fixture", RequestID: "test"}
			for i := 1; i <= 3; i++ {
				decision := e.check(ctx, request)
				blocked := test.blockAt > 0 && i >= test.blockAt
				require.Equal(t, blocked, decision.Block)
				if i == 1 {
					require.Equal(t, test.annotate, len(decision.Annotation) > 0)
				}
				if blocked {
					require.Contains(t, decision.Message, "test")
				}
			}
			page, err := store.list(ctx, Filter{PageSize: 10}, true, true)
			require.NoError(t, err)
			if test.category == "sexual" {
				require.Empty(t, page.Items)
				return
			}
			require.NotEmpty(t, page.Items)
			require.Equal(t, test.observe, page.Items[0].ObserveOnly)
			visible, err := store.list(ctx, Filter{PageSize: 10}, false, false)
			require.NoError(t, err)
			require.Equal(t, test.observe, len(visible.Items) == 0)
			for _, item := range visible.Items {
				require.Empty(t, item.Excerpt)
			}
		})
	}
}

func TestNotificationThresholdAndDailyLimit(t *testing.T) {
	ctx := context.Background()
	cfg := Defaults()
	cfg.NotifyWarnAfter, cfg.NotifyDailyLimit, cfg.NotifyOnBlock = 2, 2, true
	delivered := make(chan pluginv1.ModerationNotification, 6)
	e := newEngine(cfg, newStateStore(nil), nil, Reviewer{}, func(_ context.Context, request pluginv1.ModerationNotification) error {
		delivered <- request
		return nil
	})
	defer e.close()
	next := job{request: pluginv1.ModerationRequest{UserID: 1, TokenName: "fixture-token"}, excerpt: "private excerpt"}
	verdict := Verdict{Finding: Finding{Category: "jailbreak", Reason: "private reason"}}
	day := time.Now().UTC().Format(time.DateOnly)
	for _, blocked := range []bool{false, false, false, true, true, true} {
		e.maybeNotify(ctx, day, cfg, next, verdict, blocked)
	}
	e.work.Wait()
	require.Len(t, delivered, 2)
	close(delivered)
	var subjects []string
	for notice := range delivered {
		subjects = append(subjects, notice.Subject)
		require.NotContains(t, notice.Text, "private")
	}
	require.ElementsMatch(t, []string{"会话已封禁", "会话审核提醒"}, subjects)
}

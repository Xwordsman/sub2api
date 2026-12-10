package sessionmoderation

import (
	"context"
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

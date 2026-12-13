package sessionmoderation

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

const statePrefix = "sub2api:session_moderation:v1:"

type sessionState struct {
	Count, Due, Streak, Violations int64
	Reserved, Applied              int64
	Window                         int64
	HasFinding                     bool
	Expires, Blocked, ViolationTTL int64
	BlockFingerprint               string `json:",omitempty"`
	ReleasedUntil                  int64  `json:",omitempty"`
	Verdict                        string
	VerdictTTL                     int64
}

func (s sessionState) deadline() int64 {
	return max(s.Expires, s.Blocked, s.ViolationTTL, s.VerdictTTL, s.ReleasedUntil)
}

type stateStore struct {
	redis  *redis.Client
	mu     sync.Mutex
	values map[string]sessionState
	writes uint64
	counts map[string]*dailyState
}

type dailyState struct {
	counts map[string]int64
	sets   map[string]map[string]struct{}
}

func newStateStore(client *redis.Client) *stateStore {
	return &stateStore{redis: client, values: make(map[string]sessionState), counts: make(map[string]*dailyState)}
}

// update serializes admission, completion and administrative changes for each
// session across all workers, including workers on different gateway replicas.
func (s *stateStore) update(ctx context.Context, session string, fn func(*sessionState, int64)) error {
	now := time.Now().UnixMilli()
	mutate := func(state *sessionState) {
		if state.Expires <= now {
			state.Expires = now + (24 * time.Hour).Milliseconds()
			state.Window = now
			state.Count, state.Due, state.Streak, state.Reserved, state.Applied, state.HasFinding = 0, 0, 0, 0, 0, false
		}
		if state.ViolationTTL <= now {
			state.Violations = 0
		}
		if state.VerdictTTL <= now {
			state.Verdict = ""
		}
		if state.Blocked <= now && state.ReleasedUntil <= now {
			state.BlockFingerprint, state.ReleasedUntil = "", 0
		}
		fn(state, now)
	}
	if s.redis == nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		state := s.values[session]
		mutate(&state)
		s.values[session] = state
		s.writes++
		if s.writes%5000 == 0 {
			for key, value := range s.values {
				if value.deadline() <= now {
					delete(s.values, key)
				}
			}
		}
		return nil
	}
	key := statePrefix + "session:" + session
	for range 4 {
		err := s.redis.Watch(ctx, func(tx *redis.Tx) error {
			value, err := tx.Get(ctx, key).Bytes()
			var state sessionState
			if err == nil {
				if err := json.Unmarshal(value, &state); err != nil {
					return err
				}
			} else if err != redis.Nil {
				return err
			}
			mutate(&state)
			data, err := json.Marshal(state)
			if err != nil {
				return err
			}
			end := state.deadline()
			_, err = tx.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
				pipe.Set(ctx, key, data, time.Duration(max(end-now, 1))*time.Millisecond)
				return nil
			})
			return err
		}, key)
		if err != redis.TxFailedErr {
			return err
		}
	}
	return redis.TxFailedErr
}

func (s *stateStore) read(ctx context.Context, session string) (sessionState, error) {
	var state sessionState
	if s.redis == nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.values[session], nil
	}
	data, err := s.redis.Get(ctx, statePrefix+"session:"+session).Bytes()
	if err == redis.Nil {
		return state, nil
	}
	if err != nil {
		return state, err
	}
	err = json.Unmarshal(data, &state)
	return state, err
}

func (s *stateStore) daily(ctx context.Context, day, metric string, increment int64, distinct string) (int64, error) {
	if s.redis != nil {
		key := statePrefix + "day:" + day
		pipe := s.redis.TxPipeline()
		var count *redis.IntCmd
		if distinct == "" {
			count = pipe.HIncrBy(ctx, key, metric, increment)
			pipe.Expire(ctx, key, 40*24*time.Hour)
		} else {
			hll := key + ":" + metric
			pipe.PFAdd(ctx, hll, distinct)
			pipe.Expire(ctx, hll, 40*24*time.Hour)
		}
		if _, err := pipe.Exec(ctx); err != nil {
			return 0, err
		}
		if count != nil {
			return count.Result()
		}
		return 0, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	current := s.counts[day]
	if current == nil {
		current = &dailyState{counts: make(map[string]int64), sets: make(map[string]map[string]struct{})}
		s.counts[day] = current
		cutoff := time.Now().UTC().AddDate(0, 0, -39).Format(time.DateOnly)
		for date := range s.counts {
			if date < cutoff {
				delete(s.counts, date)
			}
		}
	}
	if distinct == "" {
		current.counts[metric] += increment
		return current.counts[metric], nil
	}
	if current.sets[metric] == nil {
		current.sets[metric] = make(map[string]struct{})
	}
	current.sets[metric][distinct] = struct{}{}
	return 0, nil
}

func (s *stateStore) dailySnapshot(ctx context.Context, day string) (map[string]int64, error) {
	const uniqueChecked = "sessions_checked"
	unique := []string{uniqueChecked, "sessions_flagged", "users_flagged"}
	result := make(map[string]int64)
	if s.redis == nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		if value := s.counts[day]; value != nil {
			for key, count := range value.counts {
				result[key] = count
			}
			for _, metric := range unique {
				result[metric] = int64(len(value.sets[metric]))
			}
		}
	} else {
		key := statePrefix + "day:" + day
		pipe := s.redis.Pipeline()
		counts := pipe.HGetAll(ctx, key)
		distinct := make([]*redis.IntCmd, len(unique))
		for i, metric := range unique {
			distinct[i] = pipe.PFCount(ctx, key+":"+metric)
		}
		if _, err := pipe.Exec(ctx); err != nil {
			return nil, fmt.Errorf("read daily statistics: %w", err)
		}
		for key, value := range counts.Val() {
			if count, err := strconv.ParseInt(value, 10, 64); err == nil {
				result[key] = count
			}
		}
		for i, metric := range unique {
			result[metric] = distinct[i].Val()
		}
	}
	return result, nil
}

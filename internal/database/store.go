package database

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// CacheStore abstracts Redis operations for rate limiting, caching, and short-lived locks.
type CacheStore interface {
	Ping(ctx context.Context) error
	IncrWithTTL(ctx context.Context, key string, ttl time.Duration) (int64, error)
	AllowSlidingWindow(ctx context.Context, key string, limit int64, window time.Duration) (allowed bool, remaining int64, retryAfter time.Duration, err error)
	Get(ctx context.Context, key string) (string, bool, error)
	Set(ctx context.Context, key string, value string, ttl time.Duration) error
	Delete(ctx context.Context, key string) error
	Publish(ctx context.Context, channel string, payload string) error
	Subscribe(ctx context.Context, channel string) (<-chan string, func(), error)
	Close() error
}

type RedisStore struct {
	client *redis.Client
}

func NewCacheStore(ctx context.Context, redisURL string, logger *slog.Logger) (CacheStore, error) {
	if redisURL == "" {
		logger.Warn("REDIS_URL not set; using in-memory cache/rate-limit store (development/test only)")
		return NewMemoryStore(), nil
	}

	opts, err := redis.ParseURL(redisURL)
	if err != nil {
		return nil, fmt.Errorf("parse redis url: %w", err)
	}
	client := redis.NewClient(opts)

	pingCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := client.Ping(pingCtx).Err(); err != nil {
		_ = client.Close()
		logger.Warn("redis ping failed; falling back to in-memory store", "error", err)
		return NewMemoryStore(), nil
	}

	logger.Info("connected to redis cache store")
	return &RedisStore{client: client}, nil
}

func (r *RedisStore) Ping(ctx context.Context) error {
	return r.client.Ping(ctx).Err()
}

func (r *RedisStore) IncrWithTTL(ctx context.Context, key string, ttl time.Duration) (int64, error) {
	pipe := r.client.TxPipeline()
	incr := pipe.Incr(ctx, key)
	pipe.Expire(ctx, key, ttl)
	if _, err := pipe.Exec(ctx); err != nil {
		return 0, err
	}
	return incr.Val(), nil
}

var slidingWindowLua = redis.NewScript(`
local key = KEYS[1]
local now = tonumber(ARGV[1])
local window = tonumber(ARGV[2])
local limit = tonumber(ARGV[3])
local member = ARGV[4]

redis.call('ZREMRANGEBYSCORE', key, 0, now - window)
local count = redis.call('ZCARD', key)
if count >= limit then
	local oldest = redis.call('ZRANGE', key, 0, 0, 'WITHSCORES')
	local retry = window
	if oldest[2] then
		retry = math.max(1, (tonumber(oldest[2]) + window) - now)
	end
	return {0, 0, retry}
end
redis.call('ZADD', key, now, member)
redis.call('PEXPIRE', key, window)
return {1, limit - (count + 1), 0}
`)

func (r *RedisStore) AllowSlidingWindow(ctx context.Context, key string, limit int64, window time.Duration) (bool, int64, time.Duration, error) {
	nowMs := time.Now().UnixMilli()
	winMs := window.Milliseconds()
	if winMs <= 0 {
		winMs = 1000
	}
	member := fmt.Sprintf("%d-%d", nowMs, time.Now().UnixNano())
	res, err := slidingWindowLua.Run(ctx, r.client, []string{key}, nowMs, winMs, limit, member).Int64Slice()
	if err != nil {
		return true, limit, 0, err
	}
	if len(res) < 3 {
		return true, limit, 0, nil
	}
	return res[0] == 1, res[1], time.Duration(res[2]) * time.Millisecond, nil
}

func (r *RedisStore) Get(ctx context.Context, key string) (string, bool, error) {
	val, err := r.client.Get(ctx, key).Result()
	if err == redis.Nil {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return val, true, nil
}

func (r *RedisStore) Set(ctx context.Context, key, value string, ttl time.Duration) error {
	return r.client.Set(ctx, key, value, ttl).Err()
}

func (r *RedisStore) Delete(ctx context.Context, key string) error {
	return r.client.Del(ctx, key).Err()
}

func (r *RedisStore) Publish(ctx context.Context, channel, payload string) error {
	return r.client.Publish(ctx, channel, payload).Err()
}

func (r *RedisStore) Subscribe(ctx context.Context, channel string) (<-chan string, func(), error) {
	sub := r.client.Subscribe(ctx, channel)
	if _, err := sub.Receive(ctx); err != nil {
		_ = sub.Close()
		return nil, nil, err
	}
	out := make(chan string, 32)
	done := make(chan struct{})
	var once sync.Once
	cancel := func() {
		once.Do(func() {
			close(done)
			_ = sub.Close()
		})
	}
	go func() {
		defer close(out)
		defer cancel()
		msgCh := sub.Channel()
		for {
			select {
			case <-ctx.Done():
				return
			case <-done:
				return
			case msg, ok := <-msgCh:
				if !ok {
					return
				}
				select {
				case out <- msg.Payload:
				default:
				}
			}
		}
	}()
	return out, cancel, nil
}

func (r *RedisStore) Close() error {
	return r.client.Close()
}

type memEntry struct {
	value     string
	counter   int64
	expiresAt time.Time
}

// MemoryStore provides thread-safe TTL storage for unit tests and local dev without Redis.
type MemoryStore struct {
	mu      sync.Mutex
	items   map[string]memEntry
	windows map[string][]time.Time
	subs    map[string]map[chan string]struct{}
}

func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		items:   make(map[string]memEntry),
		windows: make(map[string][]time.Time),
		subs:    make(map[string]map[chan string]struct{}),
	}
}

func (m *MemoryStore) Ping(ctx context.Context) error {
	return nil
}

func (m *MemoryStore) IncrWithTTL(ctx context.Context, key string, ttl time.Duration) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	entry, ok := m.items[key]
	if !ok || now.After(entry.expiresAt) {
		entry = memEntry{counter: 1, expiresAt: now.Add(ttl)}
	} else {
		entry.counter++
	}
	m.items[key] = entry
	return entry.counter, nil
}

func (m *MemoryStore) AllowSlidingWindow(ctx context.Context, key string, limit int64, window time.Duration) (bool, int64, time.Duration, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	cutoff := now.Add(-window)
	ts := m.windows[key]
	valid := ts[:0]
	for _, t := range ts {
		if t.After(cutoff) {
			valid = append(valid, t)
		}
	}
	if int64(len(valid)) >= limit {
		m.windows[key] = valid
		retry := window
		if len(valid) > 0 {
			if rem := valid[0].Add(window).Sub(now); rem > 0 {
				retry = rem
			}
		}
		return false, 0, retry, nil
	}
	valid = append(valid, now)
	m.windows[key] = valid
	return true, limit - int64(len(valid)), 0, nil
}

func (m *MemoryStore) Get(ctx context.Context, key string) (string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, ok := m.items[key]
	if !ok || time.Now().After(entry.expiresAt) {
		delete(m.items, key)
		return "", false, nil
	}
	return entry.value, true, nil
}

func (m *MemoryStore) Set(ctx context.Context, key, value string, ttl time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.items[key] = memEntry{
		value:     value,
		expiresAt: time.Now().Add(ttl),
	}
	return nil
}

func (m *MemoryStore) Delete(ctx context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.items, key)
	return nil
}

func (m *MemoryStore) Publish(ctx context.Context, channel, payload string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for ch := range m.subs[channel] {
		select {
		case ch <- payload:
		default:
		}
	}
	return nil
}

func (m *MemoryStore) Subscribe(ctx context.Context, channel string) (<-chan string, func(), error) {
	ch := make(chan string, 32)
	m.mu.Lock()
	if m.subs[channel] == nil {
		m.subs[channel] = make(map[chan string]struct{})
	}
	m.subs[channel][ch] = struct{}{}
	m.mu.Unlock()

	var once sync.Once
	cancel := func() {
		once.Do(func() {
			m.mu.Lock()
			if set := m.subs[channel]; set != nil {
				delete(set, ch)
				if len(set) == 0 {
					delete(m.subs, channel)
				}
			}
			m.mu.Unlock()
			close(ch)
		})
	}
	go func() {
		<-ctx.Done()
		cancel()
	}()
	return ch, cancel, nil
}

func (m *MemoryStore) Close() error {
	return nil
}

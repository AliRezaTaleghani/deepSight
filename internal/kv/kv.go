// Package kv is the small key-value store behind the release radar and the
// shared counters. On HVO it is the app's Valkey (REDIS_URL); without one it
// falls back to process memory, so the app runs anywhere.
package kv

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/extra/redisotel/v9"
	"github.com/redis/go-redis/v9"
)

// Store is what the app needs from a key-value store.
type Store interface {
	// Get returns the value and whether the key exists.
	Get(ctx context.Context, key string) (string, bool, error)
	Set(ctx context.Context, key, value string, ttl time.Duration) error
	// SetNX sets the key only if it is absent and reports whether it did.
	SetNX(ctx context.Context, key, value string, ttl time.Duration) (bool, error)
	Del(ctx context.Context, keys ...string) error
	Incr(ctx context.Context, key string) (int64, error)
	Ping(ctx context.Context) error
	// Kind is "valkey" or "memory", shown on the dashboard.
	Kind() string
	Close() error
}

// Open connects to url (redis:// or rediss://), or returns the in-memory
// store when url is empty. Every Valkey command becomes a trace span.
func Open(url string) (Store, error) {
	if url == "" {
		return NewMemory(), nil
	}
	opt, err := redis.ParseURL(url)
	if err != nil {
		return nil, fmt.Errorf("REDIS_URL: %w", err)
	}
	opt.DialTimeout, opt.ReadTimeout, opt.WriteTimeout = 2*time.Second, time.Second, time.Second
	c := redis.NewClient(opt)
	if err := redisotel.InstrumentTracing(c,
		redisotel.WithDBStatement(true),
		redisotel.WithDialFilter(true),
		redisotel.WithCommandFilter(connSetup),
		redisotel.WithCommandsFilter(func(cmds []redis.Cmder) bool { return slices.ContainsFunc(cmds, connSetup) }),
	); err != nil {
		return nil, fmt.Errorf("valkey tracing: %w", err)
	}
	return valkey{c}, nil
}

// connSetup marks commands that are not app work: what a new connection
// sends (HELLO, AUTH, CLIENT SETINFO; HELLO and AUTH carry the password) and
// the health check's PING, which would otherwise start a trace every 30s.
func connSetup(cmd redis.Cmder) bool {
	switch strings.ToLower(cmd.Name()) {
	case "hello", "auth", "client", "ping":
		return true
	}
	return false
}

type valkey struct{ c *redis.Client }

func (v valkey) Get(ctx context.Context, key string) (string, bool, error) {
	s, err := v.c.Get(ctx, key).Result()
	if errors.Is(err, redis.Nil) {
		return "", false, nil
	}
	return s, err == nil, err
}

func (v valkey) Set(ctx context.Context, key, value string, ttl time.Duration) error {
	return v.c.Set(ctx, key, value, ttl).Err()
}

func (v valkey) SetNX(ctx context.Context, key, value string, ttl time.Duration) (bool, error) {
	return v.c.SetNX(ctx, key, value, ttl).Result()
}

func (v valkey) Del(ctx context.Context, keys ...string) error { return v.c.Del(ctx, keys...).Err() }

func (v valkey) Incr(ctx context.Context, key string) (int64, error) {
	return v.c.Incr(ctx, key).Result()
}

func (v valkey) Ping(ctx context.Context) error { return v.c.Ping(ctx).Err() }
func (v valkey) Kind() string                   { return "valkey" }
func (v valkey) Close() error                   { return v.c.Close() }

// Memory is the in-process fallback. It is per process: counters reset on
// restart and replicas do not share it.
type Memory struct {
	mu   sync.Mutex
	data map[string]entry
	now  func() time.Time
}

type entry struct {
	value   string
	expires time.Time
}

// NewMemory returns an empty in-memory store.
func NewMemory() *Memory { return &Memory{data: map[string]entry{}, now: time.Now} }

func (m *Memory) live(key string) (entry, bool) {
	e, ok := m.data[key]
	if ok && !e.expires.IsZero() && !m.now().Before(e.expires) {
		delete(m.data, key)
		return entry{}, false
	}
	return e, ok
}

func (m *Memory) expiry(ttl time.Duration) time.Time {
	if ttl <= 0 {
		return time.Time{}
	}
	return m.now().Add(ttl)
}

func (m *Memory) Get(_ context.Context, key string) (string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.live(key)
	return e.value, ok, nil
}

func (m *Memory) Set(_ context.Context, key, value string, ttl time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data[key] = entry{value, m.expiry(ttl)}
	return nil
}

func (m *Memory) SetNX(_ context.Context, key, value string, ttl time.Duration) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.live(key); ok {
		return false, nil
	}
	m.data[key] = entry{value, m.expiry(ttl)}
	return true, nil
}

func (m *Memory) Del(_ context.Context, keys ...string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, k := range keys {
		delete(m.data, k)
	}
	return nil
}

func (m *Memory) Incr(_ context.Context, key string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, _ := m.live(key)
	n, err := strconv.ParseInt(e.value, 10, 64)
	if e.value != "" && err != nil {
		return 0, fmt.Errorf("%s is not a number", key)
	}
	n++
	m.data[key] = entry{strconv.FormatInt(n, 10), e.expires}
	return n, nil
}

func (m *Memory) Ping(context.Context) error { return nil }
func (m *Memory) Kind() string               { return "memory" }
func (m *Memory) Close() error               { return nil }

package kv

import (
	"context"
	"testing"
	"time"
)

func TestMemory(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	m := NewMemory()
	m.now = func() time.Time { return now }

	if _, ok, _ := m.Get(ctx, "a"); ok {
		t.Fatal("empty store had a key")
	}
	_ = m.Set(ctx, "a", "1", time.Minute)
	if v, ok, _ := m.Get(ctx, "a"); !ok || v != "1" {
		t.Fatal("set/get")
	}
	if ok, _ := m.SetNX(ctx, "a", "2", time.Minute); ok {
		t.Fatal("SetNX overwrote a live key")
	}
	now = now.Add(2 * time.Minute)
	if _, ok, _ := m.Get(ctx, "a"); ok {
		t.Fatal("key did not expire")
	}
	if ok, _ := m.SetNX(ctx, "a", "2", time.Minute); !ok {
		t.Fatal("SetNX refused an expired key")
	}
	for i := 1; i <= 3; i++ {
		if n, _ := m.Incr(ctx, "n"); n != int64(i) {
			t.Fatalf("Incr = %d, want %d", n, i)
		}
	}
	_ = m.Del(ctx, "n", "a")
	if _, ok, _ := m.Get(ctx, "n"); ok {
		t.Fatal("Del")
	}
	if m.Kind() != "memory" {
		t.Fatal("kind")
	}
}

func TestOpen(t *testing.T) {
	s, err := Open("")
	if err != nil || s.Kind() != "memory" {
		t.Fatalf("Open(\"\") = %v, %v", s, err)
	}
	if _, err := Open("not a url"); err == nil {
		t.Fatal("bad URL accepted")
	}
	s, err = Open("redis://127.0.0.1:1/0")
	if err != nil || s.Kind() != "valkey" {
		t.Fatalf("Open(redis) = %v, %v", s, err)
	}
	_ = s.Close()
}

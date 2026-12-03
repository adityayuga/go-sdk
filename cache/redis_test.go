package cache

import (
	"context"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// redisTestCache connects to a real Redis (env GOSDK_TEST_REDIS_ADDR, default
// 127.0.0.1:6379) and skips when it is not reachable.
func redisTestCache(t *testing.T) Cache {
	t.Helper()
	addr := os.Getenv("GOSDK_TEST_REDIS_ADDR")
	if addr == "" {
		addr = "127.0.0.1:6379"
	}
	conn, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		t.Skipf("redis not reachable at %s: %v", addr, err)
	}
	_ = conn.Close()
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	m, err := New(context.Background(), Config{URL: host, Port: port, DB: 15})
	if err != nil {
		t.Fatal(err)
	}
	c := m.(Cache)
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	return c
}

func TestIncrExpire_NewKeyGetsTTL(t *testing.T) {
	c := redisTestCache(t)
	ctx := context.Background()
	key := fmt.Sprintf("gosdk-test:ttl:%d", time.Now().UnixNano())
	t.Cleanup(func() { _ = c.Del(ctx, key) })

	n, err := c.IncrExpire(ctx, key, 60)
	if err != nil || n != 1 {
		t.Fatalf("first call = %d, %v; want 1", n, err)
	}
	ttl, err := c.rdb.TTL(ctx, key).Result()
	if err != nil || ttl <= 0 || ttl > 60*time.Second {
		t.Fatalf("ttl = %v, %v; want within (0, 60s]", ttl, err)
	}
}

func TestIncrExpire_LaterCallsKeepTTL(t *testing.T) {
	c := redisTestCache(t)
	ctx := context.Background()
	key := fmt.Sprintf("gosdk-test:keep:%d", time.Now().UnixNano())
	t.Cleanup(func() { _ = c.Del(ctx, key) })

	if _, err := c.IncrExpire(ctx, key, 30); err != nil {
		t.Fatal(err)
	}
	// Shorten the TTL; a later call with a longer TTL must not reset it.
	if err := c.rdb.Expire(ctx, key, 10*time.Second).Err(); err != nil {
		t.Fatal(err)
	}
	n, err := c.IncrExpire(ctx, key, 3600)
	if err != nil || n != 2 {
		t.Fatalf("second call = %d, %v; want 2", n, err)
	}
	ttl, err := c.rdb.TTL(ctx, key).Result()
	if err != nil || ttl <= 0 || ttl > 10*time.Second {
		t.Fatalf("ttl = %v, %v; want it kept at <= 10s", ttl, err)
	}
}

func TestIncrExpire_ConcurrentExactCount(t *testing.T) {
	c := redisTestCache(t)
	ctx := context.Background()
	key := fmt.Sprintf("gosdk-test:conc:%d", time.Now().UnixNano())
	t.Cleanup(func() { _ = c.Del(ctx, key) })

	const calls = 50
	var wg sync.WaitGroup
	results := make(chan int64, calls)
	errs := make(chan error, calls)
	for i := 0; i < calls; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			n, err := c.IncrExpire(ctx, key, 60)
			if err != nil {
				errs <- err
				return
			}
			results <- n
		}()
	}
	wg.Wait()
	close(results)
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	seen := map[int64]bool{}
	for n := range results {
		if seen[n] {
			t.Fatalf("count %d returned twice", n)
		}
		seen[n] = true
	}
	for i := int64(1); i <= calls; i++ {
		if !seen[i] {
			t.Fatalf("count %d missing; got %s", i, fmt.Sprint(len(seen)))
		}
	}
	val, err := c.Get(ctx, key)
	if err != nil || strings.TrimSpace(val) != fmt.Sprint(calls) {
		t.Fatalf("final value %q, %v; want %d", val, err, calls)
	}
	if ttl, _ := c.rdb.TTL(ctx, key).Result(); ttl <= 0 {
		t.Fatalf("ttl %v, want > 0", ttl)
	}
}

package redis_test

import (
	"context"
	"testing"

	"github.com/alicebob/miniredis/v2"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/redis"
)

func TestNewAndPing(t *testing.T) {
	mr := miniredis.RunT(t)
	client := redis.New(config.RedisConfig{Addr: mr.Addr()})
	defer client.Close()

	if err := client.Ping(context.Background()).Err(); err != nil {
		t.Fatalf("ping: %v", err)
	}
	if err := client.Set(context.Background(), "k", "v", 0).Err(); err != nil {
		t.Fatalf("set: %v", err)
	}
	if got, err := client.Get(context.Background(), "k").Result(); err != nil || got != "v" {
		t.Fatalf("get = %q, %v; want v", got, err)
	}
}

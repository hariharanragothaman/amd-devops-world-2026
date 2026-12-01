// build-agent is a deliberately ordinary CI farm worker. It claims one job at
// a time from a Redis stream through a consumer group, "builds" it, and acks.
//
// It carries one demo fault. A job with fault=hang makes the build step block
// forever, standing in for a compiler or test subprocess that is waited on
// without a timeout. The claim loop stops, the probes stay green, and the job
// sits in the group's pending list while new jobs queue up behind it.
package main

import (
	"context"
	"errors"
	"log"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/hariharanragothaman/amd-devops-world-2026/workers/internal/health"
)

func main() {
	log.SetFlags(log.Ltime | log.Lmicroseconds)

	stream := envOr("STREAM", "builds")
	group := envOr("GROUP", "agents")
	consumer := envOr("POD_NAME", hostname())

	rdb := redis.NewClient(&redis.Options{
		Addr:     envOr("REDIS_ADDR", "redis.queue.svc:6379"),
		Username: os.Getenv("REDIS_USERNAME"),
		Password: os.Getenv("REDIS_PASSWORD"),
	})
	defer rdb.Close()

	// Ready means "I can reach the queue". It stays true while a build hangs.
	go health.Serve(":8081", func() bool {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		return rdb.Ping(ctx).Err() == nil
	})

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	ensureGroup(ctx, rdb, stream, group)
	log.Printf("agent: %s consuming %s as group %s", consumer, stream, group)

	for ctx.Err() == nil {
		res, err := rdb.XReadGroup(ctx, &redis.XReadGroupArgs{
			Group:    group,
			Consumer: consumer,
			Streams:  []string{stream, ">"},
			Count:    1,
			Block:    2 * time.Second,
		}).Result()
		switch {
		case errors.Is(err, redis.Nil), errors.Is(err, context.Canceled):
			continue
		case err != nil:
			log.Printf("agent: claim failed: %v", err)
			if strings.Contains(err.Error(), "NOGROUP") {
				ensureGroup(ctx, rdb, stream, group)
			}
			time.Sleep(time.Second)
			continue
		}

		for _, s := range res {
			for _, msg := range s.Messages {
				build(msg)
				// Ack on a fresh context so a job finished during shutdown
				// is not left pending.
				if err := rdb.XAck(context.Background(), stream, group, msg.ID).Err(); err != nil {
					log.Printf("agent: ack %s: %v", msg.ID, err)
				}
			}
		}
	}
	log.Printf("agent: shut down cleanly")
}

func build(msg redis.XMessage) {
	repo, _ := msg.Values["repo"].(string)
	sha, _ := msg.Values["sha"].(string)

	if fault, _ := msg.Values["fault"].(string); fault == "hang" {
		log.Printf("build %s: %s@%s started (subprocess waited on with no timeout)", msg.ID, repo, sha)
		select {}
	}

	ms, _ := strconv.Atoi(asString(msg.Values["ms"]))
	if ms <= 0 {
		ms = 300
	}
	time.Sleep(time.Duration(ms) * time.Millisecond)
	log.Printf("build %s: %s@%s ok in %dms", msg.ID, repo, sha, ms)
}

func ensureGroup(ctx context.Context, rdb *redis.Client, stream, group string) {
	for ctx.Err() == nil {
		err := rdb.XGroupCreateMkStream(ctx, stream, group, "0").Err()
		if err == nil || strings.Contains(err.Error(), "BUSYGROUP") {
			return
		}
		log.Printf("agent: create group: %v", err)
		time.Sleep(time.Second)
	}
}

func asString(v any) string {
	s, _ := v.(string)
	return s
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func hostname() string {
	h, _ := os.Hostname()
	return h
}

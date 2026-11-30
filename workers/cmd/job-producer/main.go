// job-producer stands in for whatever feeds a CI farm: it appends one build
// job to the stream at a steady interval.
package main

import (
	"context"
	"fmt"
	"log"
	"math/rand/v2"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/redis/go-redis/v9"
)

var repos = []string{"storefront", "checkout", "search", "billing", "notifications"}

func main() {
	log.SetFlags(log.Ltime | log.Lmicroseconds)

	stream := envOr("STREAM", "builds")
	interval, err := time.ParseDuration(envOr("INTERVAL", "1s"))
	if err != nil {
		log.Fatalf("INTERVAL: %v", err)
	}

	rdb := redis.NewClient(&redis.Options{
		Addr:     envOr("REDIS_ADDR", "redis.queue.svc:6379"),
		Username: os.Getenv("REDIS_USERNAME"),
		Password: os.Getenv("REDIS_PASSWORD"),
	})
	defer rdb.Close()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	log.Printf("producer: one job every %s on %s", interval, stream)

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			err := rdb.XAdd(ctx, &redis.XAddArgs{
				Stream: stream,
				MaxLen: 10000,
				Approx: true,
				Values: map[string]any{
					"repo": repos[rand.IntN(len(repos))],
					"sha":  fmt.Sprintf("%07x", rand.Uint32()&0xfffffff),
					"ms":   200 + rand.IntN(400),
				},
			}).Err()
			if err != nil {
				log.Printf("producer: xadd: %v", err)
			}
		}
	}
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

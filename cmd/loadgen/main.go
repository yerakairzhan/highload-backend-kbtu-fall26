package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"sis4/internal/client"
	"sis4/internal/loadgen"

	log "github.com/sirupsen/logrus"
)

// loadgen runs the read-heavy request mix at each of the given rates (open
// loop) and writes per-step and per-interval latency as JSON.
func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	url := flag.String("url", "http://blog-platform:8080", "server base URL")
	out := flag.String("out", "-", "output file (- = stdout)")
	password := flag.String("password", "lab-password", "password of the seeded users")
	users := flag.Int("users", 20, "seeded users to log in; requests rotate over their tokens")
	target := flag.String("target", "json_h1", "json_h1 | grpc")
	rates := flag.String("rates", "200,400", "requests per second, one step each")
	step := flag.Duration("step", 30*time.Second, "how long each rate is held")
	bucket := flag.Duration("bucket", 5*time.Second, "timeline resolution")
	retry := flag.Bool("retry", false, "retry safe calls (3 attempts, 1 s each, jittered backoff)")
	flag.Parse()

	cfg := loadgen.MixConfig{
		URL: *url, Password: *password, Users: *users, Target: client.Target(*target),
		Step: *step, Bucket: *bucket, Retry: *retry,
	}
	for _, r := range strings.Split(*rates, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(r))
		if err != nil || n <= 0 {
			log.Fatalf("bad rate %q", r)
		}
		cfg.Rates = append(cfg.Rates, n)
	}
	res, err := loadgen.Mix(ctx, cfg)
	if err != nil {
		log.Fatal(err)
	}
	b, _ := json.MarshalIndent(res, "", " ")
	if *out == "-" {
		fmt.Println(string(b))
		return
	}
	if err = os.WriteFile(*out, b, 0o644); err != nil {
		log.Fatal(err)
	}
	log.Infof("wrote %s", *out)
}

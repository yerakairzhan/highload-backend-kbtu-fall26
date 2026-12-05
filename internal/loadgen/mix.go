package loadgen

import (
	"context"
	"fmt"
	"math/rand/v2"
	"sync"
	"time"

	"sis4/internal/client"
	"sis4/internal/pb"

	"connectrpc.com/connect"
	log "github.com/sirupsen/logrus"
	"google.golang.org/protobuf/proto"
)

const maxInFlight = 8192

// The mix follows SIS #1: reads dominate (about 9 : 1).
var ops = []struct {
	name   string
	weight int
}{
	{"get_post", 60},
	{"list_comments", 30},
	{"like", 8},
	{"create_comment", 2},
}

type MixConfig struct {
	URL      string
	Password string
	Users    int // seeded users to log in; requests rotate over their tokens
	Target   client.Target
	Rates    []int         // requests per second, one step each
	Step     time.Duration // how long each rate is held
	Bucket   time.Duration // resolution of the timeline
	Retry    bool          // use the client's retry policy
}

type Summary struct {
	Sent    int            `json:"sent"`
	Ok      int            `json:"ok"`
	Errors  map[string]int `json:"errors,omitempty"` // by status code; "dropped" = the generator itself was saturated
	Latency Latency        `json:"latency_ms"`       // successful calls only
}

type StepResult struct {
	Rate int `json:"rate"`
	Summary
	Ops map[string]Summary `json:"ops"`
}

type BucketResult struct {
	T    float64 `json:"t"` // seconds since the start
	Rate int     `json:"rate"`
	Summary
}

type MixResult struct {
	Target    client.Target  `json:"target"`
	Retry     bool           `json:"retry"`
	StartedAt time.Time      `json:"started_at"`
	Steps     []StepResult   `json:"steps"`
	Timeline  []BucketResult `json:"timeline"`
}

type sample struct {
	op      uint8
	code    string // "" = ok
	latency time.Duration
}

func summarizeSamples(samples []sample, op int) Summary {
	out := Summary{}
	var ok []time.Duration
	for _, s := range samples {
		if op >= 0 && int(s.op) != op {
			continue
		}
		out.Sent++
		if s.code == "" {
			ok = append(ok, s.latency)
			continue
		}
		if out.Errors == nil {
			out.Errors = map[string]int{}
		}
		out.Errors[s.code]++
	}
	out.Ok, out.Latency = len(ok), summarize(ok)
	return out
}

// Mix runs the read-heavy mix at each rate in turn. Posts are picked with a
// Zipf distribution (a few posts get most of the traffic), which is what
// makes a cache worth having.
func Mix(ctx context.Context, cfg MixConfig) (*MixResult, error) {
	policy := client.NoRetry
	if cfg.Retry {
		policy = client.RetryPolicy{MaxAttempts: 3, PerAttemptTimeout: time.Second, BaseBackoff: 50 * time.Millisecond, MaxBackoff: 500 * time.Millisecond}
	}
	c := client.New(cfg.URL+"/api/v2", cfg.Target, policy)
	setup := client.New(cfg.URL+"/api/v2", client.TargetJSONH1, client.NoRetry)
	postIds, err := fetchPostIds(ctx, setup, 100_000)
	if err != nil {
		return nil, err
	}
	tokens, err := loginSeedUsers(ctx, setup, cfg.Users, cfg.Password)
	if err != nil {
		return nil, err
	}
	// rand.Zipf is not safe for concurrent use, so the picks are drawn up front.
	zipf := rand.NewZipf(rand.New(rand.NewPCG(7, 2026)), 1.1, 1, uint64(len(postIds)-1))
	picks := make([]uint64, 1<<20)
	for i := range picks {
		picks[i] = postIds[zipf.Uint64()]
	}
	var opTable []uint8
	for i, o := range ops {
		for range o.weight {
			opTable = append(opTable, uint8(i))
		}
	}
	nonce := time.Now().UnixNano()

	call := func(ctx context.Context, i int, op uint8) error {
		ctx, cancel := context.WithTimeout(client.WithToken(ctx, tokens[rand.IntN(len(tokens))]), 2*time.Second)
		defer cancel()
		post := proto.Uint64(picks[rand.IntN(len(picks))])
		var err error
		switch ops[op].name {
		case "get_post":
			_, err = c.Post.GetPost(ctx, &pb.IdRequest{Id: post})
		case "list_comments":
			_, err = c.Comment.ListComments(ctx, &pb.CommentListRequest{PostId: post})
		case "like":
			if rand.IntN(2) == 0 {
				_, err = c.Post.LikePost(ctx, &pb.PostLikeRequest{PostId: post})
			} else {
				_, err = c.Post.UnlikePost(ctx, &pb.PostLikeRequest{PostId: post})
			}
		case "create_comment":
			_, err = c.Comment.CreateComment(ctx, &pb.CommentCreate{
				PostId: post, Body: proto.String(commentBody),
				IdempotencyKey: proto.String(fmt.Sprintf("%d-%d", nonce, i)),
			})
		}
		return err
	}

	res := &MixResult{Target: cfg.Target, Retry: cfg.Retry, StartedAt: time.Now()}
	perBucket := int(cfg.Step / cfg.Bucket)
	sem := make(chan struct{}, maxInFlight)
	var wg sync.WaitGroup
	seq := 0
	for stepNo, rate := range cfg.Rates {
		log.Infof("step %d/%d: %d req/s for %v", stepNo+1, len(cfg.Rates), rate, cfg.Step)
		total := int(float64(rate) * cfg.Step.Seconds())
		samples := make([]sample, total)
		interval := time.Second / time.Duration(rate)
		start := time.Now()
		for i := range total {
			if d := time.Until(start.Add(time.Duration(i) * interval)); d > 0 {
				time.Sleep(d)
			}
			op := opTable[rand.IntN(len(opTable))]
			samples[i].op = op
			select {
			case sem <- struct{}{}:
			default:
				samples[i].code = "dropped"
				continue
			}
			wg.Add(1)
			go func(i, seq int) {
				defer wg.Done()
				defer func() { <-sem }()
				t0 := time.Now()
				if err := call(ctx, seq, op); err != nil {
					samples[i].code = connect.CodeOf(err).String()
					return
				}
				samples[i].latency = time.Since(t0)
			}(i, seq)
			seq++
		}
		wg.Wait() // a step's stragglers finish before the next rate starts

		step := StepResult{Rate: rate, Summary: summarizeSamples(samples, -1), Ops: map[string]Summary{}}
		for i, o := range ops {
			step.Ops[o.name] = summarizeSamples(samples, i)
		}
		res.Steps = append(res.Steps, step)
		for b := range perBucket {
			lo, hi := total*b/perBucket, total*(b+1)/perBucket
			res.Timeline = append(res.Timeline, BucketResult{
				T:    (time.Duration(stepNo)*cfg.Step + time.Duration(b)*cfg.Bucket).Seconds(),
				Rate: rate, Summary: summarizeSamples(samples[lo:hi], -1),
			})
		}
		log.Infof("  ok=%d/%d p50=%.1f p95=%.1f p99=%.1f ms errors=%v",
			step.Ok, step.Sent, step.Latency.P50, step.Latency.P95, step.Latency.P99, step.Errors)
		if ctx.Err() != nil {
			break
		}
	}
	return res, nil
}

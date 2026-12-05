package platform

import (
	"context"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"net"
	"net/http"
	"sync/atomic"
	"time"

	"sis4/internal/backend/handler"
	"sis4/internal/backend/interceptor"
	"sis4/internal/backend/service"
	"sis4/internal/cache"
	"sis4/internal/cloud/storage"
	"sis4/internal/common/config"
	logger "sis4/internal/common/log"
	"sis4/internal/events"
	"sis4/internal/repository/database"

	log "github.com/sirupsen/logrus"
)

// Protocols serves HTTP/1.1 and cleartext HTTP/2 (h2c) on the same port, so
// the gRPC and the JSON-over-HTTP/1.1 clients reach the very same handlers.
func Protocols() *http.Protocols {
	var p http.Protocols
	p.SetHTTP1(true)
	p.SetUnencryptedHTTP2(true)
	return &p
}

type BlogPlatform struct {
	cfg     *config.BlogPlatformConfig
	mux     *http.ServeMux
	server  *http.Server
	running  atomic.Bool
	stopping atomic.Bool
}

// ConnectDependencies opens what every binary needs: PostgreSQL (required;
// retried while it starts) and the Redis cache (optional).
func ConnectDependencies(cfg *config.BlogPlatformConfig) error {
	deadline := time.Now().Add(60 * time.Second)
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := database.Connect(ctx, cfg.Postgres)
		cancel()
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			return err
		}
		log.Warnf("PostgreSQL not ready, retrying: %v", err)
		time.Sleep(time.Second)
	}
	if cfg.Cache.Enabled {
		cache.Connect(cfg.Cache)
	}
	return nil
}

func NewBlogPlatform() Platform {
	cfg := config.GetBlogPlatformConfig()
	logger.InitLogger(cfg.Log.Level)

	if err := ConnectDependencies(cfg); err != nil {
		log.Errorf("Failed to connect PostgreSQL: %v", err)
		return nil
	}
	if cfg.Kafka.Enabled {
		if err := events.ConnectProducer(cfg.Kafka); err != nil {
			log.Errorf("Failed to configure the Kafka producer: %v", err)
			return nil
		}
	}
	log.Infof("Cache enabled: %v, asynchronous likes: %v", cfg.Cache.Enabled, cfg.Kafka.Enabled)

	if cfg.Seed.Enabled {
		if err := service.Seed(context.Background(), cfg.Seed); err != nil {
			log.Errorf("Failed to seed the database: %v", err)
			return nil
		}
	}

	if cfg.S3.Enabled {
		s3, err := connectStorage(&cfg.S3)
		if err != nil {
			log.Errorf("Failed to connect object storage: %v", err)
			return nil
		}
		storage.Set(s3)
		log.Infof("Object storage ready: bucket %q at %s", cfg.S3.Bucket, cfg.S3.Endpoint)
	}

	handler.InitHandlers(cfg)
	apiMux := http.NewServeMux()
	handler.MountAll(apiMux)

	p := &BlogPlatform{cfg: cfg}
	mux := http.NewServeMux()
	mux.Handle(apiPrefix, http.StripPrefix("/api/v2", closeOldConnections(cfg.MaxConnAge, apiMux)))
	// Liveness: the process answers. Kubernetes restarts the pod if it does not.
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	// Readiness: the pod can do useful work. It fails while PostgreSQL is
	// unreachable and during shutdown, and Kubernetes then stops routing to it.
	// Redis and Kafka are not checked: without them the pod still serves reads.
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, r *http.Request) {
		if p.stopping.Load() || database.Ping(r.Context()) != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/stats", stats)
	p.mux = mux
	return p
}

// stats exposes the few numbers the bottleneck analysis needs.
func stats(w http.ResponseWriter, _ *http.Request) {
	_ = json.NewEncoder(w).Encode(map[string]any{
		"pool":          database.Stat(),
		"cache_hits":    cache.Hits.Load(),
		"cache_misses":  cache.Misses.Load(),
		"cache_errors":  cache.Errors.Load(),
		"cache_breaker": cache.BreakerState(),
		"shed":          interceptor.Shed.Load(),
	})
}

type connStartKey struct{}

// closeOldConnections asks an HTTP/1.1 client to reconnect once its connection
// is older than maxAge (+ up to 50 % jitter, so they do not all reconnect at
// once). A Kubernetes Service balances connections, not requests: without
// this, clients that connected before a scale-up would never reach the new
// pods.
func closeOldConnections(maxAge time.Duration, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, ok := r.Context().Value(connStartKey{}).(connStart); ok && r.ProtoMajor == 1 && time.Since(c.at) > c.maxAge {
			w.Header().Set("Connection", "close")
		}
		next.ServeHTTP(w, r)
	})
}

type connStart struct {
	at     time.Time
	maxAge time.Duration
}

// connectStorage retries for a while: the object store may still be starting.
func connectStorage(cfg *config.S3Config) (*storage.S3, error) {
	deadline := time.Now().Add(30 * time.Second)
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		s3, err := storage.NewS3(ctx, cfg)
		cancel()
		if err == nil || time.Now().After(deadline) {
			return s3, err
		}
		log.Warnf("Object storage not ready, retrying: %v", err)
		time.Sleep(time.Second)
	}
}

func (p *BlogPlatform) Start() error {
	addr := ":" + p.cfg.ServePort
	log.Infof("Starting server on %s", addr)

	p.server = &http.Server{
		Addr:         addr,
		Handler:      p.mux,
		Protocols:    Protocols(),
		ConnContext: func(ctx context.Context, _ net.Conn) context.Context {
			age := p.cfg.MaxConnAge + time.Duration(rand.Int64N(int64(p.cfg.MaxConnAge)/2+1))
			return context.WithValue(ctx, connStartKey{}, connStart{time.Now(), age})
		},
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	errChan := make(chan error, 1)
	go func() {
		p.running.Store(true)
		if err := p.server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errChan <- err
		}
		p.running.Store(false)
	}()

	select {
	case err := <-errChan:
		return err
	case <-time.After(100 * time.Millisecond):
		log.Infof("Server started successfully on %s", addr)
		return nil
	}
}

func (p *BlogPlatform) Stop() error {
	if p.server == nil {
		return errors.New("server is not running or not initialized")
	}
	// Graceful shutdown: fail readiness first, then let requests in flight
	// finish (up to 10 s) before the process exits.
	p.stopping.Store(true)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := p.server.Shutdown(ctx)
	events.CloseProducer()
	database.Close()
	return err
}

func (p *BlogPlatform) IsRunning() bool {
	return p.running.Load()
}

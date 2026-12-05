package config

import "time"

type LogConfig struct {
	Level string `yaml:"level" default:"INFO"`
}

type SeedConfig struct {
	Enabled         bool   `yaml:"enabled"`
	Posts           int    `yaml:"posts"             default:"1000"`
	CommentsPerPost int    `yaml:"comments_per_post" default:"50"`
	Users           int    `yaml:"users"             default:"100"`
	UserPassword    string `yaml:"user_password"     default:"lab-password"` // every seeded user's password (lab only)
}

// JWTConfig signs access tokens (HS256). The secret is overridden by the
// JWT_SECRET environment variable when it is set.
type JWTConfig struct {
	Secret     string        `yaml:"secret"      default:"lab-only-secret-change-me"`
	Issuer     string        `yaml:"issuer"      default:"blog-platform"`
	AccessTTL  time.Duration `yaml:"access_ttl"  default:"15m"`
	RefreshTTL time.Duration `yaml:"refresh_ttl" default:"720h"`
}

// S3Config points at the object store holding images. Endpoint is what the
// server dials; PublicEndpoint is what presigned and image URLs carry, since a
// browser cannot resolve the in-cluster host name.
type S3Config struct {
	Enabled        bool          `yaml:"enabled"`
	Endpoint       string        `yaml:"endpoint"        default:"http://localhost:9000"`
	PublicEndpoint string        `yaml:"public_endpoint" default:"http://localhost:9000"`
	Region         string        `yaml:"region"          default:"us-east-1"`
	AccessKey      string        `yaml:"access_key"`
	SecretKey      string        `yaml:"secret_key"`
	Bucket         string        `yaml:"bucket"          default:"images"`
	PresignTTL     time.Duration `yaml:"presign_ttl"     default:"10m"`
	MaxUploadBytes int64         `yaml:"max_upload_bytes" default:"5242880"` // 5 MB per image
}

// PostgresConfig: every pod opens its own pool, so pods x MaxConns must stay
// below the server's max_connections. DATABASE_URL overrides URL.
type PostgresConfig struct {
	URL      string `yaml:"url"       default:"postgres://blog:blog@localhost:5432/blog"`
	MaxConns int32  `yaml:"max_conns" default:"10"`
}

// CacheConfig is the Redis cache in front of PostgreSQL. CACHE_ENABLED
// overrides Enabled. TTLs bound how stale a read can be if an invalidation is
// lost.
type CacheConfig struct {
	Enabled     bool          `yaml:"enabled"`
	Addr        string        `yaml:"addr"         default:"localhost:6379"`
	Timeout     time.Duration `yaml:"timeout"      default:"100ms"` // per Redis command
	PostTTL     time.Duration `yaml:"post_ttl"     default:"60s"`
	CommentsTTL time.Duration `yaml:"comments_ttl" default:"15s"`
}

// KafkaConfig: with Enabled, a like is published as an event and applied by
// the like worker; without it, the like is written to PostgreSQL in the
// request. ASYNC_LIKES overrides Enabled.
type KafkaConfig struct {
	Enabled bool          `yaml:"enabled"`
	Brokers []string      `yaml:"brokers" default:"[\"localhost:9092\"]"`
	Topic   string        `yaml:"topic"   default:"post-likes"`
	Group   string        `yaml:"group"   default:"like-worker"`
	Timeout time.Duration `yaml:"timeout" default:"1s"` // per publish
}

type BlogPlatformConfig struct {
	Log         LogConfig      `yaml:"log"`
	ServePort   string         `yaml:"port"          default:"8080"`
	RpcTimeout  time.Duration  `yaml:"rpc_timeout"   default:"2s"`  // server-side cap on every RPC
	MaxInFlight int            `yaml:"max_in_flight" default:"200"` // requests served at once; the rest are refused
	MaxConnAge  time.Duration  `yaml:"max_conn_age"  default:"20s"` // HTTP/1.1 connections are closed after this
	Seed        SeedConfig     `yaml:"seed"`
	JWT         JWTConfig      `yaml:"jwt"`
	S3          S3Config       `yaml:"s3"`
	Postgres    PostgresConfig `yaml:"postgres"`
	Cache       CacheConfig    `yaml:"cache"`
	Kafka       KafkaConfig    `yaml:"kafka"`
}

func GetBlogPlatformConfig() *BlogPlatformConfig {
	return GetConfig[BlogPlatformConfig]()
}

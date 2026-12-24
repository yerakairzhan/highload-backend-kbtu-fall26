# Rate limiter

**Functional requirements:**

- Limits a user's request rate by key (user + endpoint) and rule
- Applies different limits per user group, e.g. free 100 req/min, premium 1000 req/min
- Returns 429 with `Retry-After` when the limit is exceeded
- Anonymous users are limited by IP (softer limit: one IP can hide many people)

**Out of scope:** billing, auth, dashboard for rules

**Non-functional requirements:**

- Latency: p99 < 2 ms added by the limiter itself
- Works across all gateways (one shared limit, not one per gateway)
- Speed > accuracy
- On Redis failure: fail-open by default, fail-closed for sensitive endpoints (login, payments)
- Availability: 99.99%
- Scale: 34,500 RPS peak

**Estimations:**

Assumptions: 10M DAU, 100 requests/user/day, peak = 3x average, 2 Redis commands per check.

- Average RPS = 10M * 100 / 86400 ~= 11,500
- Peak RPS = 11,500 * 3 = 34,500
- Redis ops at peak = 34,500 * 2 = 69,000 ops/s
- Bytes per counter = key name ~20 B + count 8 B + Redis overhead ~50 B ~= 80 B, rounded up to 100 B
- Memory, worst case (every daily user active at once, 1 counter each) = 10M * 100 B = 1 GB
- With 5 limited endpoints per user = 5 GB

Conclusion: memory fits on one node. Load is the tighter limit: 69k of ~100k ops/s leaves little headroom, so we shard for writes, not for memory. With 3 shards each takes ~23k ops/s.

**Entity design:**

Rule (config, few rows, rarely changes)
- user_group   (who: free, premium, anonymous)
- endpoint     (where)
- limit        (how many requests)
- window       (per what time, e.g. 60 s)
- fail_mode    (open | closed)

Counter (Redis, millions of keys, changes on every request)
- key: `rl:{user_id or ip}:{endpoint}`
- count
- TTL = `window` of the rule, set when the counter is created

Decisions:
- A counter is a rule applied to one user on one endpoint for one window. Limit and group are not copied into it; they live in the rule.
- `window` is the setting, TTL is that setting applied to one key. When the TTL ends, Redis deletes the key, so memory does not grow forever.
- Algorithm: fixed window (one counter) over sliding log, because it is fast and small; the cost is up to 2x the limit at a window boundary. Acceptable, since speed > accuracy.
- Shard key: hash(user_id or ip), so all counters of a user are on one shard and users spread evenly.

**API** (internal: called by the gateway, not by the user):

```
check(user_id | ip, user_group, endpoint)
  -> { allowed, remaining, retry_after? }

Client sees on reject: 429 Too Many Requests, Retry-After: <seconds>
```

Why pass `user_group` if we know `user_id`: looking it up means an extra trip to the user DB, and the budget is 2 ms. The gateway already has the group from the auth token.

**High-level design:**

```mermaid
flowchart LR
  C[Client] --> LB[Load balancer]
  LB --> G["API gateways<br/>limiter module + rules cache"]
  G -->|allowed| S[Services]
  G -->|count| R[("Redis shards<br/>master + replica each")]
  DB[(Rules DB / config)] -->|refresh every minute| G
```

```mermaid
sequenceDiagram
  participant C as Client
  participant G as Gateway + limiter
  participant R as Redis shard
  participant S as Service
  C->>G: request
  G->>G: find rule in local cache
  G->>R: INCR counter, set TTL if new (atomic)
  R-->>G: count
  alt count <= limit
    G->>S: forward
    S-->>C: response
  else count > limit
    G-->>C: 429 + Retry-After
  end
```

Why each box:
- Limiter inside the gateway: no extra network hop to a separate service.
- Shared Redis: with counters in gateway memory, 5 gateways would let a user make 5 * 100 = 500 requests.
- Rules cached in the gateway: they are few and rarely change. The cost: a new rule applies up to 1 minute late.
- INCR and TTL run atomically (Lua script): if the gateway died between them, the counter would never expire and the user would stay blocked.

**Trade-offs and failures:**

- Sharding vs replicas: replicas help reads and failover; sharding helps writes and memory. Every check is a write, so we shard for load and keep a replica per shard for failover.
- Redis shard dies: its replica becomes master. Replication is asynchronous, so a few recent counts may be lost.
- Redis unavailable, fail-open: requests pass, but there is no limit during the outage. Good for a feed.
- Redis unavailable, fail-closed: requests are rejected, so the endpoint is down for users of that shard. Right for login, where the limit stops password guessing. This makes a replica with automatic failover mandatory.

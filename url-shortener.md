**Functional requirements:**

- Client submits a long URL and receives a short one
- Client opens the short URL and is redirected to the long one
- Client can set a TTL (default: 1 week)
- Client can set a custom alias (must be unique, 409 on conflict)

**Out of scope:**

- Auth
- Subscriptions
- Editing or deleting a link
- Click analytics
- Malicious URL checks

**Non-functional requirements:**

- Availability: 99.99% (redirect matters most)
- Latency: redirect p99 < 100 ms, create p99 < 300 ms
- Durability: a created link is never lost before its TTL
- Consistency: alias is globally unique; a new link works immediately after creation (read-your-write); otherwise eventual is fine
- Expired or unknown code: 404 (expired codes are not reused)
- Read-heavy: read:write = 100:1

**Estimations:**

Assumptions: 1M DAU, 20 requests/user/day, read:write = 100:1, long URL ~100 B, code ~10 B, metadata (created_at, expires_at) and overhead ~50 B -> ~160 B/link.

- Total RPS = 1M * 20 / 86400 ~= 231
- Peak RPS = 231 * 3 ~= 693
- Write RPS = 231 / 101 ~= 2.3 (peak ~7)
- Read RPS = 231 * 100 / 101 ~= 229 (peak ~690)
- New links/day = 1M * 20 / 101 ~= 200k
- Storage/day = 200k * 160 B ~= 32 MB
- Storage/year = 32 MB * 365 ~= 12 GB; 5 years ~= 60 GB
- Links in 5 years = 200k * 365 * 5 ~= 365M
- Code length: 62^5 = 916M >= 365M, so 5 chars is enough; use 6 (62^6 ~= 57B) for headroom

Conclusion: at this scale one DB node holds the data (60 GB) and the load (~700 RPS peak); a cache and replicas are for availability and latency, not for capacity.

**Entity design:**

Link
- code varchar(16) PK   (generated code or custom alias share one key space, so PK uniqueness gives alias conflict -> 409)
- long_url varchar(2048)
- created_at timestamp
- expires_at timestamp (indexed, for cleanup)

Decisions:
- Main query: get by `code` (point lookup, no joins) -> key-value access pattern.
- DB: key-value / NoSQL with native TTL (e.g. DynamoDB, Cassandra, Redis as store) fits best; Postgres also works at 60 GB / 700 RPS. Choice: key-value with TTL, because expiry is then free.
- Shard key: hash(code), matches the only query.
- Expiry: lazy check of `expires_at` on read (return 404) + background cleanup (or DB TTL).
- Code space: 6 chars base62; custom alias in the same key space (7-16 chars, so it never equals a 6-char generated code; reserved words like `api` are rejected).

**API:**

```
POST /v1/links
Request:  { long_url, alias?, ttl_days? }     // ttl_days 1..365, default 7; long_url <= 2048 chars
Response: 201 { code, short_url, expires_at }
Errors:   400 (invalid URL / ttl / alias), 409 (alias taken), 429
Retry:    a repeated request creates a new link (no dedup by long_url)

GET /{code}
Response: 302 Location: <long_url>
Errors:   404 (unknown or expired)
```

Why 302, not 301: a 301 is cached by the browser forever, so TTL stops working and we lose control of the link. 302 sends every visit to us; the cost is more redirect traffic, which is fine at ~700 RPS peak.

Why `/{code}` without `/v1`: users open the short URL directly; only the create API is versioned.

**Code generation: counter + base62**

- How it works: a counter value `n` is obfuscated, then encoded in base62 and padded to 6 chars. Different `n` always give different codes, so there are no collisions among generated codes and no retries.
- Several servers: each app server takes a range of 1000 numbers from a coordinator (Redis `INCRBY 1000` or a DB row) and hands them out locally, with no network call per link. At ~7 peak write RPS one range lasts minutes. If a server dies, the rest of its range is lost; that is fine (57B codes available, 365M needed).
- Predictability: sequential codes (`000001`, `000002`) let anyone enumerate every link. Fix: `code = base62((n * K) mod 62^6)` with `K` coprime to 62^6 (K odd and not a multiple of 31). It is a bijection, so uniqueness is kept and order is hidden. Not cryptographic; good enough for a shortener.
- Alias conflict: aliases must be 7-16 chars, generated codes are exactly 6, so the two never overlap. As a safety net every insert is conditional (`insert if not exists`); on conflict take the next number (generated) or return 409 (alias).
- Counter loss: if the coordinator loses state and restarts from a smaller value, the conditional insert rejects the used codes and the server skips ahead, so no link is overwritten. The counter lives in durable storage with a replica.

**High-level design:**

```mermaid
flowchart LR
    C[Client] --> LB[Load Balancer + rate limit]
    LB --> APP[App servers, stateless]
    APP -->|redirect: read, create: write| R[(Redis cache)]
    APP -->|miss / create| DB[(Key-value DB, sharded by hash code, replicated)]
    APP -->|get range of 1000| CNT[(Counter coordinator: Redis/DB, replicated)]
```

Why each box exists:

| Box | Problem it solves |
|---|---|
| Load balancer | Spread ~700 peak RPS, survive an app node failure; rate limit stops abuse (429) |
| Stateless app servers | Scale by adding nodes; hold only an in-memory counter range |
| Redis cache (cache-aside) | 100:1 reads; hot links served in ~1 ms, redirect p99 < 100 ms |
| Key-value DB, shard by hash(code), replicas | Durability and availability; one lookup per code; native TTL removes expired rows |
| Counter coordinator | Hands out unique number ranges so servers never coordinate per request |

Create flow (write path):
```mermaid
sequenceDiagram
    participant C as Client
    participant A as App
    participant K as Counter
    participant D as DB
    participant R as Redis
    C->>A: POST /v1/links {long_url, alias?, ttl}
    A->>A: validate URL / ttl / alias
    alt no alias
        A->>K: get range (only when local range is empty)
        A->>A: code = encode(obfuscate(n))
    end
    A->>D: insert if not exists (code, long_url, expires_at)
    D-->>A: ok / conflict
    A->>R: set code (only if inserted)
    A-->>C: 201 {code, short_url, expires_at} (or 409 for alias)
```

Redirect flow (read path):
```mermaid
sequenceDiagram
    participant C as Client
    participant A as App
    participant R as Redis
    participant D as DB
    C->>A: GET /{code}
    A->>R: get code
    alt cache hit
        R-->>A: long_url, expires_at
    else miss
        A->>D: get code
        D-->>A: long_url, expires_at (or none)
        A->>R: set (TTL = min(remaining life, 1h))
    end
    A-->>C: 302 Location (or 404 if missing / expired)
```

Key decisions:
- Cache TTL never exceeds the link's remaining life, so an expired link cannot be served from cache. Expiry is also checked on read.
- Read-your-write: replicas lag behind the leader, so a link opened right after creation could give 404. On create we also write the link to the cache, so the first reads do not depend on a replica. This also overwrites a cached "not found" for that code. If the cache write fails, the 404 can last until the replica catches up.
- Unknown codes are cached briefly (negative caching, ~1 min) so scanners cannot hammer the DB.
- Redirect needs only cache + DB; the counter is not on the read path, so a counter outage does not break redirects.
- Replication gives 99.99% availability; reads go to replicas, writes to the shard leader.

Failure modes:
- App node dies: LB routes around it; only its unused number range is lost.
- Counter down: existing ranges keep working for a while; new ranges fail until recovery. Reads are unaffected.
- Cache down: reads fall back to the DB (~700 RPS peak is fine for it), latency rises.
- DB shard leader down: failover to a replica; creates on that shard fail briefly.
- Hot link (viral): served from cache; if one Redis key gets too hot, add a short in-process cache in the app.

Not covered / next steps: multi-region, analytics (out of scope), abuse and malicious-URL checks.

# How to learn and do system design

## 1. The framework (use it every time)

Spend time roughly in this proportion: requirements 15%, estimates 10%, entities + API 20%, high-level design 30%, deep dive + trade-offs 25%.

1. **Requirements**
   - Functional: 5-7 features max. Write what is *out of scope*.
   - Non-functional: availability, latency (p99), durability, consistency, scale.
   - Ask "who are the users and how many?" before anything.
2. **Estimates (back-of-envelope)**
   - DAU -> requests/day -> avg RPS (/86400) -> peak RPS (x2-3).
   - Storage/day, storage/year, bandwidth, concurrent connections.
   - Label every number and unit. Write the assumption next to it.
3. **Entities**: nouns, keys, relations, and the 2-3 main access patterns.
4. **API**: one endpoint or event per functional requirement.
5. **High-level design**: start with the simplest version, add boxes only to fix a named problem.
6. **Deep dive**: pick the 2-3 hardest parts (fan-out, hot keys, ordering) and go deep.
7. **Trade-offs and failures**: what breaks, how you detect it, what you'd do next.

## 2. Rules of thumb

- **Every box must answer "what problem does it solve?"** No requirement -> no box.
- **Start simple, then scale.** Client -> server -> DB first.
- **Numbers drive choices.** 1k RPS and 1M RPS are different designs. Do the math before picking a DB.
- **Read-heavy vs write-heavy** decides caching, replicas, DB type.
- **Stateless services, stateful stores.** Stateless scales by adding servers.
- **Shard key = main access pattern.** If you read by `chat_id`, shard by `chat_id`.
- **Persist before ack.** Never confirm what you haven't stored.
- **Retries happen, so make writes idempotent** (client-generated ids).
- **Async for anything the user doesn't wait on** (queues, fan-out, notifications).
- **Big blobs never go through app servers**: presigned upload + object storage + CDN.
- **Cache only what is read often and changes rarely**; say how you invalidate.
- **Cursor pagination, not offset.**
- **Always name the failure mode**: node dies, network splits, queue backs up, hot key, thundering herd.
- **No perfect design.** Say "I chose X over Y because Z; the cost is W."

## 3. Numbers to memorize

- 1 day = 86,400 s; 1M requests/day ~= 12 RPS; 1B/day ~= 12k RPS.
- 99.9% = 8.8 h downtime/year; 99.99% = 52 min; 99.999% = 5 min.
- Memory read ~100 ns; SSD read ~100 us; same-DC round trip ~0.5 ms; cross-continent ~150 ms.
- Rough single-node capacity: Postgres/MySQL ~ 5-10k simple QPS; Redis ~ 100k ops/s; Kafka partition ~ 10-50 MB/s; one server ~ 100k idle WebSocket connections.
- Sizes: char 1 B, int 4 B, uuid 16 B, tweet-sized text ~ 300 B, compressed photo ~ 200 KB-3 MB, 1 min video ~ 10-50 MB.

## 4. Building-block cheat sheet (when to use what)

| Need | Tool | Why / catch |
|---|---|---|
| Relational data, transactions | Postgres/MySQL | Hard to shard, ~10k QPS/node |
| Huge write volume, lookup by key | Cassandra/Scylla/DynamoDB | Model by query; weak joins |
| Cache, sessions, presence, rate limits | Redis | In-memory, mind eviction + invalidation |
| Decouple, buffer, fan-out, ordering | Kafka / queue | Order only within a partition |
| Files, media | Object storage (S3) + CDN | Cheap, not for small random writes |
| Full-text search | Elasticsearch | Secondary index, not source of truth |
| Real-time push to clients | WebSocket / SSE | Stateful, needs a routing layer |
| Entry point, auth, rate limit | API gateway / LB | Don't put business logic here |
| Time series, metrics | ClickHouse / Prometheus | Append-only, aggregation |

## 5. Core concepts to study (in this order)

1. Latency vs throughput, percentiles (p50/p99)
2. Load balancing (L4/L7), horizontal vs vertical scaling
3. Caching (cache-aside, write-through, TTL, eviction)
4. Replication (leader/follower), sharding, consistent hashing
5. CAP, consistency models (strong, eventual), quorum
6. Queues and streams, delivery semantics (at-most/at-least/exactly-once), idempotency
7. Indexes, SQL vs NoSQL, data modeling by access pattern
8. Rate limiting, backpressure, circuit breakers, retries with jitter
9. Observability: logs, metrics, traces, alerts
10. Security basics: auth tokens, encryption in transit/at rest, E2EE

## 6. How to practice

1. **Learn the pattern, not the answer.** Most systems are variations of ~10 problems:
   - URL shortener, rate limiter, key-value store (storage and ids)
   - News feed / Twitter, notification system (fan-out)
   - Chat / WhatsApp (real-time + delivery)
   - YouTube / Instagram (media pipeline + CDN)
   - Uber (geo + matching), search autocomplete, web crawler
   - Distributed cache, payment system (consistency)
2. **Per problem, do this loop:**
   1. Try it alone on paper (45 min) with the framework above.
   2. Compare with a reference.
   3. Write down what you missed and *why* you missed it.
   4. Redo it from memory a week later.
3. **Draw everything.** Keep one `flowchart` and one `sequenceDiagram` per design (Mermaid in markdown).
4. **Explain out loud** to a friend or rubber duck. If you can't explain a box, you don't understand it.
5. **Ask the "what if" questions** on your own design:
   - What if this component dies?
   - What if traffic is 10x?
   - What if one key is hot?
   - What if the network drops the response and the client retries?
   - What if two users do this at the same time?
6. **Study real systems**: engineering blogs (Discord, WhatsApp, Uber, Netflix, Instagram), and papers (Dynamo, Bigtable, Kafka, Raft overview).

## 7. Common mistakes

- Jumping to boxes before requirements and numbers.
- Unit/arithmetic slips (M vs k, bytes vs bits), which produce designs off by 1000x.
- Using one DB for everything.
- Buzzword stacking: Kafka, Redis, microservices with no reason.
- Ignoring failures and retries.
- Forgetting the offline / reconnect case.
- Never saying what is out of scope.
- Designing only the happy path.
- Not stating trade-offs.

## 8. Self-review checklist

- [ ] Out-of-scope listed
- [ ] Every number has an assumption and a unit
- [ ] Every functional requirement has an API
- [ ] Shard key matches the main query
- [ ] Every box has a stated reason
- [ ] Write path: persist before ack, idempotent
- [ ] Offline and failure cases drawn
- [ ] Hot-key / bottleneck identified
- [ ] Trade-offs written ("X over Y because Z, cost W")

## 9. Suggested resources

- Book: *Designing Data-Intensive Applications* (Kleppmann). The best single source; read chapters 1-3, 5-6, 11 first.
- Book: *System Design Interview* vol. 1 and 2 (Alex Xu) for the worked problems.
- Engineering blogs of companies you admire, plus the *High Scalability* archive.
- Practice by drawing your own version of each design above.

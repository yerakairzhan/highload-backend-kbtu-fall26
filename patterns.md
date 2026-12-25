# System design patterns: how to choose

Format of every answer: **what + why + what it costs**.

## 1. Database

Start with Postgres. Leave it only when you can name the reason.

Five questions: main query? transactions? writes per second? how much data and for how long? what if the last second is lost?

| Type | Examples | When | Cost |
|---|---|---|---|
| Relational | Postgres, MySQL | relations, transactions (bank, orders) | writes go through one leader (~5-10k/s) |
| Distributed SQL | Spanner, CockroachDB | transactions, but one node is not enough | slower writes, complex |
| Document | MongoDB | objects with different fields (catalog) | the code keeps the schema in order. Alternative: Postgres JSONB |
| Key-value | DynamoDB, Redis | only get / put by key (sessions, cart) | no other queries |
| Wide-column | Cassandra, ScyllaDB | huge writes, read by key and time (chats) | no JOIN, tables are built for one query |
| Time-series | TimescaleDB, InfluxDB | metrics by time | narrow use |
| OLAP | ClickHouse, BigQuery | sums over billions of rows, GPS and sensor data | insert in batches, bad at updates and single rows |
| Search | Elasticsearch | text search, filters | a copy, must be synced |
| Graph | Neo4j | links in several steps (antifraud) | one more DB. 1-2 steps: JOIN is enough |
| Vector | pgvector, Qdrant | "find similar" | approximate results |
| Coordination | etcd, ZooKeeper | leader election, configs | only small data |
| Object storage | S3 + CDN | photos, video, files | no queries inside a file |

- Big systems use several DBs: one is the source of truth, the others are copies.
- Small project: Postgres alone does orders, search and reports.

## 2. Cache, replicas, shards

What is running out?

| Problem | Use | Cost |
|---|---|---|
| Same data is read many times | cache | data can be old |
| Many different reads, or must survive a crash | replicas | lag behind the leader, writes are not faster |
| Many writes, or data does not fit | shards | cross-shard queries are slow, very hard to undo |

Order: indexes -> cache -> replicas -> bigger server -> shards. If writes are the problem, cache and replicas do not help.

**Replicas:** async = fast, but the last writes can be lost. Sync = safe, but slower (money). Replication lag: read your own fresh data from the leader.

**Shard key** = field from the main query + even load + many different values.

- Two main queries = two copies of the data. Orders by `buyer_id`, a copy by `seller_id` updated through a queue.
- Date as a key: all of today's writes hit one shard. Use `(date, bucket)`.
- `country` as a key: hot shard, and few values, so it cannot be split further.
- One huge client (Slack workspace): shard by `channel_id`, not by the client.
- Transaction across two shards: 2PC (strict, but locks both while waiting) or saga (step by step, with a refund step if it fails).
- `hash % N`: adding a shard moves almost everything. Consistent hashing moves only a small part.

## 3. Cache

Use when: read often + changes rarely + slightly old is fine.
Do not use: balance during a transfer, data that is read only once.

Cache-aside: look in cache -> miss -> read DB -> save with TTL. Freshness: TTL + delete on update.

| Failure | What happened | Fix |
|---|---|---|
| Stampede | a popular key expired, everyone goes to the DB | one request loads it, others wait |
| Avalanche | many keys expired at the same moment | random TTL |
| Penetration | requests for things that do not exist | cache "not found"; for random ids: Bloom filter + rate limiter |
| Hot key | millions read one key | short copy in server memory |

Check: if Redis dies, will the DB survive?

## 4. Talking to the client

Who starts the conversation, and how often? Take the simplest one that fits.

| Way | When | Example |
|---|---|---|
| HTTP | ask and get an answer | profile, order |
| Polling | rare updates, delay is fine | pizza status, report export |
| Polling + CDN | same answer for millions | match score, queue number |
| SSE | only the server talks | live feed, AI answer |
| WebSocket | both talk, often | chat, chess, Google Docs |
| WebRTC | voice and video | calls |
| Push (APNs, FCM) | the app is closed | "taxi is here" |
| Webhook | server to server | "payment done" |

WebSocket cost: remember who is connected where, reconnect, load missed messages.

## 5. Queues

Use when: slow work, bursts, or one event for many readers.
Do not use: the user needs the answer now, or the load is small.

- RabbitMQ / SQS = to-do list: done and removed. Background tasks.
- Kafka = journal: records stay, many readers, can be read again. Event streams.
- Messages can come twice -> idempotency key.
- A queue helps with a burst, not with constant overload. 1,200 in and 1,000 out per second -> add workers.
- Save to DB and send an event together -> outbox.

## 6. Consistency and races

What if the user sees data that is 5 seconds old? Nothing bad -> eventual. We lose money -> strong.

**Two people want the same thing (race):**

| Way | When |
|---|---|
| Conditional update `UPDATE ... WHERE stock > 0` | the check fits in one query (promo code, tickets) |
| Pessimistic lock `SELECT ... FOR UPDATE` | read, calculate in code, write; conflicts are often |
| Optimistic lock (`version`) | conflicts are rare (two managers edit a card) |
| Hold with `expires_at` | minutes pass between steps (hotel, tickets) |

**One person repeats the same request:** idempotency key.

Never keep a lock while a person thinks or pays.

## 7. Fan-out: push or pull

This is a strategy, not a tool: when does the system do the heavy work?

- Push: on write. Put a copy into each reader's feed. Reading is fast.
- Pull: on read. Keep one copy, build the feed when it is opened. Writing is cheap.

Count the copies for one event:

1. Small system -> plain `SELECT`
2. Always few readers -> push (family album)
3. Always millions -> pull (Telegram channel, weather)
4. Both kinds of authors -> hybrid (Twitter, YouTube)

## 8. Bursts and failures

Something will break. Will it break everything else?

| Way | Saves from |
|---|---|
| Timeout | a slow neighbour holds all my threads |
| Retry with growing random pauses | a short failure |
| Circuit breaker | hitting a service that is already down |
| Rate limiter | one greedy client |
| Waiting room | a crowd at the start of sales |
| Fallback | a small part breaks the whole page |

Retry trap: everyone repeats at once and finishes off a weak service. Limit the tries, and repeat only what is safe to repeat.

## One-line summary

- Same reads -> cache. Many reads -> replicas. Many writes or too much data -> shards.
- Shard key = main query. Two main queries = two copies.
- Race -> conditional update, version, hold. Repeat -> idempotency key.
- Few readers -> push. Millions -> pull. Both -> hybrid.
- Burst -> queue. Constant overload -> more workers.
- Never trust the client about money.

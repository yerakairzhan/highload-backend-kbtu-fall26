**Functional requirements:**

- See a feed: posts of people I follow, newest first
- Create a post with a photo and a description

**Out of scope:**

- Follow/unfollow API (the follow graph exists and is read-only for us), auth (user id comes from the JWT), likes, comments, chat, stories, settings

**Non-functional requirements:**

- Availability: 99.99%
- Latency: feed p99 < 1000 ms; create post p99 < 2 s (photo upload excluded)
- Durability: a published post and its photo are never lost
- Consistency: eventual; a new post may take a few seconds to show in followers' feeds
- Read-heavy: ~140:1

**Estimations:**

Assumptions: 1B DAU, 20 requests/user/day, 50 posts/user/year, 100 followers and 100 followings per user, 2 MB per post (photo + text).

- Total RPS = 1B * 20 / 86400 ~= 231k
- Peak RPS = 231k * 3 ~= 693k
- Posts/day = 1B * 50 / 365 ~= 137M
- Write RPS = 137M / 86400 ~= 1.6k (peak ~4.8k)
- Read RPS ~= 229k (ratio ~140:1)
- Storage/year = 50B posts * 2 MB = 100 PB (photo storage, object store + CDN); 5 years ~= 500 PB
- Feed by pull (build on read): 231k * 100 followings = 23M index lookups/s -> ~2,300 DB nodes at ~10k/s each. Too expensive.
- Feed by push (build on write): 1.6k posts/s * 100 followers = 160k feed inserts/s (peak ~480k). ~145x cheaper than pull.
- Feed storage: keep the latest ~500 entries per user, 24 B each: 1B * 500 * 24 B ~= 12 TB.
- Celebrity: 100M followers -> 100M inserts from one post, ~1M times a normal post (~17 min at 100k inserts/s). Push does not work for them.

**Main query:** posts of users I follow, newest first, paginated.

- Pull: 1 lookup for followings + ~100 lookups (one per followee) + merge. Scatter-gather over up to 100 shards, so p99 is set by the slowest shard.
- Push: 1 lookup (top 20 of my precomputed feed).
- Decision: hybrid fan-out. Push for normal authors, pull for celebrities (> ~10k followers), because reads are ~140x more frequent than writes. Cost: more complex read path (merge celebrity posts), delayed fan-out, extra storage for feeds.

**Entity design:**

User
- id PK
- username
- created_at

Post
- id PK (time-sortable, Snowflake)
- user_id FK
- description
- image_url
- created_at

PostsByAuthor (index table: which posts did this author write)
- user_id (partition key)
- post_id (sort key, newest first)

Follow
- follower_id FK
- followee_id FK
- PK (follower_id, followee_id); index on followee_id (who are my followers, for fan-out)

Feed (precomputed timeline, one row per user per post)
- user_id (partition key)
- post_id
- created_at (sort key, newest first)
- capped at ~500 per user

Access patterns:
- Feed: top 20 of Feed by user_id
- Post by id
- Followers of X (fan-out), followings of Y (celebrity list)
- Posts of celebrity C, newest first: PostsByAuthor by user_id (one shard), then the posts by id

**API design:**

```
POST /v1/media
Request:  { size, content_type }
Response: 201 { media_id, upload_url }          // client uploads the photo straight to object storage

POST /v1/posts
Request:  { media_id, description }             // user id from JWT
Response: 201 { post_id, created_at }
Errors:   400, 401, 429

GET /v1/feed?cursor={cursor}&limit=20
Response: 200 { posts[{ post_id, author{id, username}, image_url, description, created_at }], next_cursor }
Errors:   401, 429
```

Cursor pagination (by created_at/post_id), not offset: new posts keep arriving while the user scrolls.

**High-level design:**

```mermaid
flowchart LR
    C[Client] --> LB[Load Balancer / API Gateway]
    C -->|upload via presigned URL| OBJ[(Object Storage)]
    C -->|download photos| CDN[CDN] --> OBJ

    LB --> PS[Post Service]
    PS --> PDB[(Posts DB: Cassandra/Dynamo, posts by post_id + PostsByAuthor by user_id)]
    PDB -->|outbox relay| Q[[Queue: Kafka]]
    Q --> W[Fan-out Workers]
    W --> FG[(Follow Graph: Postgres + replicas)]
    W --> FD[(Feed Store: Redis sorted set / Cassandra, key user_id)]

    LB --> FS[Feed Service]
    FS --> FD
    FS --> POSTCACHE[(Post Cache: Redis)]
    POSTCACHE --> PDB
    FS --> FG
```

| Box | Problem it solves |
|---|---|
| Object storage + CDN, presigned upload | 100 PB/year of photos never go through app servers; fast global download |
| Load balancer / API gateway | 693k peak RPS, rate limit, survive node failure |
| Post Service | Stores the post and returns fast; the rest happens asynchronously |
| Queue + fan-out workers | Fan-out of 160k inserts/s (and bursts) must not block the author |
| Feed Store (key user_id, sorted by time) | Feed read becomes 1 lookup instead of ~100 |
| Post Cache | 230k feed reads/s hit the same popular posts |
| Follow Graph (Postgres) | Relational, small, read-mostly; used by workers and the celebrity pull |
| Posts DB | Huge volume, access by id and by (author, time) |

Publish flow (write path):
```mermaid
sequenceDiagram
    participant C as Client
    participant PS as Post Service
    participant OBJ as Object Storage
    participant DB as Posts DB
    participant Q as Queue
    participant W as Worker
    participant FD as Feed Store
    C->>PS: POST /v1/media
    PS-->>C: media_id, upload_url
    C->>OBJ: upload photo
    C->>PS: POST /v1/posts (media_id, description)
    PS->>DB: save post + PostsByAuthor row + outbox event (one atomic batch)
    PS-->>C: 201 post_id
    DB->>Q: relay sends post_created, retries until Kafka acks
    Q->>W: consume
    alt author has < 10k followers
        W->>W: get followers
        W->>FD: insert (follower, post_id, created_at) for each
    else celebrity
        W->>W: skip (pulled on read)
    end
```

Feed flow (read path):
```mermaid
sequenceDiagram
    participant C as Client
    participant FS as Feed Service
    participant FD as Feed Store
    participant G as Follow Graph
    participant P as Post Cache/DB
    C->>FS: GET /v1/feed
    FS->>FD: top 20 post_ids for me
    FS->>G: my celebrity followings
    FS->>P: recent posts of those celebrities
    FS->>FS: merge by created_at, take 20
    FS->>P: fetch post details
    FS-->>C: posts + next_cursor
```

Key decisions:
- Persist the post before returning 201; fan-out is async, so the feed is eventually consistent (seconds).
- Posts are sharded by post_id, so one author's posts are spread over all shards. PostsByAuthor finds them in one shard. Cost: each publish writes to two tables.
- Outbox: the event is saved together with the post, and a background relay sends it to Kafka. If the service dies after saving, the event is still sent later. The relay may send it twice, which is safe because fan-out is idempotent.
- Fan-out is idempotent: inserting the same (user_id, post_id) twice is a no-op, so a retried message does not duplicate.
- Feed capped at ~500 entries per user; older posts are read directly from Posts DB.
- Inactive users: fan-out only to recently active users, rebuild the feed on their next open.
- Deleted posts / unfollows are filtered at read time, cleaned up later.
- Celebrity threshold (~10k followers) is a tunable setting, not a law.

Failure modes:
- Queue down: posts are saved but not fanned out; creation keeps working, feeds lag; after recovery workers catch up (messages are durable).
- Worker dies mid-fan-out: message is re-delivered; idempotent inserts make the retry safe.
- Feed Store down: fall back to pull for the user (slow, but works) or serve cached feed.
- Post cache down: reads go to Posts DB, higher latency.
- Hot celebrity post: served from the cache/CDN; add a local in-process cache in Feed Service.

Not covered: ranking (the feed is chronological), multi-region, likes/comments, ads.

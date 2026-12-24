# YouTube

**Functional requirements:**

1. Watch a video
2. Like and comment
3. Upload a video to my channel
4. Search videos
5. Recommendation feed

**Out of scope:** auth, live streams, ads and monetization, moderation, subscriptions management

**Non-functional requirements** (4 questions):

1. What is unacceptable for the user? A video that does not open or starts slowly -> availability 99.99%, start in 1-2 s without constant buffering
2. More reads or writes? Read-heavy, ~1000:1
3. On failure, availability or consistency? Availability. Counters and titles may lag (eventual consistency)
4. What must never be lost? Uploaded videos, comments, likes, subscriptions. The watch position may be lost

**Estimations** (users, requests, read:write, storage, traffic, cache):

Assumptions: 1B views/day, 1M uploads/day, average video 100 MB and watched to the end, peak = 4x average.

- View starts = 1B / 86400 ~= 11.6k/s, peak ~46k/s
- Uploads = 1M / 86400 ~= 12/s
- Originals = 1M * 100 MB = 100 TB/day ~= 36 PB/year
- All resolutions (~2x) * 3 copies = 6x -> ~220 PB/year
- Traffic = 1B * 100 MB = 100 PB/day ~= 1.2 TB/s average, peak ~4.6 TB/s

Conclusion: request rate is moderate; storage and traffic are the real problem. So files live in object storage and are served by a CDN, not by our servers.

**Entity design:**

Video (metadata only, shard by id)
- id PK
- channel_id
- title, description
- status (uploading | processing | ready | failed)
- manifest_url   (list of segments and resolutions)
- duration, created_at

Comment: video_id (partition key), id (sort key, newest first), user_id, text, created_at

Like: PK (video_id, user_id), created_at

VideoStats: video_id PK, views, likes (approximate, updated in batches)

WatchPosition: PK (user_id, video_id), seconds

Decisions:
- File and metadata are stored apart, because their nature differs. A video is large, never changes, and is written once. Metadata is small, searched and updated.
- The like itself and the like counter are two things. The like (who liked what) is saved for good; the counter may lag. PK (video_id, user_id) makes a repeated like harmless.

**API:**

```
POST /v1/videos
Request:  { title, description, size }
Response: 201 { video_id, upload_urls[] }     // the client uploads chunks straight to object storage

POST /v1/videos/{id}/complete
Response: 202 { status: processing }          // transcoding continues in the background

GET /v1/videos/{id}
Response: 200 { title, channel, stats, status, manifest_url }

PUT /v1/videos/{id}/like      -> 204          // DELETE removes the like
POST /v1/videos/{id}/comments { text } -> 201 { comment_id }
GET /v1/videos/{id}/comments?cursor=&limit=  -> 200 { items, next_cursor }

GET /v1/search?q=&cursor=     -> 200 { items, next_cursor }
GET /v1/feed?cursor=          -> 200 { items, next_cursor }
```

The video itself comes from the CDN by `manifest_url`, not from our API.

**High-level design:**

```mermaid
flowchart LR
  C[Client] --> AG[API gateway]
  C -->|upload chunks| OBJ[(Object storage)]
  C -->|video segments| CDN[CDN]
  CDN -->|miss| OBJ
  AG --> VS[Video service]
  VS --> RC[(Redis cache)]
  VS --> DB[(Metadata DB, sharded, replicas)]
  DB -->|outbox relay| K[[Kafka]]
  K --> TW[Transcoding workers] --> OBJ
  TW -->|status = ready| DB
  K --> IX[Indexer] --> ES[(Elasticsearch)]
  AG --> SS[Search service] --> ES
  AG --> FS[Feed service] --> RF[(Ready feeds: Redis)]
  JOB[Recommendation jobs] --> RF
  AG -->|view and like events| K
  K --> AGG[Counter workers, batch] --> DB
```

Upload flow:

```mermaid
sequenceDiagram
  participant C as Client
  participant V as Video service
  participant O as Object storage
  participant K as Kafka
  participant W as Transcoding workers
  C->>V: POST /videos
  V-->>C: video_id, upload_urls
  C->>O: upload chunks (a failed chunk is resent alone)
  C->>V: complete
  V->>V: status = processing + outbox event
  V-->>C: 202
  V->>K: relay sends video_uploaded
  K->>W: task
  W->>O: read original, write segments in each resolution
  W->>V: status = ready
```

Watch flow:

```mermaid
sequenceDiagram
  participant C as Client
  participant V as Video service
  participant N as CDN
  participant O as Object storage
  C->>V: GET /videos/{id}
  V-->>C: title, stats, manifest_url (from cache)
  C->>N: GET segment
  alt popular video
    N-->>C: segment from the nearest node
  else rare video
    N->>O: fetch once and cache
    O-->>N: segment
    N-->>C: segment
  end
```

Why each box:
- CDN: copies popular videos close to the viewer. It is replication and caching, not sharding: sharding splits data, a CDN copies it.
- Queue before transcoding: the author gets an answer at once, upload peaks wait in the queue, and if a worker dies, another one takes the task.
- Segments of a few seconds: the video starts before it is fully loaded, and the player changes quality when the network changes.
- Redis (cache-aside): metadata is read ~12k times per second and rarely changes.
- Elasticsearch: inverted index (word -> videos). It is a copy; the metadata DB is the source of truth.

Recommendations: two steps. First pick a few hundred candidates (what similar users watched), then a model ranks them. This is done in advance, because ranking on every app open is slow and expensive. The cost: the feed may be a bit old.

**Caching strategies:**

| Strategy | How it works | Good for / cost |
|---|---|---|
| Cache-aside | App reads cache; on a miss reads DB and fills the cache | Default choice / first read is slow |
| Read-through | The cache itself loads from the DB on a miss | Simpler app / the cache must support it |
| Write-through | Write to cache and DB together | Fresh cache / slower writes |
| Write-back | Write to cache, save to DB later in batches | Very fast writes / data lost if the cache dies |
| Write-around | Write only to DB; the cache fills on read | Data that is rarely read / first read is slow |

Here: metadata uses cache-aside, with TTL 5 min plus delete on update (TTL is the safety net if the delete fails). View counters use the write-back idea: collect, then save in batches.

**Trade-offs and failures:**

- Counters: one DB write per view would hit the same row thousands of times for a viral video. Workers sum events for a few seconds and write once. Cost: the number lags.
- CDN node dies: the viewer goes to another node; the first request there is slower.
- Transcoding fails: retry, then dead letter queue and status = failed. The original is kept, so we can run it again.
- Worker processes a task twice: safe, because it writes the same files to the same paths.
- Metadata cache dies: reads fall to DB replicas, latency grows.
- Elasticsearch dies: search is down, watching still works. The index can be rebuilt from the DB.
- New video is not in search for a few seconds: fine, eventual consistency.

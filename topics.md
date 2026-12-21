# System design topics

Status: [x] done, [ ] todo. One `<topic>.md` per design, built with the framework in `guide.md`.
Draft list (edit freely): the ~10 classic patterns from guide section 6.

| # | Topic | Pattern it teaches | Day | Status |
|---|---|---|---|---|
| 1 | Blog platform | CRUD, indexes, cache (SIS #1) | - | [x] |
| 2 | WhatsApp / chat | Real-time delivery, WebSocket, ordering | - | [x] |
| 3 | URL shortener | ID generation, key-value, read-heavy | 2 | [ ] |
| 4 | Rate limiter | Redis counters, token bucket, backpressure | 4 | [ ] |
| 5 | Key-value store | Consistent hashing, replication, quorum | 2 | [ ] |
| 6 | News feed / Twitter | Fan-out on write vs read, hot keys | 3 | [ ] |
| 7 | Notification system | Queues, retries, idempotency, push | 3 | [ ] |
| 8 | YouTube / Instagram | Presigned upload, transcoding, CDN | 4 | [ ] |
| 9 | Uber | Geo index, matching, location updates | 4 | [ ] |
| 10 | Search autocomplete | Trie, top-K, offline aggregation | 5 | [ ] |
| 11 | Web crawler | Frontier queue, dedup, politeness | 5 | [ ] |
| 12 | Distributed cache | Eviction, invalidation, sharding | 5 | [ ] |
| 13 | Payment system | Consistency, ledger, exactly-once effect | 5 | [ ] |
| 14 | Restaurant platform | Offline-first store node + cloud sync (outbox) | - | [ ] write up from the .excalidraw |

## Loop per topic (from guide section 6)
1. Solo on paper, 45 min, full framework.
2. Compare with a reference.
3. Write what you missed and why.
4. Redo from memory a week later.

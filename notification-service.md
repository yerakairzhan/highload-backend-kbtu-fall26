# Notification service

**Functional requirements:**

- Other services ask to notify a user; the user receives the notification
- Channels: push, SMS, email, in-app
- User preferences: turn off a category (e.g. marketing) per channel
- User sees the notification history and marks a notification as read (in-app only: we cannot know if an SMS was read)

**Out of scope:** auth, template editor, click analytics, building marketing audiences

**Non-functional requirements:**

- Reliability: an accepted notification is not lost (at-least-once delivery). More important than instant delivery
- No duplicates: at-least-once + deduplication by idempotency key = effectively-once
- Priorities: login codes in seconds, marketing may wait minutes
- Survives bursts: marketing sends to all 10M users at once
- Retention: 90 days, then delete or move to cold storage (S3)

**Estimations:**

Assumptions: 10M users, 10 notifications/user/day, ~500 B per record (text ~100 B + ids, status, dates, indexes).

- Notifications/day = 10M * 10 = 100M
- Average RPS = 100M / 86400 ~= 1,150
- Burst = 10M notifications at once; at 5,000 sends/s it drains in ~33 min
- Storage/day = 100M * 500 B = 50 GB
- Storage for 90 days ~= 4.5 TB (a full year would be ~18 TB)

Conclusion: the average load is small, the burst is the problem, so we need a queue (load leveling). Terabytes of history go to a disk database, not to Redis: RAM is too expensive.

**Entity design:**

Notification
- id PK
- user_id           (who receives it)
- source            (service and event that caused it)
- channel           (push | sms | email | in_app)
- category          (security | orders | marketing)
- text
- status            (pending | sent | failed)
- read_at           (null = unread)
- idempotency_key
- created_at

Preference
- user_id, channel, category   PK
- enabled

Decisions:
- Channel = how to deliver, category = what it is about. Both are needed for "no marketing by SMS, but keep login codes".
- No Preference row means the default (enabled). Rows appear only when a user changes something, which saves space.
- Category `security` cannot be turned off.
- Main query: history by user, newest first -> index (user_id, created_at desc), shard key user_id.
- Unique (user_id, idempotency_key) rejects repeated requests.

**API:**

```
POST /v1/notifications          (internal, called by other services)
Headers:  Idempotency-Key
Request:  { user_id, channel, category, text }
Response: 202 { id }            // a repeat with the same key returns the same 202

GET /v1/notifications?cursor=&limit=&status=unread
Response: 200 { items, next_cursor }     // newest first; empty next_cursor = the end

PATCH /v1/notifications/{id}
Request:  { read: true }
Response: 204

GET /v1/preferences
Response: 200 { items }

PATCH /v1/preferences
Request:  { channel, category, enabled }
Response: 204
```

- Why 202, not 201: the notification is accepted and queued, but not sent yet.
- For user endpoints `user_id` comes from the auth token.
- The caller does not send preferences; the service checks them itself.

**High-level design:**

```mermaid
flowchart LR
  A[Other services] -->|POST| N[Notification API]
  U[User app] -->|history, read, preferences| N
  N --> DB[(Notifications + preferences DB)]
  N --> Q[["Queues<br/>per channel and priority"]]
  Q --> W[Workers per channel]
  W -->|update status| DB
  W --> P["Providers<br/>FCM, Twilio, email"]
  W -->|after 5 failed tries| D[[Dead letter queue]]
```

```mermaid
sequenceDiagram
  participant A as Other service
  participant N as Notification API
  participant DB as DB
  participant Q as Queue
  participant W as Worker
  participant P as Provider
  A->>N: POST + Idempotency-Key
  N->>N: validate, check preferences
  N->>DB: save (pending)
  N->>Q: enqueue
  N-->>A: 202
  Q->>W: message
  W->>DB: already sent?
  W->>P: send
  P-->>W: ok
  W->>DB: status = sent
  W->>Q: ack
```

Why each box:
- Queue: absorbs the burst, and keeps a message until the worker sends an ack.
- Queue per channel: a slow SMS provider does not slow down push.
- Queue per priority: login codes do not wait behind 10M marketing messages.
- Workers: stateless, so we add more when a queue grows. A rate limiter per provider keeps us inside its limits.
- Dead letter queue: failed messages are kept for investigation or a later resend, not lost.

**Trade-offs and failures:**

- Provider error: retry with exponential backoff + jitter (1 s, 2 s, 4 s...), up to 5 tries, then DLQ and status = failed.
- Worker dies before sending: no ack, so the queue gives the message to another worker.
- Worker dies after sending but before saving `sent`: the second worker sends a duplicate. The gap is small but cannot be closed on our side, because a sent SMS cannot be rolled back in a transaction. If the provider accepts an idempotency key, we pass ours and it drops the repeat.
- Why not exactly-once: when the provider's answer is lost, we do not know if the SMS arrived. We either repeat (risk a duplicate) or do not (risk a loss). We choose to repeat.
- API dies between "save" and "enqueue": the row stays pending forever. Fix: a background job re-enqueues old pending rows (or the outbox pattern).
- Marketing to 10M users: 10M separate POSTs would hit the DB before the queue helps. Fix: one campaign request, and workers expand it into notifications in batches.

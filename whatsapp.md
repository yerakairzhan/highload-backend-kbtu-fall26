**Functional requirements:**

- Send/receive messages (1:1 and group, text and media)
- Conversation history
- Delivery receipts (sent, delivered, read)
- Online presence (online / last seen)
- Media delivery (photos, video, voice)
- Push notifications for offline users
- Group chats

**Out of scope:**

- Calls
- Auth on a single phone device
- Web/companion device linking
- Statuses/stories
- Backups

**Non-functional requirements:**

- Availability: 99.99%
- Latency: p99 < 200 ms delivery for online users
- Durability: no message loss after server ack
- Delivery: at-least-once + dedup by client_msg_id; ordering guaranteed within a chat
- Real-time bidirectional delivery over a persistent connection (WebSocket)
- End-to-end encryption: server stores only ciphertext

**Back-of-envelope estimates:**

Assumptions: 2B DAU, 200 requests/user/day, 40 messages/user/day, 2 media/user/day, 20% of DAU online at peak.

- Avg RPS = 2B * 200 / 86400 ~= 4.6M
- Peak RPS = 4.6M * 3 ~= 14M
- Text storage = 40 msgs * 100 B = 4 KB/user/day
- Media storage = 2 * 200 KB (compressed) = 400 KB/user/day
- Total ~= 0.4 MB/user/day * 2B = ~0.8 PB/day (media is ~99% of it -> object storage + CDN, only metadata in DB)
- Text only: 4 KB * 2B = 8 TB/day ~= 3 PB/year
- Concurrent connections = 2B * 20% = 400M open sockets; at ~100k per server -> ~4,000 WebSocket servers

**Entity design:**

User
- id PK
- phone_number
- name
- about
- created_at

Device
- id PK
- user_id FK
- push_token
- platform
- public_key (E2EE)
- last_seen

Chat
- id PK
- type [direct, group]
- title (group only)
- status [active, archived]
- created_by FK
- created_at

ChatMember
- chat_id FK
- user_id FK
- role [member, admin]
- joined_at
- last_read_message_id
- PK (chat_id, user_id)

Message
- id PK (time-sortable, e.g. Snowflake)
- chat_id FK
- sender_id FK
- type [text, sticker, image, video, voice]
- ciphertext
- media_id FK (nullable)
- client_msg_id (dedup)
- created_at

MessageReceipt (one row per recipient)
- message_id FK
- user_id FK
- status [delivered, read]
- updated_at
- PK (message_id, user_id)

Media
- id PK
- owner_id FK
- type
- size
- blob_url
- encryption_key_ref

Presence (Redis, not main DB)
- user_id -> online | last_seen (TTL)

Relations: User 1-N ChatMember N-1 Chat 1-N Message 1-N MessageReceipt; Message N-1 Media; User 1-N Device.

Key access patterns:
- Chat history: messages by chat_id, newest first, paginated -> shard by chat_id, cluster by message_id
- My chats: ChatMember by user_id
- Offline inbox: undelivered messages by user_id

**API design:**

Common: `Authorization: Bearer <token>` on every call; the user id comes from the token, never from the body. All lists use cursor pagination. Errors: 401 not logged in, 403 not a chat member, 404 not found, 429 rate limited.

REST:

```
POST /v1/chats
Request:  { type, member_ids[], title? }
Response: 201 { chat_id, created_at }

GET /v1/chats?status=active&limit=20&cursor={cursor}
Response: 200 { chats[{ chat_id, type, title, last_message, unread_count }], next_cursor }

POST /v1/chats/{chat_id}/messages
Request:  { client_msg_id, type, ciphertext, media_id? }
Response: 201 { message_id, created_at }      // retry with same client_msg_id returns the same message

GET /v1/chats/{chat_id}/messages?before={message_id}&limit=50
Response: 200 { messages[], next_cursor }

POST /v1/media
Request:  { type, size }
Response: 201 { media_id, upload_url }        // client uploads the file straight to object storage,
                                              // then sends a normal message with media_id

POST /v1/chats/{chat_id}/receipts
Request:  { up_to_message_id, status: delivered | read }   // one call covers all messages up to this id
Response: 204

POST /v1/devices
Request:  { push_token, platform, public_key }
Response: 201 { device_id }
```

WebSocket: `GET /v1/ws` (upgrade, token auth).

Server -> client:
- `message.ack { client_msg_id, message_id }` (saved on the server = sent)
- `message.new { chat_id, message }`
- `receipt.update { chat_id, message_id, user_id, status }`
- `presence.update { user_id, online, last_seen }`

Client -> server:
- `message.send { client_msg_id, chat_id, type, ciphertext, media_id? }` (main way to send)
- `ack { message_id }` (delivered)
- `typing { chat_id }`
- `presence { online }`

Fallback: if the WebSocket is down, the client sends with `POST /v1/chats/{chat_id}/messages` and the same `client_msg_id`, so a retry does not create a duplicate.
Reconnect: client sends `last_seen_message_id`, server replays what was missed.
Offline users: message goes to the offline inbox and a push notification is sent to their devices.

Message flow:
```
A --message.send--> Server --message.ack (sent)--> A
Server --message.new--> B (WebSocket, or push if offline)
B --ack/receipt(delivered)--> Server --receipt.update--> A
B --receipt(read)--> Server --receipt.update--> A
```

**High-level design:**

```mermaid
flowchart LR
    C[Client] -->|REST: history, chats, media url| AG[API Gateway / LB]
    C <-->|WebSocket| WS[WebSocket Gateways ~4000]
    C -->|upload via presigned URL| S3[(Object Storage)]
    C -->|download| CDN[CDN] --> S3

    AG --> CS[Chat Service]
    WS -->|send message| CS
    CS -->|persist message + outbox event| DB[(Message DB: Cassandra/Scylla, shard by chat_id)]
    DB -->|outbox relay| K[[Kafka, partition by chat_id]]
    CS --> MD[(Meta DB: Postgres - users, chats, members)]

    K --> DW[Delivery Workers]
    DW -->|which gateway holds user?| SS[(Session Store: Redis user_id -> gateway)]
    DW -->|online: route| WS
    DW -->|offline| INB[(Offline Inbox)]
    DW --> NS[Notification Service] --> PUSH[APNs / FCM] --> C

    WS -->|presence, TTL heartbeat| SS
```

Why each box exists:

| Box | Problem it solves |
|---|---|
| WebSocket gateways (stateless logic, stateful connections) | 400M concurrent sockets; scale horizontally, ~100k each |
| Session store (Redis) | A and B sit on different gateways; find B's gateway in O(1). Also holds presence with TTL |
| Message DB (wide-column, shard by chat_id) | ~1M+ msg writes/s avg; history read is "chat X newest first", which matches the partition key. Postgres cannot take this write rate |
| Meta DB (Postgres) | Low-volume relational data: users, chats, members, devices |
| Kafka (partition by chat_id) | Decouples send from fan-out; keeps per-chat ordering; absorbs peaks (14M RPS) |
| Delivery workers | Fan-out: one group message becomes N deliveries without blocking the sender |
| Offline inbox + push | Offline users get the message on reconnect; push wakes the device |
| Object storage + CDN, presigned upload | 0.8 PB/day of media never touches our services |

Flow 1, B online (1:1):
```mermaid
sequenceDiagram
    participant A as Client A
    participant WS1 as Gateway 1
    participant CS as Chat Service
    participant DB as Message DB
    participant K as Kafka
    participant DW as Delivery Worker
    participant SS as Session Store
    participant WS2 as Gateway 2
    participant B as Client B
    A->>WS1: send (client_msg_id)
    WS1->>CS: send
    CS->>DB: persist message + outbox event (one atomic batch)
    CS-->>A: ack (sent)
    DB->>K: relay publishes, retries until Kafka acks
    K->>DW: consume
    DW->>SS: where is B?
    SS-->>DW: Gateway 2
    DW->>WS2: deliver
    WS2->>B: message.new
    B-->>WS2: ack (delivered)
    WS2->>CS: receipt
    CS-->>A: receipt.update
```

Flow 2, B offline: the worker finds no session for B, writes the message to B's offline inbox, and asks the notification service to push via APNs/FCM. On reconnect B sends `last_seen_message_id` and gateway replays from the inbox.

Flow 3, group message: persist once (not per member). The worker reads the member list, looks up each member's gateway in the session store, batches by gateway, and sends one internal call per gateway. Offline members go to the inbox + push. Very large groups: fan-out is done by several workers in parallel, since the sender was already acked.

Key decisions:
- Persist, then ack, then deliver. This gives "no message loss".
- Outbox: the event is saved together with the message, and a background relay sends it to Kafka. If Chat Service dies after saving, B still gets the message. The relay may send it twice, so clients drop repeats by `message_id`.
- Dedup by `client_msg_id` makes at-least-once delivery safe.
- Per-chat ordering comes from partitioning Kafka and the DB by `chat_id` (one partition = one order).
- Gateways hold no business logic, so they can be restarted; clients reconnect and replay.
- E2EE: services only see ciphertext, so no server-side search or content moderation.

Known trade-offs / not covered yet:
- Hot chats (huge groups) overload one partition.
- Region failover and multi-region routing.
- Gateway failure: 100k clients reconnect at once (reconnect storm, needs jittered backoff).
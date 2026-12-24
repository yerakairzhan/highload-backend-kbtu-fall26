# Discord

**Functional requirements:**

1. Create and join a call
2. Create and join a channel
3. Have friends
4. Send a message with text or an image
5. Read messages of a channel

**Out of scope:** servers (guilds), screen sharing, video, recording, subscriptions, push notifications, settings, friend and join requests

**Non-functional requirements** (4 questions):

1. What is unacceptable for the user? Voice delay and lost messages -> audio delay < 200 ms, joining a call p99 < 500 ms, send p99 < 100 ms, receive p99 < 300 ms, availability 99.99%
2. More reads or writes? 750:40 ~= 20:1, read-heavy -> cache for recent messages
3. On failure, availability or consistency? Availability. A message may reach others a bit later, but order inside a channel is kept
4. What must never be lost? Messages after the server ack, friends, channel membership. Lost audio packets are fine: resending them would only add delay

**Estimations:**

Assumptions: 200M MAU, DAU = 20% = 40M, 10M connected at the same time, 40 messages sent and 750 read requests per user per day, text ~200 B, 5% of messages have an image of ~100 KB, peak = 3x.

- Write RPS = 40M * 40 / 86400 ~= 18.5k, peak ~56k
- Read RPS = 40M * 750 / 86400 ~= 347k, peak ~1M
- Total ~= 366k, peak ~1.1M
- Messages/day = 40M * 40 = 1.6B (only writes take storage, reads do not)
- Text = 1.6B * 200 B = 320 GB/day
- Images = 80M * 100 KB = 8 TB/day
- Total ~= 8.3 TB/day ~= 3 PB/year, before replication
- WebSocket servers = 10M / 100k = 100
- Voice, assuming 1M people in calls, 5 per call, 64 kbit/s each, all talking: 64 Gbit/s in, 4x out = 256 Gbit/s

Conclusion: ~1M peak reads need a cache. Images are ~96% of storage, so they go to object storage + CDN. Voice traffic needs its own servers.

**Entity design:**

User: id PK, username, created_at

Channel: id PK, name, owner_id FK, created_at

ChannelMember: PK (channel_id, user_id), last_read_message_id, joined_at; index on user_id (my channels)

Message (Cassandra)
- channel_id + time bucket  (partition key)
- id                        (sort key, time-sortable, newest first)
- author_id
- type [text, image]
- text
- media_id (nullable)
- client_msg_id (dedup)
- created_at

Media: id PK, owner_id FK, type, size, url

Friendship: PK (user_id, friend_id), created_at; two rows per pair, so "my friends" is one lookup

Call: id PK, owner_id FK, status [ringing, active, ended], sfu_server, started_at, ended_at

CallMember: PK (call_id, user_id), joined_at, left_at

Session (Redis): user_id -> WS servers of this user's devices, with TTL

Decisions:
- Messages are sharded by channel_id, because the main query is "channel X, newest first". The time bucket (e.g. 10 days) keeps a busy channel from growing into one huge partition.
- Messages in Cassandra (heavy writes, one simple query), the rest in Postgres (relations, low volume).
- Call duration is not stored: it is `ended_at - started_at`.

**API:**

`user_id` of the caller always comes from the auth token, never from the body.

```
POST /v1/channels { name }                        -> 201 { channel_id }
POST /v1/channels/{id}/members                    -> 204        // join
GET  /v1/channels?cursor=                         -> 200 { items, next_cursor }

GET  /v1/channels/{id}/messages?before={message_id}&limit=50
                                                  -> 200 { messages[], next_cursor }
POST /v1/channels/{id}/messages { client_msg_id, text, media_id? }
                                                  -> 201 { message_id, created_at }  // fallback if WebSocket is down

POST /v1/media { type, size }                     -> 201 { media_id, upload_url }
PUT  /v1/friends/{user_id}                        -> 204
GET  /v1/friends?cursor=                          -> 200 { items, next_cursor }

POST /v1/calls { user_ids[] }                     -> 201 { call_id, sfu_url, token }
POST /v1/calls/{id}/join                          -> 200 { sfu_url, token }
Errors: 403 (not a member), 404, 409 (call has ended), 429
```

WebSocket `GET /v1/ws`:

- client -> server: `message.send { client_msg_id, channel_id, text, media_id? }`, `message.read { channel_id, message_id }`, `call.reject { call_id }`, `call.leave { call_id }`
- server -> client: `message.ack { client_msg_id, message_id }`, `message.new { message }`, `call.incoming { call_id, from }`, `call.update { call_id, user_id, event }` (event: joined, left, rejected, ended)

Rejecting a call is a normal event, not an HTTP error.

**High-level design:**

```mermaid
flowchart LR
  U[User] <--> LB[Load balancer L7]
  U -->|upload image| OBJ[(Object storage)]
  CDN[CDN] -->|download image| U
  OBJ --> CDN
  U <-->|voice: WebRTC over UDP| SFU[SFU media servers]

  LB <--> WS[WS servers, ~100]
  LB --> GW[API gateway]

  WS --> MS[Message service]
  GW -->|history, media URL| MS
  WS --> CALL[Call service]
  GW --> CALL
  GW --> CH[Channel and friends service]

  MS --> RC[(Redis: recent messages)]
  MS --> CDB[(Cassandra: messages)]
  CDB -->|outbox relay| K[[Kafka, partition by channel_id]]
  K --> DS[Delivery service]
  DS -->|channel members| CH
  DS -->|which WS server| SS[(Redis: sessions)]
  DS -->|message.new| WS

  CALL -->|create room| SFU
  CALL -->|call.incoming| WS
  CALL --> PG[(Postgres)]
  CH --> PG
```

Message flow:

```mermaid
sequenceDiagram
  participant A as User A
  participant W1 as WS server 1
  participant M as Message service
  participant D as Cassandra
  participant K as Kafka
  participant S as Delivery service
  participant W7 as WS server 7
  participant B as User B
  A->>W1: message.send (client_msg_id)
  W1->>M: send
  M->>D: save message + outbox event
  M-->>A: message.ack
  D->>K: relay publishes
  K->>S: consume
  S->>S: get channel members and their WS servers
  S->>W7: deliver
  W7->>B: message.new
```

Call flow:

```mermaid
sequenceDiagram
  participant A as User A
  participant C as Call service
  participant W as WS server
  participant B as User B
  participant F as SFU
  A->>C: POST /calls
  C->>F: create room
  C-->>A: call_id, sfu_url, token
  A->>F: connect, send audio
  C->>W: find B
  W->>B: call.incoming
  B->>C: POST /calls/{id}/join
  C-->>B: sfu_url, token
  B->>F: connect, send audio
  F-->>A: audio of B
  F-->>B: audio of A
```

Why each box:
- WS servers: hold the open connections; no business logic, so a client can reconnect to any of them.
- Session Redis: B may be on any of ~100 servers. It answers "which one" in one lookup.
- Kafka: the sender does not wait for delivery to all members; partition by channel_id keeps the order inside a channel.
- SFU (Selective Forwarding Unit): each person sends audio once, and the SFU forwards it to the others. Without it, each of 5 people would send 4 copies.
- WebRTC over UDP for voice: a lost packet is skipped. Over WebSocket (TCP) one lost packet blocks everything after it until it is resent.
- No Kafka between channel service and call service: it solves no problem there.

**Trade-offs and failures:**

- WS server dies: clients reconnect to another one and load missed messages with GET. Session records expire by TTL.
- Message service dies after saving: the outbox relay still publishes the event. A repeat is possible, so clients drop repeats by `message_id`.
- Client did not get the ack: it sends again with the same `client_msg_id`, and the server returns the same message.
- SFU server dies: voice drops for a few seconds; the call service creates the room on another SFU and clients reconnect.
- Big channel (100k members online): one lookup per member is too slow. Delivery service sends the message once to each WS server that has members of this channel, and that server passes it on to its own clients.
- Hot channel: recent messages come from Redis; the time bucket limits partition size.
- Redis with recent messages dies: Cassandra would get the full ~1M RPS peak. So Redis is sharded with replicas, and we limit requests while it recovers.
- The network blocks UDP or a direct connection to the SFU: use a TURN server as a relay.

# Ticket booking (Ticketmaster)

**Functional requirements:**

1. Customer sees shows from different distributors
2. Customer buys tickets: they are held for 10 minutes while the customer pays
3. Customer has an account and sees their orders

Tickets have no seat numbers (general admission): you buy an entry, not a seat.

**Out of scope:** seat map, search, refunds by request, resale, support, admin and distributor side

**Non-functional requirements** (4 questions):

1. What is unacceptable for the user? Paid, but no ticket -> availability 99.99%, browse and order p99 < 1 s (the payment itself depends on the provider)
2. More reads or writes? Read-heavy, 200:1. On sales start: high contention, ~100 customers per ticket
3. On failure, availability or consistency? Browsing: availability, the counter may be a few seconds old. Buying: strong consistency, an error is better than selling one ticket twice
4. What must never be lost? Orders and payments -> synchronous replica

**Estimations:**

Assumptions: 10M DAU, 20 requests/user/day, 1M tickets sold/day, peak = 5x, day ~= 100k seconds. Popular show: 5M people come for 50k tickets in one minute.

- Read RPS = 10M * 20 / 100k = 2k, peak 10k
- Write RPS = 1M / 100k = 10
- RPS on sales start = 5M / 60 s ~= 83k, and more, because people refresh the page
- Storage = 1M * 500 B = 500 MB/day ~= 180 GB/year

Conclusion: a normal day is easy for one Postgres. The sales start is 8x the normal peak and hits one show, so it defines the design.

**Entity design:**

Customer: id PK, email UNIQUE, password_hash

Distributor: id PK, name

Show
- id PK
- distributor_id FK
- name, venue
- starts_at, ends_at, sales_start_at
- price
- total       (tickets for sale)
- available   (tickets left)

Order (the hold and the payment)
- id PK
- customer_id FK
- show_id FK
- quantity
- amount            (fixed at purchase; the show price may change)
- status            (pending | paid | expired)
- expires_at        (created_at + 10 min)
- idempotency_key   UNIQUE (customer_id, idempotency_key)
- payment_id        UNIQUE, nullable (id at the provider)
- created_at

Ticket (created only after payment)
- id PK
- order_id FK
- code UNIQUE       (QR for the entry)

Decisions:
- Why Order: the ticket does not exist until payment, so something must remember who holds it, until when, and which payment belongs to it. Order is the receipt, Ticket is the product.
- Check and write in one command, so two customers cannot take the last ticket:

```sql
UPDATE show SET available = available - :quantity
WHERE id = :id AND available >= :quantity;
-- 1 row changed: it is yours. 0 rows: sold out, 409
```

- Each step is one transaction:
  - buy: decrease `available` + create Order `pending`
  - paid: `pending -> paid` + create tickets
  - expired: `pending -> expired` + return `available`
- The last two run with `WHERE status = 'pending'`, so only one of them can win.

**API:**

```
POST /v1/register { email, password }     -> 201 { customer_id } | 409 email exists
POST /v1/login { email, password }        -> 200 { token } | 401

GET  /v1/shows?cursor=&limit=20           -> 200 { shows[], next_cursor }
GET  /v1/shows/{id}                       -> 200 { name, venue, starts_at, price, available } | 404

POST /v1/shows/{id}/queue                 -> 200 { number, queue_token }     // join the waiting room
GET  /v1/shows/{id}/queue                 -> 200 { admitted_number, sold_out }

POST /v1/orders                           // headers: Idempotency-Key, Queue-Token
{ show_id, quantity }                     -> 201 { order_id, status: pending, amount, expires_at, payment_url }
                                          -> 400 no key | 403 not your turn | 409 sold out
                                          // same key again -> same order
GET  /v1/orders/{id}                      -> 200 { status, tickets[] } | 404
GET  /v1/orders?cursor=                   -> 200 { orders[], next_cursor }

POST /v1/webhooks/payments                // called by the provider, not the client; signature in a header
{ payment_id, order_id, status }          -> 200 | 401 wrong signature
```

- `customer_id` comes from the token, never from the body.
- There is no "mark as paid" call for the client, otherwise anyone gets free tickets. Only the provider confirms a payment.
- The customer enters the card on `payment_url`, so card data never reaches us.

**High-level design:**

```mermaid
flowchart LR
  C[Client] --> CDN[CDN]
  C --> LB[Load balancer] --> GW[API gateway]
  CDN -->|queue status| WR
  GW --> AUTH[Auth service] --> DB[(Postgres + sync replica)]
  GW --> SH[Shows service]
  SH --> RC[(Redis cache)]
  SH -->|cache miss| DB
  GW --> WR[Waiting room]
  WR --> RQ[(Redis: queue counters)]
  GW -->|only with a valid queue token| OS[Order service]
  OS --> DB
  OS --> PS[Payment service]
  PS -->|create payment| PP[Payment provider]
  PP -->|webhook| GW
  GW -->|webhook| PS
  PS -->|payment confirmed| OS
  EW[Expiry worker] --> DB
  EW -->|was it paid?| PP
```

Purchase flow:

```mermaid
sequenceDiagram
  participant C as Client
  participant W as Waiting room
  participant O as Order service
  participant D as Postgres
  participant P as Payment provider
  C->>W: join the queue
  W-->>C: number 12340, queue_token
  loop until admitted_number >= my number
    C->>W: queue status (from CDN)
  end
  C->>O: POST /orders + queue_token
  O->>D: available - quantity, Order pending (one transaction)
  alt 0 rows changed
    O-->>C: 409 sold out
  else ticket is held
    O->>P: create payment
    O-->>C: 201 order_id, payment_url
    C->>P: pays
    P->>O: webhook (through payment service)
    O->>D: pending -> paid, create tickets (one transaction)
    C->>O: GET /orders/{id}
    O-->>C: paid, tickets
  end
```

| Box | Problem it solves |
|---|---|
| Redis cache | Millions refresh the show page; TTL of 2 s, the exact check is done in Postgres |
| Waiting room | 83k RPS would hit one row; it lets in only ~300 people per second |
| CDN for queue status | `admitted_number` is the same for everyone, so 5M people can poll it without reaching us |
| Payment provider | Takes the card and moves the money |
| Expiry worker | Returns tickets of customers who did not pay |
| Postgres | Transactions; 10 writes/s need no sharding |

No Kafka: ~10 payments per second fit in a simple transaction, so a queue would solve no problem here.

How the waiting room works:
- Each customer gets the next number (Redis `INCR`), signed inside `queue_token`.
- `admitted_number` grows by ~300 per second. The order service accepts a token only if its number is already admitted.
- When tickets run out, `sold_out` becomes true and the rest never reach the database. If holds expire, a few more people are let in.
- One number per customer, so opening 10 tabs does not help.

**Trade-offs and failures:**

- Two customers, one ticket: the second UPDATE waits for the first and then changes 0 rows.
- Double click on "Buy": the same idempotency key returns the same order.
- Webhook comes twice: the order is already `paid`, 0 rows change, no second ticket.
- Webhook is lost: before `expired`, the expiry worker asks the provider if the order was paid. If yes, it marks it `paid` and creates the tickets. If no, it cancels the payment at the provider and returns the tickets.
- Payment arrives after `expired`: refund automatically.
- Provider is down: no new payments; the hold still expires, so tickets are not stuck.
- Order service dies before creating the payment: the client repeats with the same key and gets a `payment_url`, or the hold expires.
- Postgres leader dies: the synchronous replica takes over without losing paid orders. Cost: each write waits for the replica.
- Redis cache dies: reads go to Postgres replicas; the waiting room slows admission.
- Waiting room dies: sales pause. We choose this over letting 83k RPS into the database.
- Counter vs one row per ticket: the counter is simple, but it is one hot row (a few hundred updates per second). The waiting room keeps us under that. With numbered seats we would need a row per seat.

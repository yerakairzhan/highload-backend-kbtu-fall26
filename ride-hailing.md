# Ride-hailing (Uber)

**Functional requirements:**

1. Rider requests a ride with pickup and drop-off locations
2. System matches the request to a nearby driver
3. Driver accepts or declines, and gets a route
4. Rider sees the driver's ETA
5. Rider sees the price: an estimate before, the final fare after
6. Rider sees the driver's live location on the map

**Out of scope:** payment, ratings, auth, surge pricing, building maps and routes (external maps service)

**Non-functional requirements:**

- Matching: a driver is found within seconds
- Live location: a few seconds old is fine
- Consistency: one driver is never assigned to two trips
- Durability: a created trip is never lost
- Availability: 99.99%
- Write-heavy: location updates dominate

**Estimations:**

Assumptions: 10M rides/day, 1M drivers online, one location update every 4 s, peak = 5x average, trip ~15 min, ~50 B per location point.

- Ride requests = 10M / 86400 ~= 116 RPS, peak ~580 RPS
- Location updates = 1M / 4 = 250,000/s
- Latest positions = 1M * ~100 B = 100 MB (small)
- Route history (points during trips only) = 10M trips * 225 points * 50 B ~= 110 GB/day
- Driver connections = 1M; at ~100k per server -> ~10 WebSocket servers, plus riders watching a trip

Conclusion: ride requests are easy, location updates are the real load. 250k/s is more than one Redis node handles (~100k ops/s), so we shard by city. We shard for writes, not for memory.

**Entity design:**

Rider: id PK, name, phone

Driver: id PK, name, phone, car, status (offline | available | on_trip)

Trip
- id PK
- rider_id, driver_id (null until assigned)
- pickup, dropoff
- status
- price_estimate, price_final
- created_at, finished_at

RoutePoint (Cassandra)
- trip_id      (partition key)
- recorded_at  (sort key)
- lat, lng

DriverLocation (Redis, latest point only)
- geo index per city: driver_id -> lat, lng
- last_seen (skip drivers with an old one)

Trip lifecycle:

```mermaid
stateDiagram-v2
  [*] --> requested
  requested --> assigned: driver accepts
  assigned --> ongoing: ride starts
  ongoing --> finished
  requested --> cancelled
  assigned --> cancelled
  ongoing --> cancelled
```

Decisions:
- Latest position and route history are two different needs, so two stores: Redis overwrites one point, Cassandra keeps all points.
- Trips are in Postgres: low volume (~580 RPS peak), and status changes need transactions.
- RoutePoint is keyed by trip_id, because the query is "show the route of this trip".

**API:**

```
POST /v1/estimates
Request:  { pickup, dropoff }
Response: 200 { price, eta }

POST /v1/trips                 // rider; Idempotency-Key header, so a double tap makes one trip
Request:  { pickup, dropoff }
Response: 201 { trip_id, status: requested }

GET /v1/trips/{id}
Response: 200 { status, driver, eta, price }

PATCH /v1/trips/{id}
Request:  { status: assigned | ongoing | finished | cancelled }
Response: 200 { trip }
Errors:   409 (this status change is not allowed now)
```

WebSocket `GET /v1/ws`:
- driver -> server: `location { lat, lng, timestamp }` every 4 s
- server -> driver: `trip.offer { trip_id, pickup, dropoff, price }`
- server -> rider: `trip.update { status, driver, eta }`, `driver.location { lat, lng }`

- Why 201, not 202: the trip already exists, with an id and status `requested`. Only the driver search is still running.
- Why WebSocket: small messages with no HTTP headers each time, and the server can send offers over the same connection.

**High-level design:**

```mermaid
flowchart LR
  R[Rider app] --> AG[API gateway]
  AG --> TS[Trip service]
  TS --> DB[(Trips DB: Postgres)]
  TS -->|trip requested| MS[Matching service]
  MS -->|nearby drivers, reserve| RD[("Redis geo index<br/>sharded by city")]
  MS -->|ETA, route| MAP[Maps service]
  MS -->|offer| WS[WebSocket servers]
  D[Driver app] <-->|location, offers| WS
  WS -->|overwrite latest point| RD
  WS -->|every point| K[[Kafka]]
  K --> CW[Consumers, batch writes] --> CS[(Route history: Cassandra)]
  WS <-->|driver position, trip updates| R
```

Matching flow:

```mermaid
sequenceDiagram
  participant R as Rider
  participant T as Trip service
  participant M as Matching
  participant X as Redis
  participant D as Driver
  R->>T: POST /trips
  T->>T: save (requested)
  T-->>R: 201 trip_id
  T->>M: find a driver
  M->>X: available drivers within 3 km
  M->>M: rank by ETA
  M->>X: reserve the best driver (15 s)
  M->>D: offer
  alt accepts
    D->>T: PATCH assigned
    T-->>R: trip.update (driver, ETA)
  else declines or 15 s pass
    M->>X: release
    M->>M: offer to the next driver
  end
```

Why each box:
- Redis geo index: fast overwrites and the query "who is within 3 km".
- Kafka + batch consumers: a slow database never blocks live updates. One batch of 1,000 points pays the network and commit cost once instead of 1,000 times.
- Matching service: separate from Trip service, because the search is slow and the rider should get an answer at once.

**Trade-offs and failures:**

- Two riders, one driver: matching puts a "reserved" sign on the driver in one atomic step (Redis `SET NX` with a 15 s TTL). The first wins, the second gets another driver. An idempotency key does not help here: it protects from one person repeating a request, not from two people competing.
- Redis can lose a reservation during failover, so the Trips DB has the final word: a unique index allows one active trip per driver.
- WebSocket server dies: the phone reconnects to another server. Nothing is lost, because the trip is in the DB and the position is in Redis. The rider sees the last known position for a moment.
- Redis shard dies: positions refill within ~4 s, because every driver sends a new one.
- Trip service dies between "save" and "find a driver": the same hole as in Notification service. Fix: outbox, or a job that picks up old `requested` trips.
- No driver nearby: widen the radius, and after a few minutes cancel and tell the rider.
- Hot spot (airport, stadium): one city shard gets too much load; split it into smaller geo cells.

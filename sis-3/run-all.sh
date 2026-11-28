#!/usr/bin/env bash
# Runs the whole SIS #3 benchmark (~12 min, keep the laptop awake):
#   seed -> EXPLAIN -> A indexes -> B partitioning -> C pooling -> D replica
# Raw pgbench logs land in results/raw, tables in results/summary.md.
set -euo pipefail
cd "$(dirname "$0")"
T=${T:-30}            # seconds per measured run
B="docker compose exec -T bench"
psq() { $B psql -h "${H:-primary}" -U postgres -v ON_ERROR_STOP=1 -q "$@"; }

docker compose up -d
until $B pg_isready -h primary -U postgres -q; do sleep 1; done
until $B pg_isready -h replica -U postgres -q; do sleep 1; done

if [ "${SEED:-1}" = 1 ]; then
  for f in sql/0*.sql; do echo "== $f"; psq -f "$f"; done
fi
rm -rf results/raw bench/gen && mkdir -p results/raw
for v in v0 v1 v2; do
  mkdir -p bench/gen/$v
  for f in get_post comments_page author_feed tag_feed write_comment; do
    src=bench/$f.sql; [ $v = v0 ] && [ -f bench/${f}_v0.sql ] && src=bench/${f}_v0.sql
    sed "s/SCHEMA/$v/g" "$src" > bench/gen/$v/$f.sql
  done
done
READS() { echo "-f bench/gen/$1/get_post.sql@40 -f bench/gen/$1/comments_page.sql@40 -f bench/gen/$1/author_feed.sql@10 -f bench/gen/$1/tag_feed.sql@10"; }

# run NAME HOST PORT pgbench-args...   (-l writes one line per transaction)
run() {
  local name=$1 host=$2 port=$3; shift 3
  echo "== $name"
  psq -c CHECKPOINT
  $B pgbench -h "$host" -p "$port" -U postgres -n -l --log-prefix="results/raw/$name" "$@" postgres \
    > "results/raw/$name.out" 2>&1 || true
  grep -E '^tps|failed|error' "results/raw/$name.out" | head -3 || true
}

{
  echo "date: $(date -u +%FT%TZ)"
  echo "host: $(sysctl -n machdep.cpu.brand_string 2>/dev/null || uname -m), $(sysctl -n hw.ncpu 2>/dev/null) cores; Docker $(docker version --format '{{.Server.Version}}')"
  echo "postgres: $(psq -Atc 'show server_version'); pgbouncer 1.26.1 (transaction mode, pool 20)"
  echo "cpuset: primary 0,1 | replica 2,3 | bench 4-7 | pgbouncer 8; shared_buffers 1GB; max_connections 100"
  echo "data: 100K users, 200K posts (~1 KB), 3M comments (~290 B), 150K of them on post 1; T=${T}s per run"
} > results/environment.txt
./explain.sh

# ---- A. indexes: same queries, v0 (PKs only) vs v1 (indexes). Closed loop, 16 clients.
for v in v0 v1; do
  $B pgbench -h primary -U postgres -n -M prepared -c 16 -j 4 -T 5 $(READS $v) postgres >/dev/null 2>&1   # warm-up
  run A_reads_$v primary 5432 -M prepared -c 16 -j 4 -T "$T" $(READS $v)
done
# ---- B. partitioning: v1 vs v2 at the same fixed rate, so latency is comparable
for round in 1 2; do
  for v in v1 v2; do
    run B_reads_${v}_r$round primary 5432 -M prepared -c 16 -j 4 -T "$T" -R 3000 $(READS $v)
  done
done
{
  echo "## index sizes"
  psq -At -F ' | ' -c "SELECT 'v1 comments (post_id,id) index', pg_size_pretty(pg_relation_size('v1.comments_post_id_id_idx'))
    UNION ALL SELECT 'v2 one partition PK index', pg_size_pretty(pg_relation_size('v2.comments_p0_pkey'))
    UNION ALL SELECT 'v1 comments table', pg_size_pretty(pg_table_size('v1.comments'))
    UNION ALL SELECT 'v2 one partition table', pg_size_pretty(pg_table_size('v2.comments_p0'))"
  echo "## maintenance: delete 5 % of the comments of posts 2..10001, then VACUUM"
  for t in v1.comments v2.comments; do
    psq -c "DELETE FROM $t WHERE post_id BETWEEN 2 AND 10001 AND id % 20 = 0" >/dev/null
  done
  psq -c '\timing on' -c "VACUUM v1.comments" -c "VACUUM v2.comments_p0" -c "VACUUM v2.comments" | grep Time | paste - - - \
    | sed 's/^/whole v1 table | one v2 partition | all 16 v2 partitions: /'
} > results/raw/B_maintenance.txt
cat results/raw/B_maintenance.txt

# ---- C. connection pooling (simple protocol on both sides, v2 reads)
# C1: a new connection per transaction (-C): direct vs through PgBouncer
run C_connect_direct    primary   5432 -C -c 32 -j 4 -T 20 $(READS v2)
run C_connect_pgbouncer pgbouncer 5432 -C -c 32 -j 4 -T 20 $(READS v2)
# C2: 500 clients at once; the primary allows 100 connections
run C_500_direct    primary   5432 -c 500 -j 4 -T 20 $(READS v2)
run C_500_pgbouncer pgbouncer 5432 -c 500 -j 4 -T 20 $(READS v2)

# ---- D. read replica: 300 writes/s on the primary + 32 read clients,
#         reads first on the primary, then on the replica
lag() { # sample replay lag once a second while a run is in progress
  for _ in $(seq 1 "$T"); do
    psq -Atc "SELECT coalesce(extract(epoch FROM replay_lag) * 1000, 0)::numeric(10,1) FROM pg_stat_replication" >> "results/raw/$1.lag"
    sleep 1
  done
}
for where in primary replica; do
  $B pgbench -h $where -U postgres -n -M prepared -c 16 -j 2 -T 15 $(READS v2) postgres >/dev/null 2>&1   # warm the cache
  lag D_$where &
  run D_writes_reads_on_$where primary 5432 -M prepared -c 8 -j 1 -T "$T" -R 300 -f bench/gen/v2/write_comment.sql &
  sleep 1
  $B pgbench -h $where -U postgres -n -l --log-prefix=results/raw/D_reads_on_$where -M prepared -c 32 -j 2 -T "$T" $(READS v2) postgres \
    > results/raw/D_reads_on_$where.out 2>&1 || true
  wait
done

# D2: read capacity. 64 read clients on the primary alone vs 32 + 32 split with the replica
run D2_alone_primary primary 5432 -M prepared -c 64 -j 4 -T "$T" $(READS v2)
run D2_split_primary primary 5432 -M prepared -c 32 -j 2 -T "$T" $(READS v2) &
sleep 1
$B pgbench -h replica -U postgres -n -l --log-prefix=results/raw/D2_split_replica -M prepared -c 32 -j 2 -T "$T" $(READS v2) postgres \
  > results/raw/D2_split_replica.out 2>&1 || true
wait
# control for D: the same writes with reads on the replica, but without waiting for WAL fsync
lag D_replica_nosync &
$B pgbench -h replica -U postgres -n -M prepared -c 32 -j 2 -T "$T" $(READS v2) postgres >/dev/null 2>&1 &
sleep 1
$B env PGOPTIONS="-c synchronous_commit=off" pgbench -h primary -U postgres -n -l --log-prefix=results/raw/D_writes_nosync \
  -M prepared -c 8 -j 1 -T "$T" -R 300 -f bench/gen/v2/write_comment.sql postgres > results/raw/D_writes_nosync.out 2>&1 || true
wait

# ---- E. the price of indexes: every index slows every write (run last: it grows the tables)
for v in v0 v1 v2; do
  run A_write_$v primary 5432 -M prepared -c 8 -j 4 -T 15 -f bench/gen/$v/write_comment.sql
done

python3 report.py > results/summary.md
echo "done: results/summary.md"

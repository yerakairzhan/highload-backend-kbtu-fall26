#!/usr/bin/env bash
# EXPLAIN (ANALYZE, BUFFERS) for every key query, before and after -> results/explain/*.txt
set -euo pipefail
cd "$(dirname "$0")"
mkdir -p results/explain
ex() { # name, sql
  # run twice, keep the second: the first run only warms the cache
  docker compose exec -T bench psql -h primary -U postgres -q -c "EXPLAIN (ANALYZE, BUFFERS) $2" > /dev/null
  docker compose exec -T bench psql -h primary -U postgres -q -c "EXPLAIN (ANALYZE, BUFFERS) $2" > "results/explain/$1.txt"
  echo "$1: $(grep -E 'Execution Time' "results/explain/$1.txt" | xargs)"
}
for v in v0 v1 v2; do
  ex "comments_page_$v" "SELECT id, parent_id, author_id, author_name, body, created_at FROM $v.comments WHERE post_id = 4242 ORDER BY id LIMIT 20"
done
for v in v0 v1; do
  ex "author_feed_$v" "SELECT id, title FROM $v.posts WHERE author_id = 4242 AND status = 'PUBLISHED' ORDER BY id DESC LIMIT 20"
done
TAGQ="SELECT id, title FROM v1.posts WHERE tags @> ARRAY['t42'] AND status = 'PUBLISHED' ORDER BY id DESC LIMIT 20"
ex "tag_feed_v0" "${TAGQ/v1./v0.}"
# the GIN attempt: build the index, look at the plan, throw it away
docker compose exec -T bench psql -h primary -U postgres -q > results/explain/tag_feed_gin_v1.txt <<SQL
BEGIN;
CREATE INDEX ON v1.posts USING GIN (tags) WHERE status = 'PUBLISHED';
ANALYZE v1.posts;
EXPLAIN (ANALYZE, BUFFERS) $TAGQ;
ROLLBACK;
SQL
echo "tag_feed_gin_v1: $(grep -E 'Execution Time' results/explain/tag_feed_gin_v1.txt | xargs)"
ex "tag_feed_v1" "SELECT p.id, p.title FROM v1.post_tags t JOIN v1.posts p ON p.id = t.post_id WHERE t.tag = 't42' AND p.status = 'PUBLISHED' ORDER BY t.post_id DESC LIMIT 20"
# deep page of the viral post (150 K comments): OFFSET vs keyset, same index
ex "deep_page_offset_v1" "SELECT id, body FROM v1.comments WHERE post_id = 1 ORDER BY id LIMIT 20 OFFSET 100000"
ex "deep_page_keyset_v1" "SELECT id, body FROM v1.comments WHERE post_id = 1 AND id > 2000000 ORDER BY id LIMIT 20"
# the price of partitioning: a query WITHOUT the partition key
ex "comment_by_id_v1" "SELECT id FROM v1.comments WHERE id = 1234567"
ex "comment_by_id_v2" "SELECT id FROM v2.comments WHERE id = 1234567"

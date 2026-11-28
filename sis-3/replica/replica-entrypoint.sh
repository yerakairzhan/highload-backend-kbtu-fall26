#!/bin/sh
# First start: copy the primary and become a hot standby (-R writes
# standby.signal + primary_conninfo). Later starts: just run.
set -e
if [ ! -s "$PGDATA/PG_VERSION" ]; then
  until pg_isready -h primary -U postgres -q; do sleep 1; done
  pg_basebackup -h primary -U postgres -D "$PGDATA" -R -X stream
  chown -R postgres:postgres "$PGDATA" && chmod 700 "$PGDATA"
fi
exec su-exec postgres postgres -c shared_buffers=1GB -c effective_cache_size=3GB \
  -c max_connections=100 -c random_page_cost=1.1 -c hot_standby=on

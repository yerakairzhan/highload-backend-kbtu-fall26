-- v2: v1 + comments split into 16 hash partitions by post_id (the shard key
-- chosen in SIS #1). Everything else is identical to v1.
DROP SCHEMA IF EXISTS v2 CASCADE;
CREATE SCHEMA v2;

CREATE TABLE v2.users (LIKE v1.users INCLUDING ALL);
CREATE TABLE v2.posts (LIKE v1.posts INCLUDING ALL);
CREATE TABLE v2.likes (LIKE v1.likes INCLUDING ALL);
INSERT INTO v2.users SELECT * FROM v1.users;
INSERT INTO v2.posts SELECT * FROM v1.posts;
CREATE TABLE v2.post_tags (LIKE v1.post_tags INCLUDING ALL);
INSERT INTO v2.post_tags SELECT * FROM v1.post_tags;

CREATE TABLE v2.comments (
  id               bigint NOT NULL,
  post_id          bigint NOT NULL,
  parent_id        bigint,
  author_id        bigint NOT NULL,
  author_name      text NOT NULL,
  body             text NOT NULL,
  idempotency_key  uuid NOT NULL,
  created_at       timestamptz NOT NULL DEFAULT now(),
  deleted_at       timestamptz,
  -- every unique key must contain the partition key (lecture 7)
  PRIMARY KEY (post_id, id),
  UNIQUE (post_id, author_id, idempotency_key)
) PARTITION BY HASH (post_id);

DO $$
BEGIN
  FOR i IN 0..15 LOOP
    EXECUTE format('CREATE TABLE v2.comments_p%s PARTITION OF v2.comments FOR VALUES WITH (MODULUS 16, REMAINDER %s)', i, i);
  END LOOP;
END $$;

INSERT INTO v2.comments SELECT * FROM v1.comments;

-- The primary key now starts with post_id, so "WHERE id = ?" alone (DeleteComment)
-- has no usable index. This one restores it: 16 small index probes instead of 1.
CREATE INDEX comments_id_idx ON v2.comments (id);
CREATE SEQUENCE v2.comments_id_seq START 100000000;

VACUUM ANALYZE v2.users, v2.posts, v2.comments, v2.post_tags;

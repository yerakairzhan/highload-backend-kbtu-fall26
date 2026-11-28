-- v1: same tables, same rows, + the indexes the workload needs.
-- Rule from lecture 6: equality column first, then the sort column.
DROP SCHEMA IF EXISTS v1 CASCADE;
CREATE SCHEMA v1;

CREATE TABLE v1.users    (LIKE v0.users    INCLUDING ALL);
CREATE TABLE v1.posts    (LIKE v0.posts    INCLUDING ALL);
CREATE TABLE v1.comments (LIKE v0.comments INCLUDING ALL);
CREATE TABLE v1.likes    (LIKE v0.likes    INCLUDING ALL);
INSERT INTO v1.users    SELECT * FROM v0.users;
INSERT INTO v1.posts    SELECT * FROM v0.posts;
INSERT INTO v1.comments SELECT * FROM v0.comments;
CREATE SEQUENCE v1.comments_id_seq START 100000000;

-- login / unique usernames
ALTER TABLE v1.users ADD CONSTRAINT users_username_key UNIQUE (username);

-- comment page:  WHERE post_id = ? [AND id > cursor] ORDER BY id LIMIT 20
CREATE INDEX comments_post_id_id_idx ON v1.comments (post_id, id);

-- author feed:   WHERE author_id = ? AND status = 'PUBLISHED' ORDER BY id DESC LIMIT 20
-- partial: drafts and deleted posts are never listed, so they are not indexed
CREATE INDEX posts_author_feed_idx ON v1.posts (author_id, id DESC) WHERE status = 'PUBLISHED';

-- tag feed:      WHERE tag = ? [AND post_id < cursor] ORDER BY post_id DESC LIMIT 20
-- A GIN index on posts.tags was the SIS #1 plan; EXPLAIN showed the planner never
-- picks it for "ORDER BY id LIMIT 20" (results/explain/tag_feed_gin_v1.txt), so the
-- tags are also stored as rows: equality column first, sort column second.
-- The app writes these rows in the same transaction that publishes the post.
CREATE TABLE v1.post_tags (
  tag      text   NOT NULL,
  post_id  bigint NOT NULL,
  PRIMARY KEY (tag, post_id)
);
INSERT INTO v1.post_tags
SELECT DISTINCT t, p.id FROM v1.posts p, unnest(p.tags) t WHERE p.status = 'PUBLISHED';

-- a retried CreateComment must not insert twice (SIS #1 / SIS #2)
CREATE UNIQUE INDEX comments_idempotency_idx ON v1.comments (author_id, idempotency_key);

VACUUM ANALYZE v1.users, v1.posts, v1.comments, v1.post_tags;

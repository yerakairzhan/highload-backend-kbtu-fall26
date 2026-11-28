-- Deterministic data: 100 K users, 200 K posts, 3 M comments.
-- 5 % of all comments sit on ONE viral post (id 1) - the hot key from SIS #1.
SELECT setseed(0.42);

INSERT INTO v0.users (id, username)
SELECT i, 'user_' || i FROM generate_series(1, 100000) i;

INSERT INTO v0.posts (id, author_id, author_name, title, body, tags, status, created_at, updated_at)
SELECT i, a, 'user_' || a, 'Post ' || i,
       repeat(md5(i::text), 32),                                   -- ~1 KB
       ARRAY['t' || (1 + (random() * 499)::int), 't' || (1 + (random() * 499)::int), 't' || (1 + (random() * 499)::int)],
       CASE WHEN r < 0.95 THEN 'PUBLISHED' WHEN r < 0.98 THEN 'DRAFT' ELSE 'DELETED' END,
       ts, ts
FROM (SELECT i, 1 + (random() * 99999)::int AS a, random() AS r,
             now() - (200000 - i) * interval '1 minute' AS ts
      FROM generate_series(1, 200000) i) s;

INSERT INTO v0.comments (id, post_id, author_id, author_name, body, idempotency_key, created_at)
SELECT i, p, a, 'user_' || a, repeat(md5(i::text), 9),             -- ~290 B
       gen_random_uuid(), now() - (3000000 - i) * interval '1 second'
FROM (SELECT i, CASE WHEN random() < 0.05 THEN 1 ELSE 1 + (random() * 199999)::int END AS p,
             1 + (random() * 99999)::int AS a
      FROM generate_series(1, 3000000) i) s;

VACUUM ANALYZE v0.users, v0.posts, v0.comments;

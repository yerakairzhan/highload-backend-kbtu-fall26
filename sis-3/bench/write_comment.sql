\set p random(1, 200000)
\set a random(1, 100000)
INSERT INTO SCHEMA.comments (id, post_id, author_id, author_name, body, idempotency_key, created_at) VALUES (nextval('SCHEMA.comments_id_seq'), :p, :a, 'user_' || :a, repeat('x', 300), gen_random_uuid(), now());

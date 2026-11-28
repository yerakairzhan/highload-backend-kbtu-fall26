\set p random(1, 200000)
SELECT id, parent_id, author_id, author_name, body, created_at FROM SCHEMA.comments WHERE post_id = :p ORDER BY id LIMIT 20;

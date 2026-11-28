\set id random(1, 200000)
SELECT id, author_id, author_name, title, body, tags, like_count, comment_count, version, created_at FROM SCHEMA.posts WHERE id = :id AND status = 'PUBLISHED';

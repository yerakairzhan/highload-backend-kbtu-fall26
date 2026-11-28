\set a random(1, 100000)
SELECT id, author_name, title, left(body, 300), tags, like_count, comment_count, created_at FROM SCHEMA.posts WHERE author_id = :a AND status = 'PUBLISHED' ORDER BY id DESC LIMIT 20;

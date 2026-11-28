\set t random(1, 500)
SELECT id, author_name, title, left(body, 300), tags, like_count, comment_count, created_at FROM SCHEMA.posts WHERE tags @> ARRAY['t' || :t] AND status = 'PUBLISHED' ORDER BY id DESC LIMIT 20;

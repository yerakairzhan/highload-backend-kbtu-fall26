\set t random(1, 500)
SELECT p.id, p.author_name, p.title, left(p.body, 300), p.tags, p.like_count, p.comment_count, p.created_at FROM SCHEMA.post_tags t JOIN SCHEMA.posts p ON p.id = t.post_id WHERE t.tag = 't' || :t AND p.status = 'PUBLISHED' ORDER BY t.post_id DESC LIMIT 20;

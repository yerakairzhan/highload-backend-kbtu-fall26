-- Schema of the blog platform. Indexes are the ones SIS #3 showed the read
-- paths need; nothing else, because every extra index slows writes.

CREATE SEQUENCE IF NOT EXISTS snowflake_worker;

CREATE TABLE IF NOT EXISTS users (
    id            bigint PRIMARY KEY,
    username      text        NOT NULL UNIQUE,
    display_name  text        NOT NULL DEFAULT '',
    bio           text        NOT NULL DEFAULT '',
    password_hash bytea       NOT NULL,
    created_at    timestamptz NOT NULL,
    updated_at    timestamptz NOT NULL
);

CREATE TABLE IF NOT EXISTS posts (
    id              bigint PRIMARY KEY,
    author_id       bigint      NOT NULL,
    author_name     text        NOT NULL,
    title           text        NOT NULL,
    body            text        NOT NULL,
    tags            text[]      NOT NULL DEFAULT '{}',
    status          smallint    NOT NULL,
    like_count      bigint      NOT NULL DEFAULT 0,
    comment_count   bigint      NOT NULL DEFAULT 0,
    version         integer     NOT NULL DEFAULT 1,
    idempotency_key text,
    created_at      timestamptz NOT NULL,
    updated_at      timestamptz NOT NULL,
    -- a retried create finds the row of the first attempt (NULL keys never collide)
    UNIQUE (author_id, idempotency_key)
);
-- an author's page: equality on author, then newest first
CREATE INDEX IF NOT EXISTS posts_author_idx ON posts (author_id, id DESC) WHERE status = 2; -- PUBLISHED

-- posts by tag, newest first: the primary key is the index
CREATE TABLE IF NOT EXISTS post_tags (
    tag     text   NOT NULL,
    post_id bigint NOT NULL,
    PRIMARY KEY (tag, post_id)
);

CREATE TABLE IF NOT EXISTS comments (
    id              bigint PRIMARY KEY,
    post_id         bigint      NOT NULL,
    parent_id       bigint,
    author_id       bigint      NOT NULL,
    author_name     text        NOT NULL,
    body            text        NOT NULL,
    deleted         boolean     NOT NULL DEFAULT false,
    idempotency_key text,
    created_at      timestamptz NOT NULL,
    updated_at      timestamptz NOT NULL,
    UNIQUE (author_id, idempotency_key)
);
-- a comment page: equality on post, then keyset by id
CREATE INDEX IF NOT EXISTS comments_post_idx ON comments (post_id, id);

-- one like per user per post: the primary key makes a repeated like a no-op
CREATE TABLE IF NOT EXISTS likes (
    post_id    bigint      NOT NULL,
    user_id    bigint      NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (post_id, user_id)
);

CREATE TABLE IF NOT EXISTS refresh_tokens (
    hash       bytea PRIMARY KEY,
    user_id    bigint      NOT NULL,
    family     bytea       NOT NULL,
    expires_at timestamptz NOT NULL,
    used       boolean     NOT NULL DEFAULT false,
    revoked    boolean     NOT NULL DEFAULT false
);
CREATE INDEX IF NOT EXISTS refresh_tokens_family_idx ON refresh_tokens (family);

-- v0: the "before" schema. Entities and primary keys only - what you get when
-- the tables are created straight from the data model with no thought about
-- the queries.
DROP SCHEMA IF EXISTS v0 CASCADE;
CREATE SCHEMA v0;

CREATE TABLE v0.users (
  id          bigint PRIMARY KEY,
  username    text NOT NULL,
  created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE v0.posts (
  id             bigint PRIMARY KEY,          -- time-ordered (Snowflake in the app)
  author_id      bigint NOT NULL,
  author_name    text NOT NULL,
  title          text NOT NULL,
  body           text NOT NULL,
  tags           text[] NOT NULL DEFAULT '{}',
  status         text NOT NULL DEFAULT 'PUBLISHED',
  like_count     bigint NOT NULL DEFAULT 0,
  comment_count  bigint NOT NULL DEFAULT 0,
  version        int NOT NULL DEFAULT 1,
  created_at     timestamptz NOT NULL DEFAULT now(),
  updated_at     timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE v0.comments (
  id               bigint PRIMARY KEY,
  post_id          bigint NOT NULL,
  parent_id        bigint,
  author_id        bigint NOT NULL,
  author_name      text NOT NULL,
  body             text NOT NULL,
  idempotency_key  uuid NOT NULL,
  created_at       timestamptz NOT NULL DEFAULT now(),
  deleted_at       timestamptz
);

CREATE TABLE v0.likes (
  post_id     bigint NOT NULL,
  user_id     bigint NOT NULL,
  created_at  timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (post_id, user_id)
);

CREATE SEQUENCE v0.comments_id_seq START 100000000;

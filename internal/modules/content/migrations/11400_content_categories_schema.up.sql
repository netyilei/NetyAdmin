-- +goose Up
-- content_categories：无限层级分类（单分类模型；parent_id 空=根）。
CREATE TABLE content_categories (
    id          text PRIMARY KEY,             -- ULID
    parent_id   text,                         -- 空=根；FK 在 12402 constraints
    name        text NOT NULL,
    sort_order  integer NOT NULL DEFAULT 0,   -- 同级升序（值小在前）
    status      smallint NOT NULL DEFAULT 1,  -- 1=enabled 2=disabled
    version     integer NOT NULL DEFAULT 1,   -- 乐观锁
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    created_by  text NOT NULL DEFAULT '',
    updated_by  text NOT NULL DEFAULT '',
    CONSTRAINT ck_content_categories_status CHECK (status IN (1, 2)),
    CONSTRAINT ck_content_categories_name CHECK (char_length(btrim(name)) BETWEEN 1 AND 50),
    CONSTRAINT ck_content_categories_self_parent CHECK (parent_id IS NULL OR parent_id <> id)
);

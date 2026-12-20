-- +goose Up
-- content_articles：文章（单分类 + 草稿/发布/隐藏 + 置顶 + 标题色 + 封面 + 软删回收站）。
CREATE TABLE content_articles (
    id           text PRIMARY KEY,             -- ULID
    category_id  text,                         -- 空=未分类；FK 在 12403 constraints
    title        text NOT NULL,
    summary      text NOT NULL DEFAULT '',     -- 简介（<=500；空=读取期正文摘要兜底）
    content_doc  text NOT NULL DEFAULT '',     -- 校验后的 TipTap JSON 文档（非裸 HTML）
    cover_url    text NOT NULL DEFAULT '',     -- 稳定公开 URL
    title_color  text NOT NULL DEFAULT '#303133', -- 默认近黑；始终 #RRGGBB
    author_id    text NOT NULL,                -- 发布人（创建管理员 ID）
    author_name  text NOT NULL DEFAULT '',     -- 发布人名称快照
    status       smallint NOT NULL DEFAULT 0,  -- 0=draft 1=published 2=hidden
    published_at timestamptz,                  -- 未来时间=定时显示（查询派生，无定时任务）
    is_pinned    boolean NOT NULL DEFAULT false,
    pinned_at    timestamptz,                  -- 置顶时间（多置顶按此倒序）
    version      integer NOT NULL DEFAULT 1,   -- 乐观锁
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    created_by   text NOT NULL DEFAULT '',
    updated_by   text NOT NULL DEFAULT '',
    deleted_at   timestamptz,                  -- 软删回收站（manifest soft_delete）
    CONSTRAINT ck_content_articles_status CHECK (status IN (0, 1, 2)),
    CONSTRAINT ck_content_articles_title CHECK (char_length(btrim(title)) BETWEEN 1 AND 200),
    CONSTRAINT ck_content_articles_summary CHECK (char_length(summary) <= 500),
    CONSTRAINT ck_content_articles_title_color CHECK (title_color ~ '^#[0-9A-Fa-f]{6}$'),
    CONSTRAINT ck_content_articles_published CHECK (status = 0 OR published_at IS NOT NULL),
    CONSTRAINT ck_content_articles_pinned CHECK ((is_pinned AND pinned_at IS NOT NULL) OR (NOT is_pinned AND pinned_at IS NULL))
);

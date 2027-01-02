-- +goose Up
-- 内容用数据目录里的 secret.key 加密，只拿到数据库解不开。
CREATE TABLE settings (
    name  text PRIMARY KEY,
    value bytea NOT NULL
);

-- 按 position 依次尝试，第一个是主用，其余是备用。
CREATE TABLE ai_providers (
    id       bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name     text NOT NULL,
    base_url text NOT NULL,
    api_key  bytea NOT NULL,
    model    text NOT NULL,
    enabled  boolean NOT NULL DEFAULT true,
    position integer NOT NULL
);

-- 文件在所在的组里经过的目录名，识别时要用。
ALTER TABLE drive_files ADD COLUMN folders text[] NOT NULL DEFAULT '{}';
ALTER TABLE scan_folders ADD COLUMN folders text[] NOT NULL DEFAULT '{}';

-- moving：正要整组移到“未识别”；splitting：在“未识别”里新建的一组，文件正在移进来。
ALTER TABLE pending_groups
    ADD COLUMN place   text NOT NULL DEFAULT 'pending' CHECK (place IN ('pending', 'moving', 'splitting', 'unmatched')),
    ADD COLUMN move_at timestamptz;

-- skipped：花絮、预告、样片等，不识别也不算失败。
ALTER TABLE file_steps DROP CONSTRAINT file_steps_status_check;
ALTER TABLE file_steps ADD CONSTRAINT file_steps_status_check CHECK (status IN ('pending', 'running', 'done', 'failed', 'skipped'));
DROP INDEX file_steps_open_idx;
CREATE INDEX file_steps_open_idx ON file_steps (step, status) WHERE status IN ('pending', 'running', 'failed');

-- TMDb 里的一部作品。入库前只在这里，网页和播放器看不到。
CREATE TABLE works (
    id             bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    kind           text NOT NULL CHECK (kind IN ('movie', 'series')),
    tmdb_id        integer NOT NULL,
    title          text NOT NULL,
    original_title text NOT NULL,
    year           integer,
    poster         text NOT NULL DEFAULT '',
    genres         integer[] NOT NULL DEFAULT '{}',
    type           text NOT NULL DEFAULT '',
    language       text NOT NULL DEFAULT '',
    countries      text[] NOT NULL DEFAULT '{}',
    -- 第一次识别时定下，之后不自动改。
    library_id     bigint NOT NULL REFERENCES libraries,
    UNIQUE (kind, tmdb_id)
);

-- 每个视频识别的结果。work_id 为空是没认出来，候选留给人工匹配。
CREATE TABLE file_matches (
    file_id     bigint PRIMARY KEY REFERENCES drive_files ON DELETE CASCADE,
    work_id     bigint REFERENCES works,
    season      integer,
    episode     integer,
    episode_end integer,
    source      text NOT NULL DEFAULT '' CHECK (source IN ('', 'id', 'rule', 'ai', 'manual')),
    score       integer NOT NULL DEFAULT 0,
    -- 同一组里认成同一个片名的文件，标签相同，待处理里合成一行。
    label       text NOT NULL DEFAULT '',
    version     jsonb NOT NULL DEFAULT '{}',
    candidates  jsonb NOT NULL DEFAULT '[]'
);
CREATE INDEX file_matches_work_id_idx ON file_matches (work_id);

-- +goose Down
DROP TABLE file_matches;
DROP TABLE works;
DROP INDEX file_steps_open_idx;
DELETE FROM file_steps WHERE status = 'skipped';
ALTER TABLE file_steps DROP CONSTRAINT file_steps_status_check;
ALTER TABLE file_steps ADD CONSTRAINT file_steps_status_check CHECK (status IN ('pending', 'running', 'done', 'failed'));
CREATE INDEX file_steps_open_idx ON file_steps (step, status) WHERE status <> 'done';
DELETE FROM pending_groups WHERE place <> 'pending';
ALTER TABLE pending_groups DROP COLUMN place, DROP COLUMN move_at;
ALTER TABLE scan_folders DROP COLUMN folders;
ALTER TABLE drive_files DROP COLUMN folders;
DROP TABLE ai_providers;
DROP TABLE settings;

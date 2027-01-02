-- +goose Up
-- 每个账号各有三个目录：115 不能跨账号移动文件。
CREATE TABLE media_folders (
    account_id bigint NOT NULL REFERENCES drive_accounts ON DELETE CASCADE,
    role       text NOT NULL CHECK (role IN ('pending', 'library', 'unmatched')),
    dir_id     text NOT NULL,
    -- 从根目录开始的路径，只用来显示。
    path       text NOT NULL,
    -- 用户自己选的目录不见了要报错，默认位置的会重建。
    custom     boolean NOT NULL DEFAULT false,
    PRIMARY KEY (account_id, role),
    UNIQUE (account_id, dir_id)
);

-- 编号固定，小于 1000，不和条目编号重复；1 已被 Emby 协议里的测试媒体库占用。
-- position 只决定显示顺序，匹配顺序由 key 对应的规则决定。
CREATE TABLE libraries (
    id       bigint PRIMARY KEY CHECK (id < 1000),
    key      text NOT NULL UNIQUE,
    kind     text NOT NULL CHECK (kind IN ('movie', 'series')),
    name     text NOT NULL UNIQUE,
    position integer NOT NULL,
    enabled  boolean NOT NULL DEFAULT true,
    -- 兜底的分类不能停用，否则有的作品没有地方放。
    fallback boolean NOT NULL DEFAULT false,
    CHECK (enabled OR NOT fallback)
);
INSERT INTO libraries (id, key, kind, name, position, fallback) VALUES
    (101, 'movie_animation', 'movie',  '动画电影', 1,  false),
    (102, 'movie_chinese',   'movie',  '华语电影', 2,  false),
    (103, 'movie_jpkr',      'movie',  '日韩电影', 3,  false),
    (104, 'movie_western',   'movie',  '欧美电影', 4,  false),
    (105, 'movie_other',     'movie',  '其他电影', 5,  true),
    (201, 'series_donghua',  'series', '国产动画', 6,  false),
    (202, 'series_anime',    'series', '日番',     7,  false),
    (203, 'series_docu',     'series', '纪录片',   8,  false),
    (204, 'series_variety',  'series', '综艺',     9,  false),
    (205, 'series_chinese',  'series', '华语剧',   10, false),
    (206, 'series_jpkr',     'series', '日韩剧',   11, false),
    (207, 'series_western',  'series', '欧美剧',   12, false),
    (208, 'series_other',    'series', '其他剧集', 13, true);

CREATE TABLE scans (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    account_id  bigint NOT NULL REFERENCES drive_accounts ON DELETE CASCADE,
    -- waiting：目录都看过了，还有文件在上传，到 next_at 再看一次。
    status      text NOT NULL CHECK (status IN ('queued', 'running', 'waiting', 'stopped', 'done')),
    reason      text NOT NULL DEFAULT '',
    -- 每次开始、继续、停止都加一，旧的后台任务据此退出。
    run         integer NOT NULL DEFAULT 1,
    -- 从待整理往下看的轮数，第一轮是全量，之后只复查没传完的。
    pass        integer NOT NULL DEFAULT 0,
    -- 连续失败的次数，成功一次就清零。
    attempts    integer NOT NULL DEFAULT 0,
    folders     integer NOT NULL DEFAULT 0,
    videos      integer NOT NULL DEFAULT 0,
    subtitles   integer NOT NULL DEFAULT 0,
    created_at  timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz,
    next_at     timestamptz
);
CREATE UNIQUE INDEX scans_active_idx ON scans (account_id) WHERE status IN ('queued', 'running', 'waiting');
CREATE INDEX scans_account_id_idx ON scans (account_id, id);

-- 待整理下第一层的一项：一个文件夹，或一个散放的视频和它的字幕。整组都传完才往下走。
CREATE TABLE pending_groups (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    account_id  bigint NOT NULL REFERENCES drive_accounts ON DELETE CASCADE,
    drive_id    text NOT NULL,
    name        text NOT NULL,
    dir         boolean NOT NULL,
    digest      text NOT NULL DEFAULT '',
    complete    boolean NOT NULL DEFAULT false,
    checking_at timestamptz NOT NULL DEFAULT now(),
    changed_at  timestamptz NOT NULL DEFAULT now(),
    -- 为空表示还在上传，后面的步骤不能处理这一组。
    settled_at  timestamptz,
    UNIQUE (account_id, drive_id)
);

-- 一次扫描里要看的目录。没看完的留着，停止或重启后接着看。
CREATE TABLE scan_folders (
    id       bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    scan_id  bigint NOT NULL REFERENCES scans ON DELETE CASCADE,
    group_id bigint REFERENCES pending_groups ON DELETE CASCADE,
    dir_id   text NOT NULL,
    digest   text,
    complete boolean NOT NULL DEFAULT false,
    UNIQUE (scan_id, dir_id)
);
CREATE INDEX scan_folders_group_id_idx ON scan_folders (group_id);

ALTER TABLE drive_files
    ADD COLUMN kind      text NOT NULL DEFAULT 'video' CHECK (kind IN ('video', 'subtitle')),
    ADD COLUMN parent_id text NOT NULL DEFAULT '',
    ADD COLUMN group_id  bigint REFERENCES pending_groups ON DELETE SET NULL,
    ADD COLUMN complete  boolean NOT NULL DEFAULT true,
    ADD COLUMN seen_at   timestamptz;
CREATE INDEX drive_files_group_id_idx ON drive_files (group_id);

-- 每个视频每一步一行，走到了才有。探测和翻译失败不挡住后面的步骤，所以不能只记一个“当前步骤”。
CREATE TABLE file_steps (
    file_id    bigint NOT NULL REFERENCES drive_files ON DELETE CASCADE,
    step       text NOT NULL CHECK (step IN ('scan', 'identify', 'probe', 'organize', 'scrape', 'translate', 'ingest')),
    status     text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'running', 'done', 'failed')),
    reason     text NOT NULL DEFAULT '',
    attempts   integer NOT NULL DEFAULT 0,
    next_at    timestamptz,
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (file_id, step)
);
CREATE INDEX file_steps_open_idx ON file_steps (step, status) WHERE status <> 'done';

-- +goose Down
DROP TABLE file_steps;
DELETE FROM drive_files WHERE kind = 'subtitle';
ALTER TABLE drive_files DROP COLUMN kind, DROP COLUMN parent_id, DROP COLUMN group_id, DROP COLUMN complete, DROP COLUMN seen_at;
DROP TABLE scan_folders;
DROP TABLE pending_groups;
DROP TABLE scans;
DROP TABLE libraries;
DROP TABLE media_folders;

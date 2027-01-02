-- +goose Up
-- 探测、整理和移到“未识别”遇到风控或登录失效时，停下整个账号，等用户点继续。扫描另有自己的停止和继续。
ALTER TABLE drive_accounts ADD COLUMN stopped text NOT NULL DEFAULT '' CHECK (stopped IN ('', 'blocked', 'login_required'));
UPDATE drive_accounts a SET stopped = s.reason FROM file_steps s JOIN drive_files f ON f.id = s.file_id
WHERE f.account_id = a.id AND s.step = 'probe' AND s.status = 'pending' AND s.reason IN ('blocked', 'login_required');
UPDATE file_steps SET reason = '' WHERE step = 'probe' AND status = 'pending' AND reason IN ('blocked', 'login_required');

-- 手动指定过分类的，不再自动改。
ALTER TABLE works ADD COLUMN library_manual boolean NOT NULL DEFAULT false;

-- library：已进媒体库，扫描不再核对和清理。plan_at 是整理计划没做成时，下次再试的时间。
ALTER TABLE pending_groups DROP CONSTRAINT pending_groups_place_check;
ALTER TABLE pending_groups ADD CONSTRAINT pending_groups_place_check
    CHECK (place IN ('pending', 'moving', 'splitting', 'unmatched', 'library'));
ALTER TABLE pending_groups ADD COLUMN plan_at timestamptz;

-- 媒体库里的文件夹，每个账号各一份。work_id 为空的是分类文件夹。
CREATE TABLE library_dirs (
    account_id bigint NOT NULL REFERENCES drive_accounts ON DELETE CASCADE,
    library_id bigint NOT NULL REFERENCES libraries,
    work_id    bigint REFERENCES works ON DELETE CASCADE,
    dir_id     text NOT NULL,
    name       text NOT NULL
);
CREATE UNIQUE INDEX library_dirs_library_idx ON library_dirs (account_id, library_id) WHERE work_id IS NULL;
CREATE UNIQUE INDEX library_dirs_work_idx ON library_dirs (account_id, work_id) WHERE work_id IS NOT NULL;

-- 一次整理，也是它的记录。计划先整个存下来再动文件，中断后按文件编号核对，只补没做完的。
CREATE TABLE organize_runs (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    account_id  bigint NOT NULL REFERENCES drive_accounts ON DELETE CASCADE,
    -- 待整理里的哪一组，整理完就清空。
    group_id    bigint REFERENCES pending_groups ON DELETE SET NULL,
    work_id     bigint NOT NULL REFERENCES works,
    -- category：换媒体库；match：修正匹配；undo：撤回 organize。撤回换媒体库和修正匹配时，种类不变，undo_of 不为空。
    kind        text NOT NULL CHECK (kind IN ('organize', 'undo', 'category', 'match')),
    -- planned：等用户确认；queued：已确认；running：正在改名和移动。
    status      text NOT NULL CHECK (status IN ('planned', 'queued', 'running', 'done', 'failed')),
    reason      text NOT NULL DEFAULT '',
    -- 做计划时那一组的内容摘要，变了就重新做计划。
    digest      text NOT NULL DEFAULT '',
    -- 里面的视频，不含花絮。
    files       bigint[] NOT NULL,
    plan        jsonb NOT NULL,
    undo_of     bigint REFERENCES organize_runs ON DELETE CASCADE,
    undone      boolean NOT NULL DEFAULT false,
    -- 一起确认的同一部作品，是其中最小的编号，记录里合成一条。
    batch       bigint,
    attempts    integer NOT NULL DEFAULT 0,
    next_at     timestamptz,
    created_at  timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz
);
CREATE INDEX organize_runs_open_idx ON organize_runs (account_id, status) WHERE status IN ('planned', 'queued', 'running');
CREATE INDEX organize_runs_group_id_idx ON organize_runs (group_id);

-- 外挂字幕属于哪个视频，以及本地的那一份。
CREATE TABLE subtitles (
    file_id       bigint PRIMARY KEY REFERENCES drive_files ON DELETE CASCADE,
    -- 为空表示用户说它不属于任何视频。
    video_id      bigint REFERENCES drive_files ON DELETE CASCADE,
    -- 语言和用途，例如 zh-CN、en.forced，认不出时为空。
    tag           text NOT NULL DEFAULT '',
    original_name text NOT NULL,
    -- 本地应在的相对路径，为空表示还没进媒体库。
    path          text NOT NULL DEFAULT '',
    -- 本地实际在的相对路径，和 path 不同时要下载、移动或删掉。
    stored        text NOT NULL DEFAULT '',
    attempts      integer NOT NULL DEFAULT 0,
    next_at       timestamptz
);
CREATE INDEX subtitles_video_id_idx ON subtitles (video_id);

-- +goose Down
DROP TABLE subtitles;
DROP TABLE organize_runs;
DROP TABLE library_dirs;
DELETE FROM pending_groups WHERE place = 'library';
ALTER TABLE pending_groups DROP COLUMN plan_at;
ALTER TABLE pending_groups DROP CONSTRAINT pending_groups_place_check;
ALTER TABLE pending_groups ADD CONSTRAINT pending_groups_place_check CHECK (place IN ('pending', 'moving', 'splitting', 'unmatched'));
ALTER TABLE works DROP COLUMN library_manual;
ALTER TABLE drive_accounts DROP COLUMN stopped;

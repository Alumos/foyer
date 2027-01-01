-- +goose Up
-- 网页会话和 Emby 会话不能互用：Emby 令牌会出现在播放地址里，泄露后不该能管理 Foyer。
ALTER TABLE sessions ADD COLUMN kind text NOT NULL DEFAULT 'web' CHECK (kind IN ('web', 'emby'));

CREATE TABLE drive_files (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    account_id  bigint NOT NULL REFERENCES drive_accounts ON DELETE CASCADE,
    file_id     text NOT NULL,
    pick_code   text NOT NULL,
    name        text NOT NULL,
    size        bigint NOT NULL,
    sha1        text NOT NULL,
    duration_ms bigint NOT NULL DEFAULT 0,
    UNIQUE (account_id, file_id)
);

-- 1000 以内留给 Emby 协议里的媒体库编号。
CREATE TABLE items (
    id         bigint GENERATED ALWAYS AS IDENTITY (START WITH 1000) PRIMARY KEY,
    type       text NOT NULL,
    title      text NOT NULL,
    year       integer,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE item_files (
    item_id bigint NOT NULL REFERENCES items ON DELETE CASCADE,
    file_id bigint NOT NULL UNIQUE REFERENCES drive_files ON DELETE CASCADE,
    PRIMARY KEY (item_id, file_id)
);

CREATE TABLE play_states (
    user_id        bigint NOT NULL REFERENCES users ON DELETE CASCADE,
    item_id        bigint NOT NULL REFERENCES items ON DELETE CASCADE,
    position_ms    bigint NOT NULL DEFAULT 0,
    play_count     integer NOT NULL DEFAULT 0,
    played         boolean NOT NULL DEFAULT false,
    last_played_at timestamptz,
    PRIMARY KEY (user_id, item_id)
);
CREATE INDEX play_states_item_id_idx ON play_states (item_id);

-- +goose Down
DROP TABLE play_states;
DROP TABLE item_files;
DROP TABLE items;
DROP TABLE drive_files;
DELETE FROM sessions WHERE kind = 'emby';
ALTER TABLE sessions DROP COLUMN kind;

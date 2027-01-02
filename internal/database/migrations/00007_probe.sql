-- +goose Up
-- 从影片内容里读到的信息。内容相同的文件共用一份，只读一次。
CREATE TABLE media_info (
    sha1      text NOT NULL,
    size      bigint NOT NULL,
    info      jsonb NOT NULL,
    probed_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (sha1, size)
);

-- 含 BDMV 的文件夹是一套原盘，在 drive_files 里只占一行：编号是文件夹的，SHA1 由里面的文件算出，大小是视频的总和。
ALTER TABLE drive_files ADD COLUMN disc boolean NOT NULL DEFAULT false;

-- 原盘里的播放列表和视频，只用来找正片，不单独识别。
CREATE TABLE disc_files (
    disc_id   bigint NOT NULL REFERENCES drive_files ON DELETE CASCADE,
    file_id   text NOT NULL,
    pick_code text NOT NULL,
    name      text NOT NULL,
    sha1      text NOT NULL,
    size      bigint NOT NULL,
    seen_at   timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (disc_id, file_id)
);

-- 正在看的目录属于哪一套原盘，是原盘文件夹的编号。
ALTER TABLE scan_folders ADD COLUMN disc text;

-- +goose Down
ALTER TABLE scan_folders DROP COLUMN disc;
DROP TABLE disc_files;
DELETE FROM drive_files WHERE disc;
ALTER TABLE drive_files DROP COLUMN disc;
DROP TABLE media_info;

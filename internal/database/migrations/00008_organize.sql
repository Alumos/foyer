-- +goose Up
-- 探测、整理和移到“未识别”遇到风控或登录失效时，停下整个账号，等用户点继续。扫描另有自己的停止和继续。
ALTER TABLE drive_accounts ADD COLUMN stopped text NOT NULL DEFAULT '' CHECK (stopped IN ('', 'blocked', 'login_required'));
UPDATE drive_accounts a SET stopped = s.reason FROM file_steps s JOIN drive_files f ON f.id = s.file_id
WHERE f.account_id = a.id AND s.step = 'probe' AND s.status = 'pending' AND s.reason IN ('blocked', 'login_required');
UPDATE file_steps SET reason = '' WHERE step = 'probe' AND status = 'pending' AND reason IN ('blocked', 'login_required');

-- 手动指定过分类的，不再自动改。
ALTER TABLE works ADD COLUMN library_manual boolean NOT NULL DEFAULT false;

-- organizing：正在整理；library：已进媒体库，扫描不再核对和清理。
ALTER TABLE pending_groups DROP CONSTRAINT pending_groups_place_check;
ALTER TABLE pending_groups ADD CONSTRAINT pending_groups_place_check
    CHECK (place IN ('pending', 'moving', 'splitting', 'unmatched', 'organizing', 'library'));

-- +goose Down
DELETE FROM pending_groups WHERE place IN ('organizing', 'library');
ALTER TABLE pending_groups DROP CONSTRAINT pending_groups_place_check;
ALTER TABLE pending_groups ADD CONSTRAINT pending_groups_place_check CHECK (place IN ('pending', 'moving', 'splitting', 'unmatched'));
ALTER TABLE works DROP COLUMN library_manual;
ALTER TABLE drive_accounts DROP COLUMN stopped;

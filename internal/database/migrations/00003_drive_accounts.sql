-- +goose Up
CREATE TABLE drive_accounts (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    -- 115 的用户 ID。重复扫码更新同一行。
    user_id       text NOT NULL UNIQUE,
    name          text NOT NULL,
    app           text NOT NULL,
    -- 加密后的凭据，密钥在数据目录里。
    credentials   bytea NOT NULL,
    status        text NOT NULL CHECK (status IN ('ok', 'login_required', 'blocked')),
    blocked_until timestamptz,
    space_total   bigint NOT NULL DEFAULT 0,
    space_used    bigint NOT NULL DEFAULT 0,
    checked_at    timestamptz,
    created_at    timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE drive_accounts;

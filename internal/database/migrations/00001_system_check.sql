-- +goose Up
CREATE TABLE system_check (
    name       text PRIMARY KEY,
    checked_at timestamptz NOT NULL
);

-- +goose Down
DROP TABLE system_check;

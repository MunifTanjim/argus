-- +goose Up
-- +goose StatementBegin

ALTER TABLE orch_message ADD COLUMN depth INTEGER NOT NULL DEFAULT 1;

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin

ALTER TABLE orch_message DROP COLUMN depth;

-- +goose StatementEnd

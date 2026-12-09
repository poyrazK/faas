-- +goose Up
ALTER TABLE apps ADD COLUMN github_native_preview_required boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE apps DROP COLUMN github_native_preview_required;

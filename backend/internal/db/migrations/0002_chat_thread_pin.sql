-- +goose Up
ALTER TABLE chat_thread ADD COLUMN pinned_at INTEGER;

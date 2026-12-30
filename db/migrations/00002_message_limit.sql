-- +goose Up
-- 1人が続けて送った連絡を数える。
CREATE INDEX messages_author ON messages (author, sent_at);

-- +goose Down
DROP INDEX messages_author;

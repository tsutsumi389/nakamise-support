-- +goose Up
CREATE TABLE threads (
    id              uuid PRIMARY KEY,
    shop_id         text NOT NULL,
    shop_name       text NOT NULL,
    buyer           text NOT NULL,
    -- 商品への問い合わせでだけ入る
    product_id      text NOT NULL,
    product_name    text NOT NULL,
    -- 注文への問い合わせでだけ入る
    order_id        text NOT NULL,
    seller_order_id text NOT NULL,
    order_number    text NOT NULL,
    subject         text NOT NULL,
    status          text NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'escalated', 'resolved')),
    -- 新しい連絡ほど大きいので、並べるのにも使う
    last_message_id uuid NOT NULL,
    last_message_at timestamptz NOT NULL,
    last_sender     text NOT NULL,
    buyer_unread    boolean NOT NULL,
    shop_unread     boolean NOT NULL,
    staff_unread    boolean NOT NULL DEFAULT false,
    idempotency_key text NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    UNIQUE (buyer, idempotency_key)
);
CREATE INDEX threads_buyer ON threads (buyer, last_message_id);
CREATE INDEX threads_shop ON threads (shop_id, last_message_id);
CREATE INDEX threads_staff ON threads (last_message_id) WHERE status <> 'open';

CREATE TABLE messages (
    id              uuid PRIMARY KEY,
    thread_id       uuid NOT NULL REFERENCES threads,
    sender          text NOT NULL CHECK (sender IN ('buyer', 'shop', 'staff')),
    -- 送った人のログインID
    author          text NOT NULL,
    body            text NOT NULL,
    idempotency_key text NOT NULL,
    sent_at         timestamptz NOT NULL,
    UNIQUE (thread_id, author, idempotency_key)
);

CREATE TABLE reports (
    id           uuid PRIMARY KEY,
    shop_id      text NOT NULL,
    product_id   uuid NOT NULL,
    product_name text NOT NULL,
    reporter     text NOT NULL,
    reason       integer NOT NULL,
    detail       text NOT NULL,
    reported_at  timestamptz NOT NULL DEFAULT now(),
    resolved     boolean NOT NULL DEFAULT false,
    note         text NOT NULL DEFAULT ''
);
-- 同じ人が同じ商品を何度知らせても、対応するまでは1件
CREATE UNIQUE INDEX reports_open ON reports (product_id, reporter) WHERE NOT resolved;
CREATE INDEX reports_list ON reports (resolved, id);

CREATE TABLE reviews (
    id              uuid PRIMARY KEY,
    shop_id         text NOT NULL,
    product_id      uuid NOT NULL,
    product_name    text NOT NULL,
    buyer           text NOT NULL,
    seller_order_id uuid NOT NULL,
    rating          integer NOT NULL CHECK (rating BETWEEN 1 AND 5),
    body            text NOT NULL,
    reply           text NOT NULL DEFAULT '',
    hidden          boolean NOT NULL DEFAULT false,
    posted_at       timestamptz NOT NULL DEFAULT now(),
    UNIQUE (seller_order_id, product_id)
);
CREATE INDEX reviews_product ON reviews (product_id, id) WHERE NOT hidden;
CREATE INDEX reviews_shop ON reviews (shop_id, id);

-- 商品ごとの評価の合計。知らせるたびに revision を増やす
CREATE TABLE product_ratings (
    product_id   uuid PRIMARY KEY,
    revision     bigint NOT NULL,
    review_count bigint NOT NULL CHECK (review_count >= 0),
    rating_sum   bigint NOT NULL CHECK (rating_sum >= 0)
);

-- +goose Down
DROP TABLE product_ratings, reviews, reports, messages, threads;

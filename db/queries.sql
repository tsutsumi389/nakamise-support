-- name: InsertThread :one
INSERT INTO threads (id, shop_id, shop_name, buyer, product_id, product_name, order_id, seller_order_id, order_number, subject,
    last_message_id, last_message_at, last_sender, buyer_unread, shop_unread, idempotency_key)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, 'buyer', false, true, $13)
RETURNING *;

-- name: FindThreadByKey :one
SELECT * FROM threads WHERE buyer = $1 AND idempotency_key = $2;

-- name: LockBuyer :exec
SELECT pg_advisory_xact_lock(hashtextextended(sqlc.arg(buyer)::text, 0));

-- name: CountRecentThreads :one
SELECT count(*) FROM threads WHERE buyer = $1 AND created_at > $2;

-- name: GetThread :one
SELECT * FROM threads WHERE id = $1;

-- name: LockThread :one
SELECT * FROM threads WHERE id = $1 FOR UPDATE;

-- name: SaveThread :one
UPDATE threads SET status = $2, last_message_id = $3, last_message_at = $4, last_sender = $5, buyer_unread = $6, shop_unread = $7, staff_unread = $8
WHERE id = $1 RETURNING *;

-- name: InsertMessage :execrows
INSERT INTO messages (id, thread_id, sender, author, body, idempotency_key, sent_at) VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (thread_id, author, idempotency_key) DO NOTHING;

-- name: CountRecentMessages :one
SELECT count(*) FROM messages WHERE author = $1 AND sent_at > $2;

-- name: ListMessages :many
SELECT * FROM messages WHERE thread_id = $1 ORDER BY id;

-- name: ListBuyerThreads :many
SELECT * FROM threads
WHERE buyer = $1 AND last_message_id < sqlc.arg(before) AND (sqlc.arg(status)::text = '' OR status = sqlc.arg(status)) AND (NOT sqlc.arg(unread_only)::boolean OR buyer_unread)
ORDER BY last_message_id DESC LIMIT sqlc.arg(max_rows);

-- name: ListShopThreads :many
SELECT * FROM threads
WHERE shop_id = $1 AND last_message_id < sqlc.arg(before) AND (sqlc.arg(status)::text = '' OR status = sqlc.arg(status)) AND (NOT sqlc.arg(unread_only)::boolean OR shop_unread)
ORDER BY last_message_id DESC LIMIT sqlc.arg(max_rows);

-- 運営は、相談された問い合わせだけを見られる。
-- name: ListStaffThreads :many
SELECT * FROM threads
WHERE status <> 'open' AND last_message_id < sqlc.arg(before) AND (sqlc.arg(status)::text = '' OR status = sqlc.arg(status)) AND (NOT sqlc.arg(unread_only)::boolean OR staff_unread)
ORDER BY last_message_id DESC LIMIT sqlc.arg(max_rows);

-- name: SaveReport :exec
INSERT INTO reports (id, shop_id, product_id, product_name, reporter, reason, detail) VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (product_id, reporter) WHERE NOT resolved DO UPDATE SET reason = excluded.reason, detail = excluded.detail;

-- name: ListReports :many
SELECT * FROM reports WHERE resolved = $1 AND id < sqlc.arg(before) ORDER BY id DESC LIMIT sqlc.arg(max_rows);

-- name: ResolveReport :one
UPDATE reports SET resolved = true, note = $2 WHERE id = $1 AND NOT resolved RETURNING *;

-- name: InsertReview :one
INSERT INTO reviews (id, shop_id, product_id, product_name, buyer, seller_order_id, rating, body) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
ON CONFLICT (seller_order_id, product_id) DO NOTHING RETURNING *;

-- name: ListReviews :many
SELECT * FROM reviews WHERE product_id = $1 AND NOT hidden AND id < sqlc.arg(before) ORDER BY id DESC LIMIT sqlc.arg(max_rows);

-- name: ListMyReviews :many
SELECT * FROM reviews WHERE buyer = $1 AND seller_order_id = ANY(sqlc.arg(seller_order_ids)::uuid[]) ORDER BY id;

-- 運営だけが、店舗を空にしてすべての店舗を見られる。
-- name: ListShopReviews :many
SELECT * FROM reviews WHERE (sqlc.arg(shop_id)::text = '' OR shop_id = sqlc.arg(shop_id)) AND id < sqlc.arg(before) ORDER BY id DESC LIMIT sqlc.arg(max_rows);

-- name: ReplyReview :one
UPDATE reviews SET reply = $3 WHERE shop_id = $1 AND id = $2 AND NOT hidden RETURNING *;

-- name: HideReview :one
UPDATE reviews SET hidden = true WHERE id = $1 AND NOT hidden RETURNING *;

-- name: AddRating :one
INSERT INTO product_ratings (product_id, revision, review_count, rating_sum) VALUES (sqlc.arg(product_id), 1, sqlc.arg(count), sqlc.arg(rating))
ON CONFLICT (product_id) DO UPDATE SET revision = product_ratings.revision + 1, review_count = product_ratings.review_count + excluded.review_count, rating_sum = product_ratings.rating_sum + excluded.rating_sum
RETURNING *;

-- name: SubtractRating :one
UPDATE product_ratings SET revision = revision + 1, review_count = review_count - 1, rating_sum = rating_sum - sqlc.arg(rating)::bigint WHERE product_id = $1 RETURNING *;

-- name: GetRating :one
SELECT * FROM product_ratings WHERE product_id = $1;

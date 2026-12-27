package support

import (
	"context"
	"errors"
	"slices"
	"time"
	"uuid"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	orderv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/order/v1"
	supportv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/support/v1"
	"github.com/tsutsumi389/nakamise-service-kit/audit"
	"github.com/tsutsumi389/nakamise-service-kit/authn"
	"github.com/tsutsumi389/nakamise-service-kit/postgres"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/tsutsumi389/nakamise-support/internal/store"
)

const reviewPageSize = 20

func (h *Handler) PostReview(ctx context.Context, req *connect.Request[supportv1.PostReviewRequest]) (*connect.Response[supportv1.PostReviewResponse], error) {
	me, err := member(ctx)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	body, err := text("レビュー", m.GetBody(), 0, 2000)
	if err != nil {
		return nil, err
	}
	if m.GetRating() < 1 || m.GetRating() > 5 {
		return nil, invalid("評価は1から5です")
	}
	_, so, err := h.sellerOrder(ctx, me, m.GetOrderId(), m.GetSellerOrderId())
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(so.GetLines(), func(l *orderv1.OrderLine) bool { return l.GetProductId() == m.GetProductId() })
	if i < 0 {
		return nil, notFound()
	}
	if so.GetStatus() != orderv1.SellerOrderStatus_SELLER_ORDER_STATUS_DELIVERED {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("レビューは、商品が届いてから書けます"))
	}
	var r store.Review
	if err := postgres.InTx(ctx, h.DB, func(tx pgx.Tx) error {
		q := store.New(tx)
		r, err = q.InsertReview(ctx, store.InsertReviewParams{
			ID: uuid.NewV7().String(), ShopID: so.GetShopId(), ProductID: m.GetProductId(), ProductName: so.GetLines()[i].GetProductName(),
			Buyer: me, SellerOrderID: so.GetId(), Rating: m.GetRating(), Body: body,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return connect.NewError(connect.CodeAlreadyExists, errors.New("この商品のレビューは、もう書いています"))
		}
		if err != nil {
			return err
		}
		rating, err := q.AddRating(ctx, store.AddRatingParams{ProductID: r.ProductID, Count: 1, Rating: int64(r.Rating)})
		if err != nil {
			return err
		}
		return h.announceRating(ctx, tx, r.ShopID, rating)
	}); err != nil {
		return nil, err
	}
	return connect.NewResponse(&supportv1.PostReviewResponse{Review: review(r)}), nil
}

func (h *Handler) ListReviews(ctx context.Context, req *connect.Request[supportv1.ListReviewsRequest]) (*connect.Response[supportv1.ListReviewsResponse], error) {
	if err := requireID(req.Msg.GetProductId()); err != nil {
		return nil, err
	}
	before, size, err := page(req.Msg, reviewPageSize)
	if err != nil {
		return nil, err
	}
	q := store.New(h.DB)
	rows, err := q.ListReviews(ctx, store.ListReviewsParams{ProductID: req.Msg.GetProductId(), Before: before, MaxRows: int32(size + 1)})
	if err != nil {
		return nil, err
	}
	rating, err := q.GetRating(ctx, req.Msg.GetProductId())
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	res := &supportv1.ListReviewsResponse{Count: rating.ReviewCount}
	if n := rating.ReviewCount; n > 0 {
		res.RatingX10 = int32((rating.RatingSum*20 + n) / (2 * n)) // 四捨五入
	}
	rows, res.NextPageToken = cut(rows, size, func(r store.Review) string { return r.ID })
	for _, r := range rows {
		res.Reviews = append(res.Reviews, review(r))
	}
	return connect.NewResponse(res), nil
}

func (h *Handler) ListMyReviews(ctx context.Context, req *connect.Request[supportv1.ListMyReviewsRequest]) (*connect.Response[supportv1.ListMyReviewsResponse], error) {
	me, err := member(ctx)
	if err != nil {
		return nil, err
	}
	ids := req.Msg.GetSellerOrderIds()
	if len(ids) > maxPageSize {
		return nil, invalid("店舗別注文は100件までです")
	}
	if err := requireID(ids...); err != nil {
		return nil, err
	}
	rows, err := store.New(h.DB).ListMyReviews(ctx, store.ListMyReviewsParams{Buyer: me, SellerOrderIds: ids})
	if err != nil {
		return nil, err
	}
	res := &supportv1.ListMyReviewsResponse{}
	for _, r := range rows {
		res.Reviews = append(res.Reviews, &supportv1.MyReview{SellerOrderId: r.SellerOrderID, Review: review(r)})
	}
	return connect.NewResponse(res), nil
}

func (h *Handler) ListShopReviews(ctx context.Context, req *connect.Request[supportv1.ListShopReviewsRequest]) (*connect.Response[supportv1.ListShopReviewsResponse], error) {
	if authn.RequireKind(ctx, authn.KindStaff) != nil {
		if err := authn.RequireSeller(ctx, req.Msg.GetShopId()); err != nil {
			return nil, err
		}
	}
	before, size, err := page(req.Msg, defaultPageSize)
	if err != nil {
		return nil, err
	}
	rows, err := store.New(h.DB).ListShopReviews(ctx, store.ListShopReviewsParams{ShopID: req.Msg.GetShopId(), Before: before, MaxRows: int32(size + 1)})
	if err != nil {
		return nil, err
	}
	res := &supportv1.ListShopReviewsResponse{}
	rows, res.NextPageToken = cut(rows, size, func(r store.Review) string { return r.ID })
	for _, r := range rows {
		res.Reviews = append(res.Reviews, review(r))
	}
	return connect.NewResponse(res), nil
}

func (h *Handler) ReplyReview(ctx context.Context, req *connect.Request[supportv1.ReplyReviewRequest]) (*connect.Response[supportv1.ReplyReviewResponse], error) {
	if err := authn.RequireSeller(ctx, req.Msg.GetShopId()); err != nil {
		return nil, err
	}
	if err := requireID(req.Msg.GetReviewId()); err != nil {
		return nil, err
	}
	reply, err := text("返事", req.Msg.GetReply(), 1, 1000)
	if err != nil {
		return nil, err
	}
	var r store.Review
	if err := postgres.InTx(ctx, h.DB, func(tx pgx.Tx) error {
		if r, err = store.New(tx).ReplyReview(ctx, store.ReplyReviewParams{ShopID: req.Msg.GetShopId(), ID: req.Msg.GetReviewId(), Reply: reply}); err != nil {
			return orNotFound(err)
		}
		return audit.Record(ctx, tx, audit.Entry{ShopID: r.ShopID, Action: "review.reply", Target: r.ID})
	}); err != nil {
		return nil, err
	}
	return connect.NewResponse(&supportv1.ReplyReviewResponse{Review: review(r)}), nil
}

func (h *Handler) HideReview(ctx context.Context, req *connect.Request[supportv1.HideReviewRequest]) (*connect.Response[supportv1.HideReviewResponse], error) {
	if err := authn.RequireStaffRole(ctx, roleSupport, roleAdmin); err != nil {
		return nil, err
	}
	if err := requireID(req.Msg.GetReviewId()); err != nil {
		return nil, err
	}
	reason, err := text("理由", req.Msg.GetReason(), 1, 200)
	if err != nil {
		return nil, err
	}
	if err := postgres.InTx(ctx, h.DB, func(tx pgx.Tx) error {
		q := store.New(tx)
		r, err := q.HideReview(ctx, req.Msg.GetReviewId())
		if err != nil {
			return orNotFound(err)
		}
		rating, err := q.SubtractRating(ctx, store.SubtractRatingParams{ProductID: r.ProductID, Rating: int64(r.Rating)})
		if err != nil {
			return err
		}
		if err := audit.Record(ctx, tx, audit.Entry{ShopID: r.ShopID, Action: "review.hide", Target: r.ID, Detail: map[string]any{"reason": reason}}); err != nil {
			return err
		}
		return h.announceRating(ctx, tx, r.ShopID, rating)
	}); err != nil {
		return nil, err
	}
	return connect.NewResponse(&supportv1.HideReviewResponse{}), nil
}

func (h *Handler) announceRating(ctx context.Context, tx pgx.Tx, shopID string, r store.ProductRating) error {
	return h.Outbox.Add(ctx, tx, shopID, time.Now(), &supportv1.ProductRatingChanged{ProductId: r.ProductID, Revision: r.Revision, ReviewCount: r.ReviewCount, RatingSum: r.RatingSum})
}

func review(r store.Review) *supportv1.Review {
	return &supportv1.Review{
		Id: r.ID, ShopId: r.ShopID, ProductId: r.ProductID, ProductName: r.ProductName, Rating: r.Rating, Body: r.Body,
		PostedAt: timestamppb.New(r.PostedAt), Reply: r.Reply, Hidden: r.Hidden,
	}
}

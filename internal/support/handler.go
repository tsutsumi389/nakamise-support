// Package support は、お客さまと店舗の連絡、運営への相談と通報、商品のレビューを扱う。
package support

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"
	"uuid"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	catalogv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/catalog/v1"
	orderv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/order/v1"
	"github.com/tsutsumi389/nakamise-service-kit/authn"
	"github.com/tsutsumi389/nakamise-service-kit/event"
)

// 運営の役割。
const (
	roleAdmin    = "admin"
	roleSupport  = "support"
	roleReviewer = "product_reviewer"
)

const (
	defaultPageSize = 50
	maxPageSize     = 100
)

// Services は、他のサービスへの窓口。
type Services interface {
	Product(ctx context.Context, id string) (*catalogv1.PublicProduct, error)
	ShopName(ctx context.Context, id string) (string, error)
	Order(ctx context.Context, id string) (*orderv1.Order, error)
}

// Handler は SupportService の実装。
type Handler struct {
	DB       *pgxpool.Pool
	Outbox   *event.Outbox
	Services Services
}

func member(ctx context.Context) (string, error) {
	if err := authn.RequireKind(ctx, authn.KindMember); err != nil {
		return "", err
	}
	return subject(ctx), nil
}

func subject(ctx context.Context) string {
	p, _ := authn.FromContext(ctx)
	return p.Subject
}

// product は公開中の商品を返す。
func (h *Handler) product(ctx context.Context, id string) (*catalogv1.PublicProduct, error) {
	if err := requireID(id); err != nil {
		return nil, err
	}
	p, err := h.Services.Product(ctx, id)
	return p, onlyNotFound(err)
}

// sellerOrder は、本人の成立した注文のうち、1店舗の分を返す。他の人の注文は、あることも知らせない。
func (h *Handler) sellerOrder(ctx context.Context, me, orderID, id string) (*orderv1.Order, *orderv1.SellerOrder, error) {
	if err := requireID(orderID); err != nil {
		return nil, nil, err
	}
	o, err := h.Services.Order(ctx, orderID)
	if err != nil {
		return nil, nil, onlyNotFound(err)
	}
	if o.GetBuyerSubject() == me {
		for _, so := range o.GetSellerOrders() {
			if so.GetId() == id && so.GetStatus() > orderv1.SellerOrderStatus_SELLER_ORDER_STATUS_PENDING {
				return o, so, nil
			}
		}
	}
	return nil, nil, notFound()
}

// onlyNotFound は、相手のサービスのエラーのうち、見つからないことだけを呼び出し元に見せる。
func onlyNotFound(err error) error {
	if err != nil && connect.CodeOf(err) == connect.CodeNotFound {
		return notFound()
	}
	return err
}

// text は前後の空白を除き、文字数を確かめる。
func text(what, s string, least, most int) (string, error) {
	s = strings.TrimSpace(s)
	if n := utf8.RuneCountInString(s); n < least || n > most || strings.ContainsRune(s, 0) {
		return "", invalid(what + "の文字数が正しくありません")
	}
	return s, nil
}

func requireID(ids ...string) error {
	for _, id := range ids {
		if u, err := uuid.Parse(id); err != nil || u.String() != id {
			return invalid("IDの形式が正しくありません")
		}
	}
	return nil
}

// page は、一覧の続きの位置と件数を返す。
func page(m interface {
	GetPageToken() string
	GetPageSize() int32
}, size int) (string, int, error) {
	before := m.GetPageToken()
	if before == "" {
		before = uuid.Max().String()
	} else if err := requireID(before); err != nil {
		return "", 0, err
	}
	if n := int(m.GetPageSize()); n > 0 {
		size = min(n, maxPageSize)
	}
	return before, size, nil
}

// cut は、1件多く取った一覧を size 件にし、続きがあれば最後のIDを返す。
func cut[T any](rows []T, size int, id func(T) string) ([]T, string) {
	if len(rows) <= size {
		return rows, ""
	}
	return rows[:size], id(rows[size-1])
}

func invalid(msg string) error { return connect.NewError(connect.CodeInvalidArgument, errors.New(msg)) }

func notFound() error {
	return connect.NewError(connect.CodeNotFound, errors.New("見つかりません"))
}

// orNotFound は、行がなかったことを NotFound にする。
func orNotFound(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return notFound()
	}
	return err
}

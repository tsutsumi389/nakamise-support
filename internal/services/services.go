// Package services は、問い合わせとレビューの相手を確かめるために、他のサービスのAPIを呼ぶ。
package services

import (
	"context"
	"net/http"

	"connectrpc.com/connect"
	catalogv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/catalog/v1"
	"github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/catalog/v1/catalogv1connect"
	orderv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/order/v1"
	"github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/order/v1/orderv1connect"
	sellerv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/seller/v1"
	"github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/seller/v1/sellerv1connect"
)

// Services は support.Services の実装。
type Services struct {
	catalog catalogv1connect.CatalogServiceClient
	order   orderv1connect.OrderServiceClient
	seller  sellerv1connect.SellerServiceClient
}

func New(c *http.Client, gateway string, opts connect.ClientOption) *Services {
	return &Services{
		catalog: catalogv1connect.NewCatalogServiceClient(c, gateway, opts),
		order:   orderv1connect.NewOrderServiceClient(c, gateway, opts),
		seller:  sellerv1connect.NewSellerServiceClient(c, gateway, opts),
	}
}

func (s *Services) Product(ctx context.Context, id string) (*catalogv1.PublicProduct, error) {
	r, err := s.catalog.GetPublicProduct(ctx, connect.NewRequest(&catalogv1.GetPublicProductRequest{ProductId: id}))
	if err != nil {
		return nil, err
	}
	return r.Msg.GetProduct(), nil
}

func (s *Services) ShopName(ctx context.Context, id string) (string, error) {
	r, err := s.seller.GetPublicShop(ctx, connect.NewRequest(&sellerv1.GetPublicShopRequest{ShopId: id}))
	if err != nil {
		return "", err
	}
	return r.Msg.GetShop().GetProfile().GetName(), nil
}

func (s *Services) Order(ctx context.Context, id string) (*orderv1.Order, error) {
	r, err := s.order.GetOrder(ctx, connect.NewRequest(&orderv1.GetOrderRequest{OrderId: id}))
	if err != nil {
		return nil, err
	}
	return r.Msg.GetOrder(), nil
}

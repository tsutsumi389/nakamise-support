package support

import (
	"context"
	"uuid"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	supportv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/support/v1"
	"github.com/tsutsumi389/nakamise-service-kit/audit"
	"github.com/tsutsumi389/nakamise-service-kit/authn"
	"github.com/tsutsumi389/nakamise-service-kit/postgres"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/tsutsumi389/nakamise-support/internal/store"
)

func (h *Handler) ReportProduct(ctx context.Context, req *connect.Request[supportv1.ReportProductRequest]) (*connect.Response[supportv1.ReportProductResponse], error) {
	me, err := member(ctx)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	detail, err := text("内容", m.GetDetail(), 1, 1000)
	if err != nil {
		return nil, err
	}
	if _, ok := supportv1.ReportReason_name[int32(m.GetReason())]; !ok || m.GetReason() == supportv1.ReportReason_REPORT_REASON_UNSPECIFIED {
		return nil, invalid("理由を選んでください")
	}
	p, err := h.product(ctx, m.GetProductId())
	if err != nil {
		return nil, err
	}
	if err := store.New(h.DB).SaveReport(ctx, store.SaveReportParams{
		ID: uuid.NewV7().String(), ShopID: p.GetShopId(), ProductID: p.GetId(), ProductName: p.GetContent().GetName(), Reporter: me, Reason: int32(m.GetReason()), Detail: detail,
	}); err != nil {
		return nil, err
	}
	return connect.NewResponse(&supportv1.ReportProductResponse{}), nil
}

func (h *Handler) ListReports(ctx context.Context, req *connect.Request[supportv1.ListReportsRequest]) (*connect.Response[supportv1.ListReportsResponse], error) {
	if err := authn.RequireStaffRole(ctx, roleSupport, roleReviewer, roleAdmin); err != nil {
		return nil, err
	}
	before, size, err := page(req.Msg, defaultPageSize)
	if err != nil {
		return nil, err
	}
	rows, err := store.New(h.DB).ListReports(ctx, store.ListReportsParams{Resolved: req.Msg.GetResolved(), Before: before, MaxRows: int32(size + 1)})
	if err != nil {
		return nil, err
	}
	res := &supportv1.ListReportsResponse{}
	rows, res.NextPageToken = cut(rows, size, func(r store.Report) string { return r.ID })
	for _, r := range rows {
		res.Reports = append(res.Reports, &supportv1.Report{
			Id: r.ID, ShopId: r.ShopID, ProductId: r.ProductID, ProductName: r.ProductName, Reason: supportv1.ReportReason(r.Reason), Detail: r.Detail,
			ReportedAt: timestamppb.New(r.ReportedAt), Resolved: r.Resolved, Note: r.Note,
		})
	}
	return connect.NewResponse(res), nil
}

func (h *Handler) ResolveReport(ctx context.Context, req *connect.Request[supportv1.ResolveReportRequest]) (*connect.Response[supportv1.ResolveReportResponse], error) {
	if err := authn.RequireStaffRole(ctx, roleSupport, roleReviewer, roleAdmin); err != nil {
		return nil, err
	}
	if err := requireID(req.Msg.GetReportId()); err != nil {
		return nil, err
	}
	note, err := text("対応の記録", req.Msg.GetNote(), 1, 1000)
	if err != nil {
		return nil, err
	}
	if err := postgres.InTx(ctx, h.DB, func(tx pgx.Tx) error {
		r, err := store.New(tx).ResolveReport(ctx, store.ResolveReportParams{ID: req.Msg.GetReportId(), Note: note})
		if err != nil {
			return orNotFound(err)
		}
		return audit.Record(ctx, tx, audit.Entry{ShopID: r.ShopID, Action: "report.resolve", Target: r.ID, Detail: map[string]any{"product_id": r.ProductID, "note": note}})
	}); err != nil {
		return nil, err
	}
	return connect.NewResponse(&supportv1.ResolveReportResponse{}), nil
}

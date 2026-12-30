package support

import (
	"context"
	"errors"
	"time"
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

// 問い合わせの状態。
const (
	open      = "open"
	escalated = "escalated"
	resolved  = "resolved"
)

// 連絡した人。
const (
	buyer = "buyer"
	shop  = "shop"
	staff = "staff"
)

// maxThreadsPerDay は、1人が1日に始められる問い合わせの数。いたずらを防ぐ。
const maxThreadsPerDay = 20

// maxMessagesPerHour は、1人が1時間に送れる連絡の数。連絡のたびに相手へメールが届くので、嫌がらせを防ぐ。
const maxMessagesPerHour = 60

const maxBody = 2000

func (h *Handler) StartThread(ctx context.Context, req *connect.Request[supportv1.StartThreadRequest]) (*connect.Response[supportv1.StartThreadResponse], error) {
	me, err := member(ctx)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	title, err := text("件名", m.GetSubject(), 1, 100)
	if err != nil {
		return nil, err
	}
	body, err := text("本文", m.GetBody(), 1, maxBody)
	if err != nil {
		return nil, err
	}
	key, err := text("idempotency_key", m.GetIdempotencyKey(), 1, 100)
	if err != nil {
		return nil, err
	}
	p := store.InsertThreadParams{ID: uuid.NewV7().String(), Buyer: me, Subject: title, LastMessageID: uuid.NewV7().String(), IdempotencyKey: key}
	switch {
	case m.GetProductId() != "" && m.GetOrderId() == "" && m.GetSellerOrderId() == "":
		product, err := h.product(ctx, m.GetProductId())
		if err != nil {
			return nil, err
		}
		p.ShopID, p.ProductID, p.ProductName = product.GetShopId(), product.GetId(), product.GetContent().GetName()
		if p.ShopName, err = h.Services.ShopName(ctx, p.ShopID); err != nil {
			return nil, onlyNotFound(err)
		}
	case m.GetProductId() == "" && m.GetOrderId() != "":
		o, so, err := h.sellerOrder(ctx, me, m.GetOrderId(), m.GetSellerOrderId())
		if err != nil {
			return nil, err
		}
		p.ShopID, p.ShopName, p.OrderID, p.SellerOrderID, p.OrderNumber = so.GetShopId(), so.GetShopName(), o.GetId(), so.GetId(), o.GetNumber()
	default:
		return nil, invalid("商品か注文の、どちらかを選んでください")
	}

	var t store.Thread
	err = postgres.InTx(ctx, h.DB, func(tx pgx.Tx) error {
		q := store.New(tx)
		if err := q.LockBuyer(ctx, me); err != nil {
			return err
		}
		t, err = q.FindThreadByKey(ctx, store.FindThreadByKeyParams{Buyer: me, IdempotencyKey: key})
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		now := time.Now()
		n, err := q.CountRecentThreads(ctx, store.CountRecentThreadsParams{Buyer: me, CreatedAt: now.Add(-24 * time.Hour)})
		if err != nil {
			return err
		}
		if n >= maxThreadsPerDay {
			return connect.NewError(connect.CodeResourceExhausted, errors.New("1日に送れる問い合わせの数を超えました。明日、もう一度お試しください"))
		}
		p.LastMessageAt = now
		if t, err = q.InsertThread(ctx, p); err != nil {
			return err
		}
		if _, err := q.InsertMessage(ctx, store.InsertMessageParams{ID: p.LastMessageID, ThreadID: p.ID, Sender: buyer, Author: me, Body: body, IdempotencyKey: key, SentAt: now}); err != nil {
			return err
		}
		return h.announce(ctx, tx, t)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&supportv1.StartThreadResponse{Thread: thread(t, buyer)}), nil
}

func (h *Handler) ListThreads(ctx context.Context, req *connect.Request[supportv1.ListThreadsRequest]) (*connect.Response[supportv1.ListThreadsResponse], error) {
	m := req.Msg
	before, size, err := page(m, defaultPageSize)
	if err != nil {
		return nil, err
	}
	status := ""
	for k, v := range statuses {
		if v == m.GetStatus() {
			status = k
		}
	}
	if status == "" && m.GetStatus() != supportv1.ThreadStatus_THREAD_STATUS_UNSPECIFIED {
		return nil, invalid("status が正しくありません")
	}
	q, limit := store.New(h.DB), int32(size+1)
	var rows []store.Thread
	var viewer string
	switch p, _ := authn.FromContext(ctx); p.Kind {
	case authn.KindMember:
		viewer = buyer
		rows, err = q.ListBuyerThreads(ctx, store.ListBuyerThreadsParams{Buyer: p.Subject, Before: before, Status: status, UnreadOnly: m.GetUnreadOnly(), MaxRows: limit})
	case authn.KindStaff:
		viewer = staff
		if err := authn.RequireStaffRole(ctx, roleSupport, roleAdmin); err != nil {
			return nil, err
		}
		rows, err = q.ListStaffThreads(ctx, store.ListStaffThreadsParams{Before: before, Status: status, UnreadOnly: m.GetUnreadOnly(), MaxRows: limit})
	default:
		viewer = shop
		if err := authn.RequireSeller(ctx, m.GetShopId()); err != nil {
			return nil, err
		}
		rows, err = q.ListShopThreads(ctx, store.ListShopThreadsParams{ShopID: m.GetShopId(), Before: before, Status: status, UnreadOnly: m.GetUnreadOnly(), MaxRows: limit})
	}
	if err != nil {
		return nil, err
	}
	res := &supportv1.ListThreadsResponse{}
	rows, res.NextPageToken = cut(rows, size, func(t store.Thread) string { return t.LastMessageID })
	for _, t := range rows {
		res.Threads = append(res.Threads, thread(t, viewer))
	}
	return connect.NewResponse(res), nil
}

func (h *Handler) GetThread(ctx context.Context, req *connect.Request[supportv1.GetThreadRequest]) (*connect.Response[supportv1.GetThreadResponse], error) {
	if err := requireID(req.Msg.GetThreadId()); err != nil {
		return nil, err
	}
	q := store.New(h.DB)
	t, err := q.GetThread(ctx, req.Msg.GetThreadId())
	if err != nil {
		return nil, orNotFound(err)
	}
	viewer, err := viewerOf(ctx, t)
	if err != nil {
		return nil, err
	}
	rows, err := q.ListMessages(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	res := &supportv1.GetThreadResponse{Thread: thread(t, viewer)}
	for _, r := range rows {
		res.Messages = append(res.Messages, &supportv1.Message{Id: r.ID, Sender: parties[r.Sender], Body: r.Body, SentAt: timestamppb.New(r.SentAt)})
	}
	return connect.NewResponse(res), nil
}

func (h *Handler) MarkThreadRead(ctx context.Context, req *connect.Request[supportv1.MarkThreadReadRequest]) (*connect.Response[supportv1.MarkThreadReadResponse], error) {
	if _, err := h.change(ctx, req.Msg.GetThreadId(), func(_ pgx.Tx, t *store.Thread, viewer string) error {
		setUnread(t, viewer, false)
		return nil
	}); err != nil {
		return nil, err
	}
	return connect.NewResponse(&supportv1.MarkThreadReadResponse{}), nil
}

func (h *Handler) SendMessage(ctx context.Context, req *connect.Request[supportv1.SendMessageRequest]) (*connect.Response[supportv1.SendMessageResponse], error) {
	key, err := text("idempotency_key", req.Msg.GetIdempotencyKey(), 1, 100)
	if err != nil {
		return nil, err
	}
	body, err := text("本文", req.Msg.GetBody(), 1, maxBody)
	if err != nil {
		return nil, err
	}
	if _, err := h.change(ctx, req.Msg.GetThreadId(), func(tx pgx.Tx, t *store.Thread, viewer string) error {
		if viewer == staff && t.Status != escalated {
			return connect.NewError(connect.CodeFailedPrecondition, errors.New("相談は終わっています"))
		}
		return h.post(ctx, tx, t, viewer, body, key)
	}); err != nil {
		return nil, err
	}
	return connect.NewResponse(&supportv1.SendMessageResponse{}), nil
}

func (h *Handler) EscalateThread(ctx context.Context, req *connect.Request[supportv1.EscalateThreadRequest]) (*connect.Response[supportv1.EscalateThreadResponse], error) {
	body, err := text("相談したいこと", req.Msg.GetBody(), 1, maxBody)
	if err != nil {
		return nil, err
	}
	t, err := h.change(ctx, req.Msg.GetThreadId(), func(tx pgx.Tx, t *store.Thread, viewer string) error {
		if viewer == staff {
			return connect.NewError(connect.CodePermissionDenied, errors.New("お客さまか店舗だけが相談できます"))
		}
		if t.Status == escalated {
			return connect.NewError(connect.CodeFailedPrecondition, errors.New("すでに運営に相談しています"))
		}
		t.Status = escalated
		return h.postAndRecord(ctx, tx, t, viewer, body, "thread.escalate")
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&supportv1.EscalateThreadResponse{Thread: t}), nil
}

func (h *Handler) ResolveThread(ctx context.Context, req *connect.Request[supportv1.ResolveThreadRequest]) (*connect.Response[supportv1.ResolveThreadResponse], error) {
	body, err := text("運営の判断", req.Msg.GetBody(), 1, maxBody)
	if err != nil {
		return nil, err
	}
	t, err := h.change(ctx, req.Msg.GetThreadId(), func(tx pgx.Tx, t *store.Thread, viewer string) error {
		if viewer != staff {
			return connect.NewError(connect.CodePermissionDenied, errors.New("運営だけが相談を終えられます"))
		}
		if t.Status != escalated {
			return connect.NewError(connect.CodeFailedPrecondition, errors.New("相談は終わっています"))
		}
		t.Status = resolved
		return h.postAndRecord(ctx, tx, t, viewer, body, "thread.resolve")
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&supportv1.ResolveThreadResponse{Thread: t}), nil
}

// change は、呼び出し元が見られる問い合わせを占有して変える。
func (h *Handler) change(ctx context.Context, id string, fn func(tx pgx.Tx, t *store.Thread, viewer string) error) (res *supportv1.Thread, err error) {
	if err := requireID(id); err != nil {
		return nil, err
	}
	err = postgres.InTx(ctx, h.DB, func(tx pgx.Tx) error {
		q := store.New(tx)
		t, err := q.LockThread(ctx, id)
		if err != nil {
			return orNotFound(err)
		}
		viewer, err := viewerOf(ctx, t)
		if err != nil {
			return err
		}
		if err := fn(tx, &t, viewer); err != nil {
			return err
		}
		t, err = q.SaveThread(ctx, store.SaveThreadParams{
			ID: t.ID, Status: t.Status, LastMessageID: t.LastMessageID, LastMessageAt: t.LastMessageAt, LastSender: t.LastSender,
			BuyerUnread: t.BuyerUnread, ShopUnread: t.ShopUnread, StaffUnread: t.StaffUnread,
		})
		res = thread(t, viewer)
		return err
	})
	return res, err
}

func (h *Handler) postAndRecord(ctx context.Context, tx pgx.Tx, t *store.Thread, sender, body, action string) error {
	if err := h.post(ctx, tx, t, sender, body, uuid.NewV7().String()); err != nil {
		return err
	}
	return audit.Record(ctx, tx, audit.Entry{ShopID: t.ShopID, Action: action, Target: t.ID})
}

// post は連絡を加え、相手がまだ読んでいないことにする。同じ鍵の連絡は1回だけ加える。
func (h *Handler) post(ctx context.Context, tx pgx.Tx, t *store.Thread, sender, body, key string) error {
	id, now, q := uuid.NewV7().String(), time.Now(), store.New(tx)
	n, err := q.InsertMessage(ctx, store.InsertMessageParams{ID: id, ThreadID: t.ID, Sender: sender, Author: subject(ctx), Body: body, IdempotencyKey: key, SentAt: now})
	if err != nil || n == 0 {
		return err
	}
	sent, err := q.CountRecentMessages(ctx, store.CountRecentMessagesParams{Author: subject(ctx), SentAt: now.Add(-time.Hour)})
	if err != nil {
		return err
	}
	if sent > maxMessagesPerHour && sender != staff {
		return connect.NewError(connect.CodeResourceExhausted, errors.New("続けて送れる連絡の数を超えました。1時間ほど待ってから、もう一度お試しください"))
	}
	t.LastMessageID, t.LastMessageAt, t.LastSender = id, now, sender
	for _, to := range []string{buyer, shop, staff} {
		if to != sender && (to != staff || t.Status == escalated) {
			setUnread(t, to, true)
		}
	}
	setUnread(t, sender, false)
	return h.announce(ctx, tx, *t)
}

func (h *Handler) announce(ctx context.Context, tx pgx.Tx, t store.Thread) error {
	return h.Outbox.Add(ctx, tx, t.ShopID, t.LastMessageAt, &supportv1.ThreadMessagePosted{
		ThreadId: t.ID, MessageId: t.LastMessageID, Sender: parties[t.LastSender], BuyerSubject: t.Buyer,
	})
}

// viewerOf は、呼び出し元が問い合わせのどの立場かを返す。見られない人には、あることも知らせない。
func viewerOf(ctx context.Context, t store.Thread) (string, error) {
	switch {
	case authn.RequireKind(ctx, authn.KindMember) == nil && subject(ctx) == t.Buyer:
		return buyer, nil
	case authn.RequireSeller(ctx, t.ShopID) == nil:
		return shop, nil
	case authn.RequireStaffRole(ctx, roleSupport, roleAdmin) == nil && t.Status != open:
		return staff, nil
	}
	return "", notFound()
}

func setUnread(t *store.Thread, party string, v bool) {
	switch party {
	case buyer:
		t.BuyerUnread = v
	case shop:
		t.ShopUnread = v
	case staff:
		t.StaffUnread = v
	}
}

var statuses = map[string]supportv1.ThreadStatus{
	open:      supportv1.ThreadStatus_THREAD_STATUS_OPEN,
	escalated: supportv1.ThreadStatus_THREAD_STATUS_ESCALATED,
	resolved:  supportv1.ThreadStatus_THREAD_STATUS_RESOLVED,
}

var parties = map[string]supportv1.Party{
	buyer: supportv1.Party_PARTY_BUYER,
	shop:  supportv1.Party_PARTY_SHOP,
	staff: supportv1.Party_PARTY_STAFF,
}

func thread(t store.Thread, viewer string) *supportv1.Thread {
	return &supportv1.Thread{
		Id: t.ID, ShopId: t.ShopID, ShopName: t.ShopName, ProductId: t.ProductID, ProductName: t.ProductName, OrderId: t.OrderID,
		SellerOrderId: t.SellerOrderID, OrderNumber: t.OrderNumber, Subject: t.Subject, Status: statuses[t.Status],
		LastMessageAt: timestamppb.New(t.LastMessageAt), LastSender: parties[t.LastSender],
		Unread: map[string]bool{buyer: t.BuyerUnread, shop: t.ShopUnread, staff: t.StaffUnread}[viewer],
	}
}

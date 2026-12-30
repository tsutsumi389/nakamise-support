package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"uuid"

	"connectrpc.com/connect"
	catalogv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/catalog/v1"
	orderv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/order/v1"
	supportv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/support/v1"
	"github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/support/v1/supportv1connect"
	"github.com/tsutsumi389/nakamise-service-kit/app"
	"github.com/tsutsumi389/nakamise-service-kit/authn"
	"github.com/tsutsumi389/nakamise-service-kit/testkit"

	"github.com/tsutsumi389/nakamise-support/db"
)

const (
	buyer = supportv1.Party_PARTY_BUYER
	shop  = supportv1.Party_PARTY_SHOP
	staff = supportv1.Party_PARTY_STAFF

	open      = supportv1.ThreadStatus_THREAD_STATUS_OPEN
	escalated = supportv1.ThreadStatus_THREAD_STATUS_ESCALATED
	resolved  = supportv1.ThreadStatus_THREAD_STATUS_RESOLVED

	delivered = orderv1.SellerOrderStatus_SELLER_ORDER_STATUS_DELIVERED
	shipped   = orderv1.SellerOrderStatus_SELLER_ORDER_STATUS_SHIPPED
)

func newID() string { return uuid.NewV7().String() }

var product, order, sent, waiting = newID(), newID(), newID(), newID()

// others は、店舗 a の商品1つと、会員 m1 の注文1つを持つ。
type others struct{}

func (others) Product(_ context.Context, id string) (*catalogv1.PublicProduct, error) {
	if id != product {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("ない"))
	}
	return &catalogv1.PublicProduct{Id: id, ShopId: "a", Content: &catalogv1.ProductContent{Name: "茶碗"}}, nil
}

func (others) ShopName(context.Context, string) (string, error) { return "うつわ堂", nil }

func (others) Order(_ context.Context, id string) (*orderv1.Order, error) {
	if id != order {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("ない"))
	}
	lines := []*orderv1.OrderLine{{ProductId: product, ProductName: "茶碗"}}
	return &orderv1.Order{Id: id, Number: "N-1", BuyerSubject: "m1", SellerOrders: []*orderv1.SellerOrder{
		{Id: sent, ShopId: "a", ShopName: "うつわ堂", Status: delivered, Lines: lines}, {Id: waiting, ShopId: "a", ShopName: "うつわ堂", Status: shipped, Lines: lines},
	}}, nil
}

type api = supportv1connect.SupportServiceClient

type env struct {
	*testing.T
	app                                    *app.App
	url                                    string
	me, other, shop, rival, staff, limited api
}

func start(t *testing.T) *env {
	e := &env{T: t}
	e.app, e.url = testkit.Serve(t, db.Migrations(), func(a *app.App) error { return setup(a, others{}) })
	e.me = e.as(authn.Principal{Subject: "m1", Kind: authn.KindMember})
	e.other = e.as(authn.Principal{Subject: "m2", Kind: authn.KindMember})
	e.shop = e.as(authn.Principal{Subject: "s1", Kind: authn.KindSeller, ShopIDs: []string{"a"}})
	e.rival = e.as(authn.Principal{Subject: "s2", Kind: authn.KindSeller, ShopIDs: []string{"b"}})
	e.staff = e.as(authn.Principal{Subject: "o1", Kind: authn.KindStaff, Roles: []string{"support"}})
	e.limited = e.as(authn.Principal{Subject: "o2", Kind: authn.KindStaff, Roles: []string{"accountant"}})
	return e
}

func (e *env) as(p authn.Principal) api {
	return supportv1connect.NewSupportServiceClient(http.DefaultClient, e.url, testkit.As(p))
}

func (e *env) events(kind string) (n int) {
	e.Helper()
	if err := e.app.DB.QueryRow(e.Context(), `SELECT count(*) FROM kit.outbox WHERE subject LIKE '%' || $1`, kind).Scan(&n); err != nil {
		e.Fatal(err)
	}
	return n
}

func wantCode(t *testing.T, what string, err error, want connect.Code) {
	t.Helper()
	if err == nil || connect.CodeOf(err) != want {
		t.Fatalf("%s: got %v, want %v", what, err, want)
	}
}

func (e *env) ask(c api, key string) (*supportv1.Thread, error) {
	r, err := c.StartThread(e.Context(), connect.NewRequest(&supportv1.StartThreadRequest{ProductId: product, Subject: "大きさ", Body: "直径は？", IdempotencyKey: key}))
	if err != nil {
		return nil, err
	}
	return r.Msg.GetThread(), nil
}

func (e *env) send(c api, id, key string) error {
	_, err := c.SendMessage(e.Context(), connect.NewRequest(&supportv1.SendMessageRequest{ThreadId: id, Body: "返事です", IdempotencyKey: key}))
	return err
}

func (e *env) escalate(c api, id string) error {
	_, err := c.EscalateThread(e.Context(), connect.NewRequest(&supportv1.EscalateThreadRequest{ThreadId: id, Body: "困っています"}))
	return err
}

func (e *env) resolve(c api, id string) error {
	_, err := c.ResolveThread(e.Context(), connect.NewRequest(&supportv1.ResolveThreadRequest{ThreadId: id, Body: "返金してください"}))
	return err
}

func (e *env) read(c api, id string) {
	e.Helper()
	if _, err := c.MarkThreadRead(e.Context(), connect.NewRequest(&supportv1.MarkThreadReadRequest{ThreadId: id})); err != nil {
		e.Fatal(err)
	}
}

// want は、その人から見た問い合わせの状態、未読、連絡の並びを確かめる。
func (e *env) want(c api, id string, status supportv1.ThreadStatus, unread bool, senders ...supportv1.Party) {
	e.Helper()
	r, err := c.GetThread(e.Context(), connect.NewRequest(&supportv1.GetThreadRequest{ThreadId: id}))
	if err != nil {
		e.Fatal(err)
	}
	got := r.Msg
	if got.GetThread().GetStatus() != status || got.GetThread().GetUnread() != unread || len(got.GetMessages()) != len(senders) {
		e.Fatalf("got %v", got)
	}
	for i, s := range senders {
		if got.GetMessages()[i].GetSender() != s {
			e.Fatalf("got %v", got)
		}
	}
}

func (e *env) list(c api, m *supportv1.ListThreadsRequest) int {
	e.Helper()
	r, err := c.ListThreads(e.Context(), connect.NewRequest(m))
	if err != nil {
		e.Fatal(err)
	}
	return len(r.Msg.GetThreads())
}

// お客さまと店舗がやり取りし、まとまらなければ運営が間に入る。
func TestThread(t *testing.T) {
	e := start(t)
	th, err := e.ask(e.me, "k")
	if err != nil || th.GetShopId() != "a" || th.GetShopName() != "うつわ堂" || th.GetProductName() != "茶碗" {
		t.Fatalf("got %v %v", th, err)
	}
	id := th.GetId()
	if again, err := e.ask(e.me, "k"); err != nil || again.GetId() != id || e.events("ThreadMessagePosted") != 1 {
		t.Fatalf("got %v %v", again, err)
	}
	e.want(e.me, id, open, false, buyer)
	e.want(e.shop, id, open, true, buyer)
	for range 2 {
		if err := e.send(e.shop, id, "1"); err != nil {
			t.Fatal(err)
		}
	}
	e.want(e.shop, id, open, false, buyer, shop)
	e.want(e.me, id, open, true, buyer, shop)
	e.read(e.me, id)
	e.want(e.me, id, open, false, buyer, shop)

	for name, c := range map[string]api{"他の会員": e.other, "他の店舗": e.rival, "相談されていない運営": e.staff} {
		_, err := c.GetThread(t.Context(), connect.NewRequest(&supportv1.GetThreadRequest{ThreadId: id}))
		wantCode(t, name+"が見る", err, connect.CodeNotFound)
		wantCode(t, name+"が送る", e.send(c, id, "x"), connect.CodeNotFound)
		wantCode(t, name+"が相談する", e.escalate(c, id), connect.CodeNotFound)
	}
	if e.list(e.staff, &supportv1.ListThreadsRequest{}) != 0 {
		t.Fatal("相談されていない問い合わせが、運営に見えます")
	}

	if err := e.escalate(e.me, id); err != nil {
		t.Fatal(err)
	}
	wantCode(t, "2回目の相談", e.escalate(e.shop, id), connect.CodeFailedPrecondition)
	e.want(e.staff, id, escalated, true, buyer, shop, buyer)
	wantCode(t, "役割のない運営", e.send(e.limited, id, "x"), connect.CodeNotFound)
	if err := e.send(e.staff, id, "1"); err != nil {
		t.Fatal(err)
	}
	e.want(e.shop, id, escalated, true, buyer, shop, buyer, staff)
	wantCode(t, "店舗が相談を終える", e.resolve(e.shop, id), connect.CodePermissionDenied)
	if err := e.resolve(e.staff, id); err != nil {
		t.Fatal(err)
	}
	wantCode(t, "終えた相談への連絡", e.send(e.staff, id, "2"), connect.CodeFailedPrecondition)
	if err := e.send(e.me, id, "2"); err != nil {
		t.Fatal(err)
	}
	e.want(e.staff, id, resolved, false, buyer, shop, buyer, staff, staff, buyer)
	if err := e.escalate(e.shop, id); err != nil {
		t.Fatal(err)
	}
	e.want(e.staff, id, escalated, true, buyer, shop, buyer, staff, staff, buyer, shop)
	if n := e.events("ThreadMessagePosted"); n != 7 {
		t.Fatalf("知らせが %d 件です", n)
	}

	if e.list(e.staff, &supportv1.ListThreadsRequest{Status: escalated, UnreadOnly: true}) != 1 || e.list(e.staff, &supportv1.ListThreadsRequest{Status: resolved}) != 0 ||
		e.list(e.shop, &supportv1.ListThreadsRequest{ShopId: "a"}) != 1 || e.list(e.shop, &supportv1.ListThreadsRequest{ShopId: "a", UnreadOnly: true}) != 0 ||
		e.list(e.me, &supportv1.ListThreadsRequest{UnreadOnly: true}) != 1 || e.list(e.other, &supportv1.ListThreadsRequest{}) != 0 {
		t.Fatal("一覧が正しくありません")
	}
	_, err = e.rival.ListThreads(t.Context(), connect.NewRequest(&supportv1.ListThreadsRequest{ShopId: "a"}))
	wantCode(t, "他の店舗の一覧", err, connect.CodePermissionDenied)
	_, err = e.limited.ListThreads(t.Context(), connect.NewRequest(&supportv1.ListThreadsRequest{}))
	wantCode(t, "役割のない運営の一覧", err, connect.CodePermissionDenied)
}

// 連絡のたびに相手へメールが届くので、送り続けられないようにする。
func TestMessageLimit(t *testing.T) {
	e := start(t)
	th, err := e.ask(e.me, "k")
	if err != nil {
		t.Fatal(err)
	}
	for i := range 59 { // 始めたときの1件と合わせて60件
		if err := e.send(e.me, th.GetId(), fmt.Sprint(i)); err != nil {
			t.Fatal(i, err)
		}
	}
	wantCode(t, "61件目", e.send(e.me, th.GetId(), "last"), connect.CodeResourceExhausted)
	if n := e.events("ThreadMessagePosted"); n != 60 {
		t.Fatalf("知らせが %d 件です", n)
	}
	if err := e.send(e.me, th.GetId(), "0"); err != nil {
		t.Fatalf("送り直しが断られました: %v", err)
	}
	if err := e.send(e.shop, th.GetId(), "1"); err != nil {
		t.Fatalf("相手も送れません: %v", err)
	}
}

func TestStartThread(t *testing.T) {
	e := start(t)
	start := func(c api, change func(*supportv1.StartThreadRequest)) error {
		m := &supportv1.StartThreadRequest{OrderId: order, SellerOrderId: sent, Subject: "件名", Body: "本文", IdempotencyKey: newID()}
		change(m)
		_, err := c.StartThread(t.Context(), connect.NewRequest(m))
		return err
	}
	ok := func(*supportv1.StartThreadRequest) {}
	if err := start(e.me, ok); err != nil {
		t.Fatal(err)
	}
	wantCode(t, "他の人の注文", start(e.other, ok), connect.CodeNotFound)
	wantCode(t, "店舗から", start(e.shop, ok), connect.CodePermissionDenied)
	for name, tc := range map[string]struct {
		change func(*supportv1.StartThreadRequest)
		want   connect.Code
	}{
		"ない注文":     {func(m *supportv1.StartThreadRequest) { m.OrderId = newID() }, connect.CodeNotFound},
		"ない店舗別注文":  {func(m *supportv1.StartThreadRequest) { m.SellerOrderId = newID() }, connect.CodeNotFound},
		"ない商品":     {func(m *supportv1.StartThreadRequest) { m.OrderId, m.SellerOrderId, m.ProductId = "", "", newID() }, connect.CodeNotFound},
		"商品と注文の両方": {func(m *supportv1.StartThreadRequest) { m.ProductId = product }, connect.CodeInvalidArgument},
		"空の件名":     {func(m *supportv1.StartThreadRequest) { m.Subject = " " }, connect.CodeInvalidArgument},
		"長い本文":     {func(m *supportv1.StartThreadRequest) { m.Body = strings.Repeat("あ", 2001) }, connect.CodeInvalidArgument},
	} {
		wantCode(t, name, start(e.me, tc.change), tc.want)
	}
	for range 19 {
		if err := start(e.me, ok); err != nil {
			t.Fatal(err)
		}
	}
	wantCode(t, "1日の上限", start(e.me, ok), connect.CodeResourceExhausted)

	seen, token := map[string]bool{}, ""
	for {
		r, err := e.me.ListThreads(t.Context(), connect.NewRequest(&supportv1.ListThreadsRequest{PageSize: 7, PageToken: token}))
		if err != nil {
			t.Fatal(err)
		}
		for _, th := range r.Msg.GetThreads() {
			seen[th.GetId()] = true
		}
		if token = r.Msg.GetNextPageToken(); token == "" {
			break
		}
	}
	if len(seen) != 20 {
		t.Fatalf("%d 件しか見られません", len(seen))
	}
}

func TestReviews(t *testing.T) {
	e := start(t)
	ctx := t.Context()
	post := func(c api, sellerOrder, productID string, rating int32) (*supportv1.Review, error) {
		r, err := c.PostReview(ctx, connect.NewRequest(&supportv1.PostReviewRequest{OrderId: order, SellerOrderId: sellerOrder, ProductId: productID, Rating: rating, Body: "よい"}))
		if err != nil {
			return nil, err
		}
		return r.Msg.GetReview(), nil
	}
	_, err := post(e.me, waiting, product, 5)
	wantCode(t, "届く前", err, connect.CodeFailedPrecondition)
	_, err = post(e.other, sent, product, 5)
	wantCode(t, "買っていない人", err, connect.CodeNotFound)
	_, err = post(e.me, sent, newID(), 5)
	wantCode(t, "買っていない商品", err, connect.CodeNotFound)
	_, err = post(e.me, sent, product, 6)
	wantCode(t, "評価の範囲", err, connect.CodeInvalidArgument)
	r, err := post(e.me, sent, product, 4)
	if err != nil {
		t.Fatal(err)
	}
	_, err = post(e.me, sent, product, 1)
	wantCode(t, "2回目", err, connect.CodeAlreadyExists)

	list := func() *supportv1.ListReviewsResponse {
		t.Helper()
		l, err := e.other.ListReviews(ctx, connect.NewRequest(&supportv1.ListReviewsRequest{ProductId: product}))
		if err != nil {
			t.Fatal(err)
		}
		return l.Msg
	}
	if l := list(); l.GetCount() != 1 || l.GetRatingX10() != 40 || len(l.GetReviews()) != 1 || e.events("ProductRatingChanged") != 1 {
		t.Fatalf("got %v", l)
	}

	reply := func(c api, shop string) error {
		_, err := c.ReplyReview(ctx, connect.NewRequest(&supportv1.ReplyReviewRequest{ShopId: shop, ReviewId: r.GetId(), Reply: "ありがとうございます"}))
		return err
	}
	wantCode(t, "他の店舗の返事", reply(e.rival, "a"), connect.CodePermissionDenied)
	wantCode(t, "店舗を偽った返事", reply(e.rival, "b"), connect.CodeNotFound)
	if err := reply(e.shop, "a"); err != nil || list().GetReviews()[0].GetReply() == "" {
		t.Fatalf("返事が出ません: %v", err)
	}

	hide := func(c api) error {
		_, err := c.HideReview(ctx, connect.NewRequest(&supportv1.HideReviewRequest{ReviewId: r.GetId(), Reason: "個人情報"}))
		return err
	}
	wantCode(t, "店舗が隠す", hide(e.shop), connect.CodePermissionDenied)
	wantCode(t, "役割のない運営が隠す", hide(e.limited), connect.CodePermissionDenied)
	if err := hide(e.staff); err != nil {
		t.Fatal(err)
	}
	wantCode(t, "2回隠す", hide(e.staff), connect.CodeNotFound)
	if l := list(); l.GetCount() != 0 || l.GetRatingX10() != 0 || len(l.GetReviews()) != 0 || e.events("ProductRatingChanged") != 2 {
		t.Fatalf("got %v", l)
	}

	mine, err := e.me.ListMyReviews(ctx, connect.NewRequest(&supportv1.ListMyReviewsRequest{SellerOrderIds: []string{sent, waiting}}))
	if err != nil || len(mine.Msg.GetReviews()) != 1 || mine.Msg.GetReviews()[0].GetSellerOrderId() != sent || !mine.Msg.GetReviews()[0].GetReview().GetHidden() {
		t.Fatalf("got %v %v", mine, err)
	}
	for name, tc := range map[string]struct {
		c    api
		shop string
		want int
	}{"店舗": {e.shop, "a", 1}, "運営": {e.staff, "", 1}, "別の店舗": {e.rival, "b", 0}} {
		l, err := tc.c.ListShopReviews(ctx, connect.NewRequest(&supportv1.ListShopReviewsRequest{ShopId: tc.shop}))
		if err != nil || len(l.Msg.GetReviews()) != tc.want {
			t.Fatalf("%s: got %v %v", name, l, err)
		}
	}
	_, err = e.shop.ListShopReviews(ctx, connect.NewRequest(&supportv1.ListShopReviewsRequest{}))
	wantCode(t, "店舗がすべてのレビューを見る", err, connect.CodeInvalidArgument)
}

func TestReports(t *testing.T) {
	e := start(t)
	ctx := t.Context()
	report := func(c api, reason supportv1.ReportReason) error {
		_, err := c.ReportProduct(ctx, connect.NewRequest(&supportv1.ReportProductRequest{ProductId: product, Reason: reason, Detail: "偽物です"}))
		return err
	}
	const fake = supportv1.ReportReason_REPORT_REASON_COUNTERFEIT
	for _, c := range []api{e.me, e.me, e.other} {
		if err := report(c, fake); err != nil {
			t.Fatal(err)
		}
	}
	wantCode(t, "理由なし", report(e.me, 0), connect.CodeInvalidArgument)
	wantCode(t, "店舗から", report(e.shop, fake), connect.CodePermissionDenied)
	list := func(resolved bool) []*supportv1.Report {
		t.Helper()
		r, err := e.staff.ListReports(ctx, connect.NewRequest(&supportv1.ListReportsRequest{Resolved: resolved}))
		if err != nil {
			t.Fatal(err)
		}
		return r.Msg.GetReports()
	}
	if len(list(false)) != 2 {
		t.Fatalf("got %v", list(false))
	}
	_, err := e.shop.ListReports(ctx, connect.NewRequest(&supportv1.ListReportsRequest{}))
	wantCode(t, "店舗が通報を見る", err, connect.CodePermissionDenied)
	resolve := func(c api, id string) error {
		_, err := c.ResolveReport(ctx, connect.NewRequest(&supportv1.ResolveReportRequest{ReportId: id, Note: "販売を止めた"}))
		return err
	}
	id := list(false)[0].GetId()
	wantCode(t, "役割のない運営の対応", resolve(e.limited, id), connect.CodePermissionDenied)
	if err := resolve(e.staff, id); err != nil {
		t.Fatal(err)
	}
	wantCode(t, "2回目の対応", resolve(e.staff, id), connect.CodeNotFound)
	if done := list(true); len(list(false)) != 1 || len(done) != 1 || done[0].GetNote() != "販売を止めた" {
		t.Fatalf("got %v", done)
	}
}

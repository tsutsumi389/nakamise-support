// server は support を起動する。
package main

import (
	"net/http"

	"connectrpc.com/connect"
	"github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/support/v1/supportv1connect"
	"github.com/tsutsumi389/nakamise-service-kit/app"
	"github.com/tsutsumi389/nakamise-service-kit/client"
	"github.com/tsutsumi389/nakamise-service-kit/config"
	"github.com/tsutsumi389/nakamise-service-kit/event"

	"github.com/tsutsumi389/nakamise-support/db"
	"github.com/tsutsumi389/nakamise-support/internal/services"
	"github.com/tsutsumi389/nakamise-support/internal/support"
)

func main() {
	app.Main("support", db.Migrations(), func(a *app.App) error {
		api, err := config.Require("API_URL")
		if err != nil {
			return err
		}
		tokens, err := config.Require("SERVICE_TOKEN_URL")
		if err != nil {
			return err
		}
		opts, err := client.Options(tokens)
		if err != nil {
			return err
		}
		return setup(a, services.New(client.NewHTTPClient(), api, opts))
	})
}

// setup はAPIを組み立てる。
func setup(a *app.App, others support.Services) error {
	h := &support.Handler{DB: a.DB, Outbox: event.NewOutbox(a.Name), Services: others}
	a.Server.Handle(func(opts ...connect.HandlerOption) (string, http.Handler) {
		return supportv1connect.NewSupportServiceHandler(h, opts...)
	})
	return nil
}

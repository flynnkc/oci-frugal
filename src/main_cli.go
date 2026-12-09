//go:build !oci_function

package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/flynnkc/oci-frugal/src/pkg/configuration"
	"github.com/flynnkc/oci-frugal/src/pkg/controller"
	"github.com/flynnkc/oci-frugal/src/pkg/id"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	deps := dependencies{
		regions: subscribedRegions,
		controller: func(opts controller.ControllerOpts) (controller.Controller, error) {
			return controller.NewTagController(opts)
		},
	}
	code := command(ctx, os.Args[1:], os.LookupEnv, os.Stdout, os.Stderr, deps)
	stop()
	os.Exit(code)
}

func subscribedRegions(ctx context.Context, cfg *configuration.Configuration) ([]string, error) {
	client, err := id.NewIdentityClient(cfg.Provider())
	if err != nil {
		return nil, err
	}
	return client.GetRegions(ctx)
}

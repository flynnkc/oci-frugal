//go:build !oci_function

package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/flynnkc/oci-frugal/src/pkg/controller"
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

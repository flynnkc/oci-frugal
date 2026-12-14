package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/flynnkc/oci-frugal/src/pkg/configuration"
	"github.com/flynnkc/oci-frugal/src/pkg/controller"
	"github.com/fnproject/fdk-go"
	"github.com/oracle/oci-go-sdk/v65/common"
)

const (
	functionWorkLimit = 275 * time.Second
	functionReplyTime = 5 * time.Second
	functionRate      = "5"
	functionBurst     = "10"
)

var regionName = regexp.MustCompile(`^[a-z]+(-[a-z0-9]+)+-[0-9]+$`)

func serveFunction(ctx context.Context) {
	fdk.HandleContext(ctx, fdk.HandlerFunc(functionHandler))
}

func functionHandler(ctx context.Context, _ io.Reader, out io.Writer) {
	deps := dependencies{
		regions: subscribedRegions,
		controller: func(opts controller.ControllerOpts) (controller.Controller, error) {
			return controller.NewTagController(opts)
		},
	}
	status, body := invokeFunction(ctx, os.LookupEnv, os.Stderr, deps)
	fdk.SetHeader(out, "Content-Type", "application/json")
	fdk.WriteStatus(out, status)
	if err := json.NewEncoder(out).Encode(body); err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
}

func invokeFunction(
	ctx context.Context,
	env func(string) (string, bool),
	log io.Writer,
	deps dependencies,
) (int, any) {
	deadline := time.Now().Add(functionWorkLimit)
	if platform, ok := ctx.Deadline(); ok {
		if latest := platform.Add(-functionReplyTime); latest.Before(deadline) {
			deadline = latest
		}
	}
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return http.StatusInternalServerError, errorResponse{ExitCode: 1, Error: err.Error()}
	}

	opts, err := parseOptions(nil, env, log)
	if err != nil {
		return http.StatusInternalServerError, errorResponse{ExitCode: 2, Error: err.Error()}
	}
	deps.scope, err = functionRegions(env)
	if err != nil {
		return http.StatusInternalServerError, errorResponse{ExitCode: 2, Error: err.Error()}
	}
	deps.function = true
	if _, ok := env("FRUGAL_DRY_RUN"); !ok {
		opts.DryRun = true
	}
	if opts.Timezone == nil {
		opts.Timezone = common.String("UTC")
	}
	if opts.Rate == nil {
		opts.Rate = common.String(functionRate)
	}
	if opts.Burst == nil {
		opts.Burst = common.String(functionBurst)
	}
	principal := configuration.RESOURCEPRINCIPAL
	opts.Principal = &principal
	opts.LogWriter = log
	cfg, err := configuration.NewConfiguration(opts)
	if err != nil {
		return http.StatusInternalServerError, errorResponse{ExitCode: 2, Error: err.Error()}
	}
	result, err := run(ctx, cfg, deps)
	if err != nil {
		return http.StatusInternalServerError, result
	}
	return http.StatusOK, result
}

func functionRegions(env func(string) (string, bool)) ([]string, error) {
	regions, ok := env("FRUGAL_REGIONS")
	if !ok {
		regions, ok = env("FRUGAL_REGION")
	}
	if !ok {
		return nil, nil
	}
	scope := strings.Split(regions, ",")
	seen := make(map[string]bool, len(scope))
	for i, name := range scope {
		name = strings.TrimSpace(name)
		if !regionName.MatchString(name) || seen[name] {
			return nil, fmt.Errorf("function requires distinct full OCI region names, got %q", name)
		}
		seen[name] = true
		scope[i] = name
	}
	return scope, nil
}

func checkExecutionBudget(results []controller.Result, rate float64, remaining time.Duration) error {
	for _, region := range results {
		attempts := 0
		for _, resource := range region.Resources {
			for _, op := range resource.Operations {
				switch op.Status {
				case "planned":
					attempts += 2 // Lifecycle read and power request.
				case "noop":
					attempts++ // Recheck even if planning observed the desired state.
				}
			}
		}
		// Planning has already used the limiter. Assume no burst tokens remain
		// and leave time for the last request to return.
		if attempts > 0 && float64(attempts)/rate > (remaining-functionReplyTime).Seconds() {
			return fmt.Errorf("%s: estimated %d execution attempts at %.2f/s exceed remaining time %s",
				region.Region, attempts, rate, remaining.Round(time.Millisecond))
		}
	}
	return nil
}

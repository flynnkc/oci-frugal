package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/flynnkc/oci-frugal/src/pkg/configuration"
	"github.com/flynnkc/oci-frugal/src/pkg/controller"
	"github.com/flynnkc/oci-frugal/src/pkg/controller/handler"
	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeController struct {
	region      string
	searchItems int
	// Regions run concurrently, so counters must be safe to read from callbacks.
	plans, executes, closes atomic.Int32
	planErr, executeErr     error
	check                   func()
	resources               []controller.ResourceResult
}

func (c *fakeController) Plan(context.Context) (controller.Result, error) {
	c.plans.Add(1)
	r := controller.Result{Region: c.region, DryRun: true, Resources: c.resources, SearchItems: c.searchItems}
	if c.planErr != nil {
		r.Error = c.planErr.Error()
	}
	return r, c.planErr
}

func TestFunctionBudgetBlocksEveryRegionBeforeWrites(t *testing.T) {
	timeout := 10 * time.Second
	cfg, err := configuration.NewConfiguration(configuration.ConfigurationOpts{
		Timeout: &timeout,
	})
	require.NoError(t, err)
	first := &fakeController{region: "us-ashburn-1"}
	second := &fakeController{
		region: "us-phoenix-1",
		resources: []controller.ResourceResult{{
			Status: "planned",
			Operations: []handler.Operation{
				{Status: "planned"}, {Status: "planned"}, {Status: "planned"},
				{Status: "planned"}, {Status: "planned"}, {Status: "noop"},
			},
		}},
	}
	deps := dependencies{
		function: true,
		scope:    []string{first.region, second.region},
		controller: func(opts controller.ControllerOpts) (controller.Controller, error) {
			assert.True(t, opts.TaggedOnly)
			if *opts.Region == first.region {
				return first, nil
			}
			return second, nil
		},
	}
	result, err := run(context.Background(), cfg, deps)
	require.ErrorContains(t, err, "us-phoenix-1: estimated 11 execution attempts")
	assert.Equal(t, "blocked", result.Phase)
	for _, c := range []*fakeController{first, second} {
		assert.EqualValues(t, 1, c.plans.Load())
		assert.Zero(t, c.executes.Load())
		assert.EqualValues(t, 1, c.closes.Load())
	}
}
func (c *fakeController) Execute(
	_ context.Context,
	r controller.Result,
) (controller.Result, error) {
	if c.check != nil {
		c.check()
	}
	c.executes.Add(1)
	r.DryRun = false
	return r, c.executeErr
}
func (c *fakeController) Close()  { c.closes.Add(1) }
func noEnv(string) (string, bool) { return "", false }
func TestRunPhasesAndCleanup(t *testing.T) {
	for _, scenario := range []string{
		"dry_run",
		"execute",
		"plan_failure",
		"execute_failure",
		"construction_failure",
	} {
		t.Run(scenario, func(t *testing.T) {
			cfg, err := configuration.NewConfiguration(configuration.ConfigurationOpts{
				Timezone: common.String("Pacific/Auckland"),
				DryRun:   scenario == "dry_run",
				Shutdown: common.String("hard"),
			})
			require.NoError(t, err)
			first := &fakeController{region: "one"}
			second := &fakeController{region: "two"}
			if scenario == "plan_failure" {
				second.planErr = errors.New("invalid schedule")
			}
			if scenario == "execute_failure" {
				second.executeErr = errors.New("OCI denied")
			}
			first.check = func() {
				// This callback runs in a worker; require would call FailNow on that goroutine.
				assert.Equal(
					t,
					int32(1),
					second.plans.Load(),
					"execution began before all regions planned",
				)
			}
			deps := dependencies{regions: func(
				context.Context,
				*configuration.Configuration,
			) ([]string, error) {
				return []string{"one", "two"}, nil
			}, controller: func(opts controller.ControllerOpts) (controller.Controller, error) {
				assert.Equal(t, "hard", opts.Shutdown)
				if *opts.Region == "one" {
					return first, nil
				}
				if scenario == "construction_failure" {
					return nil, errors.New("invalid provider")
				}
				return second, nil
			}}
			r, err := run(
				context.Background(),
				cfg,
				deps,
			)
			assert.Equal(t, cfg.DryRun(), r.DryRun)
			assert.Equal(t, cfg.Shutdown(), r.Shutdown)
			failed := strings.HasSuffix(scenario, "failure")
			if failed {
				assert.Error(t, err)
				assert.NotEmpty(t, r.Error)
			} else {
				assert.NoError(t, err)
				assert.Empty(t, r.Error)
			}
			assert.Equal(t, int32(1), first.closes.Load(), "first controller leaked")
			if scenario != "construction_failure" {
				assert.Equal(t, int32(1), second.closes.Load(), "second controller leaked")
			}
			expected := int32(1)
			// A failure during planning must block writes in the healthy region too.
			if scenario == "dry_run" ||
				scenario == "plan_failure" ||
				scenario == "construction_failure" {
				expected = 0
			}
			assert.Equal(t, expected, first.executes.Load(), "first controller execution count")
			assert.Equal(
				t,
				expected,
				second.executes.Load(),
				"second controller execution count",
			)
		})
	}
}
func TestCommandExitCodesAndJSON(t *testing.T) {
	for _, tt := range []struct {
		args []string
		code int
	}{
		{[]string{"-help"}, 0},
		{[]string{"-action", "up"}, 2},
		{[]string{"-shutdown", "invalid"}, 2},
		{[]string{"-timeout", "0"}, 2},
		{[]string{"-timeout", "-1s"}, 2},
		{[]string{"-timeout", "invalid"}, 2},
		{[]string{"-shutdown="}, 2},
		{[]string{"-config-file", ""}, 2},
		{[]string{"-dry-run", "-region", "test"}, 1},
	} {
		var out, errOut bytes.Buffer
		deps := dependencies{controller: func(
			controller.ControllerOpts,
		) (controller.Controller, error) {
			return nil, errors.New("mock provider error")
		}}
		code := command(context.Background(), tt.args, noEnv, &out, &errOut, deps)
		assert.Equal(t, tt.code, code, "args: %v; output: %s", tt.args, out.String())
		if tt.code != 0 {
			var result map[string]any
			require.NoError(
				t,
				json.Unmarshal(out.Bytes(), &result),
				"output not JSON: %s",
				out.String(),
			)
			assert.Equal(t, float64(tt.code), result["exit_code"])
		}
	}
}

func TestRunAppliesConfiguredTimeout(t *testing.T) {
	timeout := 10 * time.Millisecond
	cfg, err := configuration.NewConfiguration(configuration.ConfigurationOpts{
		Timeout: &timeout,
	})
	require.NoError(t, err)
	// Bound the test itself, but require run to apply the shorter configured limit.
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	deps := dependencies{
		regions: func(
			ctx context.Context,
			_ *configuration.Configuration,
		) ([]string, error) {
			deadline, ok := ctx.Deadline()
			assert.True(t, ok)
			assert.LessOrEqual(t, time.Until(deadline), timeout)
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}
	_, err = run(ctx, cfg, deps)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestFlagPrecedence(t *testing.T) {
	env := func(k string) (string, bool) {
		m := map[string]string{
			"FRUGAL_ACTION_TYPE": "off",
			"FRUGAL_DRY_RUN":     "true",
			"FRUGAL_TIMEOUT":     "2m",
			"FRUGAL_SHUTDOWN":    "hard",
		}
		v, ok := m[k]
		return v, ok
	}
	opts, err := parseOptions([]string{"-action", "on", "-dry-run=false"}, env, &bytes.Buffer{})
	require.NoError(t, err)
	require.NotNil(t, opts.Action)
	assert.Equal(t, "on", *opts.Action)
	assert.False(t, opts.DryRun)
	require.NotNil(t, opts.Shutdown)
	assert.Equal(t, "hard", *opts.Shutdown)
	require.NotNil(t, opts.Timeout)
	assert.Equal(t, 2*time.Minute, *opts.Timeout)
}

func TestOptionalStringFlagsPreserveUnsetAndEmptyValues(t *testing.T) {
	opts, err := parseOptions(nil, noEnv, &bytes.Buffer{})
	require.NoError(t, err)
	assert.Nil(t, opts.ConfigProfile, "unset values must retain configuration defaults")
	assert.Nil(t, opts.Shutdown)
	assert.Nil(t, opts.Timeout)

	env := func(key string) (string, bool) {
		if key == "FRUGAL_PROFILE" {
			return "DEFAULT", true
		}
		if key == "FRUGAL_TAG_NAMESPACE" {
			return "", true
		}
		return "", false
	}
	// An explicit empty flag overrides the environment; an empty environment value
	// also stays explicit so configuration validation can distinguish it from unset.
	opts, err = parseOptions([]string{"-profile="}, env, &bytes.Buffer{})
	require.NoError(t, err)
	require.NotNil(t, opts.ConfigProfile)
	assert.Empty(t, *opts.ConfigProfile)
	require.NotNil(t, opts.TagNamespace)
	assert.Empty(t, *opts.TagNamespace)
	assert.Nil(t, opts.Timezone)
}

func TestCommandProgressDiagnostics(t *testing.T) {
	for _, level := range []string{"debug", "info", "warn"} {
		t.Run(level, func(t *testing.T) {
			var out, diagnostics bytes.Buffer
			deps := dependencies{controller: func(opts controller.ControllerOpts) (controller.Controller, error) {
				opts.LogFunc().Debug("mock discovery progress")
				return &fakeController{region: "test", searchItems: 4, resources: []controller.ResourceResult{
					{Status: "skipped"},
					{Status: "planned", Operations: []handler.Operation{{Status: "noop"}, {Status: "planned"}}},
				}}, nil
			}}
			code := command(context.Background(), []string{"-dry-run", "-region", "test", "-v", level}, noEnv, &out, &diagnostics, deps)
			require.Equal(t, 0, code)
			var result report
			require.NoError(t, json.Unmarshal(out.Bytes(), &result))
			assert.Equal(t, "dry_run", result.Phase)
			assert.Zero(t, result.ExitCode)
			assert.Equal(t, runSummary{
				Regions: 1, SearchItems: 4,
				Resources:  outcomeCounts{Total: 2, Skipped: 1, Planned: 1},
				Operations: outcomeCounts{Total: 2, Planned: 1, Noop: 1},
			}, result.Summary)
			logs := diagnostics.String()
			if level == "warn" {
				assert.Empty(t, logs)
				return
			}
			assert.Contains(t, logs, "Run started")
			assert.Contains(t, logs, "Region planning started")
			assert.Contains(t, logs, "Region planning finished")
			assert.Contains(t, logs, "Run finished")
			assert.Contains(t, logs, "exit_code=0")
			assert.Contains(t, logs, "search_items=4")
			assert.Equal(t, level == "debug", strings.Contains(logs, "mock discovery progress"))
		})
	}
}

func TestSummaryKeepsPartialOperationOutcomes(t *testing.T) {
	result := summarize([]controller.Result{
		{SearchItems: 3, Error: "partial failure", Resources: []controller.ResourceResult{{
			Status: "failed",
			Operations: []handler.Operation{
				{Status: "submitted"}, {Status: "failed", Submission: "uncertain"},
			},
		}}},
		{SearchItems: 2},
	})
	assert.Equal(t, runSummary{
		Regions: 2, FailedRegions: 1, SearchItems: 5, UncertainSubmissions: 1,
		Resources:  outcomeCounts{Total: 1, Failed: 1},
		Operations: outcomeCounts{Total: 2, Submitted: 1, Failed: 1},
	}, result)
}

type progressWriter struct{ messages chan string }

func (w progressWriter) Write(p []byte) (int, error) {
	select {
	case w.messages <- string(p):
	default:
	}
	return len(p), nil
}

func TestProgressHeartbeatAndShutdown(t *testing.T) {
	messages := make(chan string, 16)
	log := slog.New(slog.NewTextHandler(progressWriter{messages}, &slog.HandlerOptions{Level: slog.LevelDebug}))
	stop := startProgress(context.Background(), log, time.Millisecond)
	select {
	case message := <-messages:
		assert.Contains(t, message, "Run still active")
	case <-time.After(time.Second):
		t.Fatal("no heartbeat while work is waiting")
	}
	stop() // joins the writer goroutine
	for len(messages) > 0 {
		<-messages
	}
	select {
	case message := <-messages:
		t.Fatalf("heartbeat after shutdown: %s", message)
	case <-time.After(10 * time.Millisecond):
	}
	ctx, cancel := context.WithCancel(context.Background())
	stop = startProgress(ctx, log, time.Hour)
	cancel()
	select {
	case message := <-messages:
		assert.Contains(t, message, "Run cancellation received")
	case <-time.After(time.Second):
		t.Fatal("no cancellation diagnostic")
	}
	stop()
}

func TestRateFlagsOverrideEnvironmentAndReachControllers(t *testing.T) {
	env := func(key string) (string, bool) {
		values := map[string]string{"FRUGAL_RATE": "0.5", "FRUGAL_BURST": "1"}
		v, ok := values[key]
		return v, ok
	}
	for _, flags := range []bool{false, true} {
		args := []string{"-dry-run", "-region", "test"}
		rate, burst := 0.5, 1
		if flags {
			args = append(args, "-rate", "3", "-burst", "6")
			rate, burst = 3, 6
		}
		var out, diagnostics bytes.Buffer
		var gotRate float64
		var gotBurst int
		deps := dependencies{controller: func(opts controller.ControllerOpts) (controller.Controller, error) {
			gotRate, gotBurst = opts.Rate, opts.Burst
			return &fakeController{region: "test"}, nil
		}}
		require.Equal(t, 0, command(context.Background(), args, env, &out, &diagnostics, deps))
		assert.Equal(t, rate, gotRate)
		assert.Equal(t, burst, gotBurst)
	}
	for _, args := range [][]string{{"-rate", "0"}, {"-rate", "NaN"}, {"-burst", "0"}} {
		var out, diagnostics bytes.Buffer
		require.Equal(t, 2, command(context.Background(), args, noEnv, &out, &diagnostics, dependencies{}))
	}
}

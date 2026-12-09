package controller

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/flynnkc/oci-frugal/src/pkg/action"
	"github.com/flynnkc/oci-frugal/src/pkg/controller/handler"
	"github.com/flynnkc/oci-frugal/src/pkg/controller/task"
	"github.com/flynnkc/oci-frugal/src/pkg/ociapi"
	"github.com/flynnkc/oci-frugal/src/pkg/scheduler"
	"github.com/oracle/oci-go-sdk/v65/common"
	rs "github.com/oracle/oci-go-sdk/v65/resourcesearch"
)

const (
	// Discover uniformly without requiring OCI to accept each supported type name
	// in the query. Unsupported types are filtered from the returned inventory.
	QUERY         = "query all resources"
	TC_WORK_QUEUE = 8
)

type SearchAPI interface {
	SearchResources(
		context.Context,
		rs.SearchResourcesRequest,
	) (rs.SearchResourcesResponse, error)
	SetRegion(string)
}

type TagController struct {
	log          *slog.Logger
	tagNamespace string
	taggedOnly   bool
	region       string
	scheduler    scheduler.Scheduler
	action       action.Action
	handler      handler.Handler
	search       SearchAPI
	close        func()
}

// Compile type check
var _ Controller = (*TagController)(nil)

func NewTagController(opts ControllerOpts) (*TagController, error) {
	if opts.TagNamespace == nil ||
		*opts.TagNamespace == "" ||
		opts.ConfigurationProvider == nil ||
		opts.Scheduler == nil {
		return nil, ErrControllerOptions
	}
	if opts.SupportedActions != action.ALL &&
		opts.SupportedActions != action.ON &&
		opts.SupportedActions != action.OFF {
		return nil, ErrControllerOptions
	}
	rate, burst := opts.Rate, opts.Burst
	if rate == 0 {
		rate = ociapi.DefaultRate
	}
	if burst == 0 {
		burst = ociapi.DefaultBurst
	}
	limiter, err := ociapi.NewConfiguredLimiter(rate, burst)
	if err != nil {
		return nil, err
	}
	var log *slog.Logger
	if opts.LogFunc != nil {
		log = opts.LogFunc("region", value(opts.Region))
	}
	budget := ociapi.NewBudget(limiter, log)

	h, err := handler.NewResourceHandler(handler.HandlerOpts{
		ConfigProvider: opts.ConfigurationProvider,
		Limiter:        budget,
		Log:            log,
		Shutdown:       opts.Shutdown,
	})
	if err != nil {
		limiter.Close()
		return nil, err
	}
	s, err := rs.NewResourceSearchClientWithConfigurationProvider(opts.ConfigurationProvider)
	if err != nil {
		limiter.Close()
		return nil, err
	}
	s.HTTPClient = ociapi.NewDispatcher(s.HTTPClient, budget, log)
	c := &TagController{
		log:          log,
		tagNamespace: *opts.TagNamespace,
		taggedOnly:   opts.TaggedOnly,
		scheduler:    opts.Scheduler,
		action:       opts.SupportedActions,
		handler:      h,
		search:       &s,
		close:        func() { limiter.Close(); budget.Summary() },
	}
	if opts.Region != nil {
		c.SetRegion(*opts.Region)
	}
	return c, nil
}
func (tc *TagController) Close() {
	if tc.close != nil {
		tc.close()
	}
}
func (tc *TagController) SetRegion(region string) {
	tc.region = region
	tc.search.SetRegion(region)
	tc.handler.SetRegion(region)
}

func (tc *TagController) Search(
	ctx context.Context,
	query string,
) (rs.ResourceSummaryCollection, error) {
	collection := rs.ResourceSummaryCollection{Items: make([]rs.ResourceSummary, 0)}
	req := rs.SearchResourcesRequest{
		SearchDetails: rs.StructuredSearchDetails{
			Query: common.String(query),
		},
		Limit: common.Int(1000),
	}
	pages := make(map[string]bool)
	type resourceKey struct{ kind, id string }
	ids := make(map[resourceKey]bool)
	for {
		tc.logger().Debug("Resource discovery page started", "region", tc.region)
		resp, err := ociapi.Call(
			ctx,
			func(ctx context.Context) (rs.SearchResourcesResponse, error) {
				return tc.search.SearchResources(ctx, req)
			},
		)
		if err != nil {
			return collection, err
		}
		tc.logger().Debug("Resource discovery page received", "region", tc.region, "items", len(resp.Items))
		for _, item := range resp.Items {
			if item.ResourceType != nil && !handler.Supported(*item.ResourceType) {
				continue
			}
			if tc.taggedOnly {
				if _, ok := item.DefinedTags[tc.tagNamespace]; !ok {
					continue
				}
			}
			if item.Identifier != nil {
				key := resourceKey{kind: strings.ToLower(value(item.ResourceType)), id: *item.Identifier}
				if ids[key] {
					continue
				}
				ids[key] = true
			}
			collection.Items = append(collection.Items, item)
		}
		if resp.OpcNextPage == nil || *resp.OpcNextPage == "" {
			break
		}
		if pages[*resp.OpcNextPage] {
			return collection, fmt.Errorf("repeated resource search pagination token")
		}
		pages[*resp.OpcNextPage] = true
		req.Page = resp.OpcNextPage
	}
	return collection, nil
}

// Plan performs read-only discovery and validation. Any planning error prevents
// execution of this result. Resources without the schedule namespace are skipped.
func (tc *TagController) Plan(ctx context.Context) (Result, error) {
	result := Result{
		Region:    tc.region,
		DryRun:    true,
		StartedAt: time.Now().UTC(),
		Resources: make([]ResourceResult, 0),
	}
	collection, err := tc.Search(ctx, QUERY)
	if err != nil {
		result.Error = err.Error()
		result.FinishedAt = time.Now().UTC()
		return result, err
	}
	tc.logger().Info("Regional discovery finished", "candidates", len(collection.Items), "elapsed", time.Since(result.StartedAt))
	result.Resources = make([]ResourceResult, len(collection.Items))
	parallel(len(collection.Items), func(i int) {
		item := collection.Items[i]
		r := ResourceResult{
			ID:     value(item.Identifier),
			Type:   value(item.ResourceType),
			Action: "none",
			Status: "skipped",
		}
		tc.logger().Debug("Resource planning started", "region", tc.region, "resource_id", r.ID, "type", r.Type)
		defer func() {
			result.Resources[i] = r
			tc.logger().Debug("Resource planning finished", "region", tc.region, "resource_id", r.ID, "action", r.Action, "status", r.Status, "error", r.Error)
		}()
		fail := func(err error) { r.Status = "failed"; r.Error = err.Error() }
		if err := ctx.Err(); err != nil {
			fail(err)
			return
		}
		tags, ok := item.DefinedTags[tc.tagNamespace]
		if !ok {
			return
		}
		if r.ID == "" || r.Type == "" {
			fail(fmt.Errorf("resource ID and type are required"))
			return
		}
		a, err := tc.scheduler.Evaluate(tags)
		if err != nil {
			fail(err)
			return
		}
		r.Action = a.String()
		if !action.Compare(tc.action, a) {
			return
		}
		if !handler.Supported(r.Type) {
			fail(fmt.Errorf("unsupported resource type %q", r.Type))
			return
		}
		ops, err := tc.handler.Plan(ctx, task.NewTask(a, item))
		if err != nil {
			fail(err)
			return
		}
		r.Operations = ops
		r.Status = "noop"
		for _, op := range ops {
			if op.Status == "planned" {
				r.Status = "planned"
			}
		}
	})
	err = resultErrors(result)
	if err != nil {
		result.Error = err.Error()
	}
	result.FinishedAt = time.Now().UTC()
	return result, err
}

// Execute consumes only a successful plan and rechecks state before submission.
func (tc *TagController) Execute(ctx context.Context, plan Result) (Result, error) {
	if plan.Region != tc.region {
		return plan, fmt.Errorf("plan region does not match controller")
	}
	if plan.Error != "" {
		return plan, fmt.Errorf("cannot execute failed plan: %s", plan.Error)
	}
	if err := resultErrors(plan); err != nil {
		return plan, fmt.Errorf("cannot execute failed plan: %w", err)
	}
	// Copy slices so executing does not mutate the caller's dry-run plan.
	result := plan
	result.DryRun = false
	result.Resources = append([]ResourceResult(nil), plan.Resources...)
	parallel(len(result.Resources), func(i int) {
		r := result.Resources[i]
		if r.Status != "planned" && r.Status != "noop" {
			return
		}
		r.Operations = append([]handler.Operation(nil), r.Operations...)
		var errs []error
		r.Status = "noop"
		for j, op := range r.Operations {
			// Continue after node failures so the report retains every attempted outcome.
			tc.logger().Debug("Operation state check and execution started", "region", tc.region, "resource_id", op.ID, "action", op.Action)
			updated, err := tc.handler.Execute(ctx, op)
			tc.logger().Debug("Operation finished", "region", tc.region, "resource_id", op.ID, "status", updated.Status, "request_id", updated.RequestID, "error", err)
			r.Operations[j] = updated
			if err != nil {
				errs = append(errs, err)
			} else if updated.Status == "submitted" {
				r.Status = "submitted"
			}
		}
		if err := errors.Join(errs...); err != nil {
			r.Status = "failed"
			r.Error = err.Error()
		}
		result.Resources[i] = r
	})
	err := resultErrors(result)
	if err != nil {
		result.Error = err.Error()
	}
	result.FinishedAt = time.Now().UTC()
	return result, err
}

func resultErrors(result Result) error {
	var errs []error
	for _, r := range result.Resources {
		if r.Error != "" {
			errs = append(errs, fmt.Errorf("%s %s: %s", r.Type, r.ID, r.Error))
		}
	}
	return errors.Join(errs...)
}

// parallel assigns each index once and joins all workers before returning.
// Callers can write distinct preallocated slice elements without a mutex.
func parallel(n int, fn func(int)) {
	jobs := make(chan int)
	var wg sync.WaitGroup
	for range min(n, TC_WORK_QUEUE) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				fn(i)
			}
		}()
	}
	for i := range n {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
}
func value(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// Tests and embedded callers may omit logging.
func (tc *TagController) logger() *slog.Logger {
	if tc.log != nil {
		return tc.log
	}
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

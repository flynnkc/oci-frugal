package controller

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"slices"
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
	collection, _, err := tc.searchResources(ctx, query)
	return collection, err
}

type discoveryCounts struct {
	items, unsupported, missingNamespace, duplicates int
}

func (tc *TagController) searchResources(
	ctx context.Context,
	query string,
) (rs.ResourceSummaryCollection, discoveryCounts, error) {
	collection := rs.ResourceSummaryCollection{Items: make([]rs.ResourceSummary, 0)}
	var counts discoveryCounts
	log := tc.logger()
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
		log.Debug("Resource discovery page started", "region", tc.region)
		resp, err := ociapi.Call(
			ctx,
			func(ctx context.Context) (rs.SearchResourcesResponse, error) {
				return tc.search.SearchResources(ctx, req)
			},
		)
		if err != nil {
			return collection, counts, err
		}
		counts.items += len(resp.Items)
		log.Debug("Resource discovery page received", "region", tc.region, "items", len(resp.Items))
		for _, item := range resp.Items {
			if item.ResourceType != nil && !handler.Supported(*item.ResourceType) {
				counts.unsupported++
				log.Debug("Resource excluded during discovery", "region", tc.region,
					"resource_id", value(item.Identifier), "type", *item.ResourceType, "reason", "unsupported_type")
				continue
			}
			if tc.taggedOnly {
				if _, ok := item.DefinedTags[tc.tagNamespace]; !ok {
					counts.missingNamespace++
					if log.Enabled(ctx, slog.LevelDebug) {
						log.Debug("Resource excluded during discovery", "region", tc.region,
							"resource_id", value(item.Identifier), "type", value(item.ResourceType),
							"reason", "missing_schedule_namespace", "expected_namespace", tc.tagNamespace,
							"defined_namespaces", slices.Sorted(maps.Keys(item.DefinedTags)),
							"freeform_tag_keys", slices.Sorted(maps.Keys(item.FreeformTags)))
					}
					continue
				}
			}
			if item.Identifier != nil {
				key := resourceKey{kind: strings.ToLower(value(item.ResourceType)), id: *item.Identifier}
				if ids[key] {
					counts.duplicates++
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
			return collection, counts, fmt.Errorf("repeated resource search pagination token")
		}
		pages[*resp.OpcNextPage] = true
		req.Page = resp.OpcNextPage
	}
	return collection, counts, nil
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
	collection, counts, err := tc.searchResources(ctx, QUERY)
	result.SearchItems = counts.items
	if err != nil {
		result.Error = err.Error()
		result.FinishedAt = time.Now().UTC()
		return result, err
	}
	log := tc.logger()
	log.Info("Regional discovery finished", "region", tc.region, "tag_namespace", tc.tagNamespace,
		"search_items", counts.items, "candidates", len(collection.Items),
		"excluded_unsupported_type", counts.unsupported, "excluded_missing_namespace", counts.missingNamespace,
		"duplicates", counts.duplicates, "elapsed", time.Since(result.StartedAt))
	result.Resources = make([]ResourceResult, len(collection.Items))
	parallel(len(collection.Items), func(i int) {
		item := collection.Items[i]
		r := ResourceResult{
			ID:     value(item.Identifier),
			Type:   value(item.ResourceType),
			Action: "none",
			Status: "skipped",
		}
		defer func() {
			result.Resources[i] = r
			level := slog.LevelInfo
			if r.Reason == "missing_schedule_namespace" {
				level = slog.LevelDebug
			}
			log.Log(ctx, level, "Resource scheduling decision", "region", tc.region,
				"resource_id", r.ID, "type", r.Type, "schedule_key", r.ScheduleKey,
				"action", r.Action, "status", r.Status, "reason", r.Reason,
				"operations", len(r.Operations), "error", r.Error)
			for _, op := range r.Operations {
				log.Debug("Operation planned", "region", tc.region, "resource_id", op.ID,
					"parent_id", op.ParentID, "type", op.Type, "state", op.State,
					"action", op.Action, "status", op.Status)
			}
		}()
		fail := func(reason string, err error) {
			r.Status, r.Reason, r.Error = "failed", reason, err.Error()
		}
		if err := ctx.Err(); err != nil {
			fail("canceled", err)
			return
		}
		tags, ok := item.DefinedTags[tc.tagNamespace]
		if !ok {
			r.Reason = "missing_schedule_namespace"
			return
		}
		if r.ID == "" || r.Type == "" {
			fail("invalid_resource", fmt.Errorf("resource ID and type are required"))
			return
		}
		var a action.Action
		var err error
		noActionReason := "schedule_no_action"
		if evaluator, ok := tc.scheduler.(interface {
			EvaluateTags(any) (action.Action, string, error)
		}); ok {
			a, r.ScheduleKey, err = evaluator.EvaluateTags(tags)
			if r.ScheduleKey == "" {
				noActionReason = "no_applicable_schedule"
			}
		} else {
			a, err = tc.scheduler.Evaluate(tags)
		}
		if err != nil {
			fail("invalid_schedule", err)
			return
		}
		r.Action = a.String()
		if !action.Compare(tc.action, a) {
			r.Reason = "action_filtered"
			if a == action.NULL_ACTION {
				r.Reason = noActionReason
			}
			return
		}
		if !handler.Supported(r.Type) {
			fail("unsupported_resource", fmt.Errorf("unsupported resource type %q", r.Type))
			return
		}
		ops, err := tc.handler.Plan(ctx, task.NewTask(a, item))
		if err != nil {
			fail("operation_planning_failed", err)
			return
		}
		r.Operations = ops
		r.Status, r.Reason = "noop", "no_power_change_needed"
		for _, op := range ops {
			if op.Status == "planned" {
				r.Status, r.Reason = "planned", "power_change_planned"
				break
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

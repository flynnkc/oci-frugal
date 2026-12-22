package controller

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/flynnkc/oci-frugal/src/pkg/action"
	"github.com/flynnkc/oci-frugal/src/pkg/controller/handler"
	"github.com/flynnkc/oci-frugal/src/pkg/controller/task"
	"github.com/flynnkc/oci-frugal/src/pkg/scheduler"
	"github.com/oracle/oci-go-sdk/v65/common"
	rs "github.com/oracle/oci-go-sdk/v65/resourcesearch"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type searchMock struct {
	// Unstubbed interface methods deliberately fail if a test calls them unexpectedly.
	SearchAPI
	items    []rs.ResourceSummary
	calls    int
	failPage bool
	repeat   bool
}

func (m *searchMock) SearchResources(
	_ context.Context,
	r rs.SearchResourcesRequest,
) (rs.SearchResourcesResponse, error) {
	m.calls++
	if m.calls == 1 {
		return rs.SearchResourcesResponse{
			ResourceSummaryCollection: rs.ResourceSummaryCollection{
				Items: m.items,
			},
			OpcNextPage: common.String("next"),
		}, nil
	}
	if m.failPage {
		return rs.SearchResourcesResponse{}, errors.New("search failed")
	}
	if m.repeat {
		return rs.SearchResourcesResponse{OpcNextPage: common.String("next")}, nil
	}
	// A duplicate crossing page boundaries must not execute twice.
	return rs.SearchResourcesResponse{
		ResourceSummaryCollection: rs.ResourceSummaryCollection{
			Items: m.items,
		},
	}, nil
}

type handlerMock struct {
	plans, writes      atomic.Int32
	failPlan, failNode string
}

func (m *handlerMock) SetRegion(string) {}
func (m *handlerMock) Plan(_ context.Context, t task.Task) ([]handler.Operation, error) {
	m.plans.Add(1)
	if *t.Resource.Identifier == m.failPlan {
		return nil, errors.New("planning failed")
	}
	return []handler.Operation{
		{
			ID:     *t.Resource.Identifier,
			Type:   *t.Resource.ResourceType,
			Action: t.Action.String(),
			Status: "planned",
		},
	}, nil
}
func (m *handlerMock) Execute(
	_ context.Context,
	op handler.Operation,
) (handler.Operation, error) {
	m.writes.Add(1)
	if op.ID == m.failNode {
		op.Status = "failed"
		op.Message = "write failed"
		return op, errors.New("write failed")
	}
	op.Status = "submitted"
	return op, nil
}
func item(id, kind, token string) rs.ResourceSummary {
	return rs.ResourceSummary{
		Identifier:   &id,
		ResourceType: &kind,
		DefinedTags: map[string]map[string]interface{}{
			"Schedule": {
				"AnyDay": strings.TrimSuffix(strings.Repeat(token+",", 24), ","),
			},
		},
	}
}
func testController(items ...rs.ResourceSummary) (*TagController, *handlerMock, *searchMock) {
	h := &handlerMock{}
	s := &searchMock{items: items}
	return &TagController{
		tagNamespace: "Schedule",
		region:       "test",
		scheduler: scheduler.NewAnykeyNLSchedulerAt(
			time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
			time.UTC,
		),
		action:  action.ALL,
		handler: h,
		search:  s,
	}, h, s
}
func TestPlanIsReadOnlyAndDeduplicates(t *testing.T) {
	c, h, s := testController(item("vm", "Instance", "1"))
	plan, err := c.Plan(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 2, s.calls)
	require.Len(t, plan.Resources, 1)
	assert.Equal(t, int32(1), h.plans.Load())
	assert.Zero(t, h.writes.Load())
	assert.True(t, plan.DryRun)
	result, err := c.Execute(context.Background(), plan)
	require.NoError(t, err)
	assert.False(t, result.DryRun)
	require.Len(t, result.Resources, 1)
	assert.Equal(t, "submitted", result.Resources[0].Status)
	assert.Equal(t, int32(1), h.writes.Load())
	// Results contain nested slices; a shallow copy would overwrite the original plan.
	assert.Equal(t, "planned", plan.Resources[0].Status, "execution mutated plan")
	require.Len(t, plan.Resources[0].Operations, 1)
	assert.Equal(t, "planned", plan.Resources[0].Operations[0].Status, "execution mutated plan")
}
func TestPlanningErrorsBlockWrites(t *testing.T) {
	for _, bad := range []rs.ResourceSummary{
		{ResourceType: common.String("Instance"), DefinedTags: map[string]map[string]interface{}{"Schedule": {"AnyDay": strings.TrimSuffix(strings.Repeat("1,", 24), ",")}}},
		{Identifier: common.String("missing-type"), DefinedTags: map[string]map[string]interface{}{"Schedule": {"AnyDay": strings.TrimSuffix(strings.Repeat("0,", 24), ",")}}},
		item("bad", "Instance", "3.5"),
		item("bad", "Instance", "-1"),
		item("bad", "Instance", "broken"),
	} {
		c, h, _ := testController(item("good", "Instance", "1"), bad)
		plan, err := c.Plan(context.Background())
		require.Error(t, err, "resource: %+v", bad)
		assert.NotEmpty(t, plan.Error)
		_, err = c.Execute(context.Background(), plan)
		assert.Error(t, err)
		assert.Zero(t, h.writes.Load(), "failed plan was executed")
	}
	c, h, s := testController(item("vm", "Instance", "1"))
	s.failPage = true
	// A later page failing must discard the partial inventory before planning starts.
	plan, err := c.Plan(context.Background())
	assert.Error(t, err)
	assert.Empty(t, plan.Resources)
	assert.Zero(t, h.plans.Load(), "partial discovery processed")
	s.failPage = false
	s.repeat = true
	s.calls = 0
	_, err = c.Plan(context.Background())
	assert.ErrorContains(t, err, "repeated resource search pagination token")
}
func TestSkippedResourcesAndActionFilter(t *testing.T) {
	untagged := item("untagged", "Instance", "0")
	untagged.DefinedTags = nil
	c, h, _ := testController(
		untagged,
		item("wildcard", "Instance", "*"),
		item("off", "Instance", "0"),
		item("on", "Instance", "3"),
	)
	var logs bytes.Buffer
	c.log = slog.New(slog.NewTextHandler(&logs, nil))
	c.action = action.ON
	plan, err := c.Plan(context.Background())
	require.NoError(t, err)
	assert.Equal(t, int32(1), h.plans.Load())
	require.Len(t, plan.Resources, 4)
	assert.Equal(t, 8, plan.SearchItems)
	assert.Equal(t, "missing_schedule_namespace", plan.Resources[0].Reason)
	assert.Equal(t, "schedule_no_action", plan.Resources[1].Reason)
	assert.Equal(t, "action_filtered", plan.Resources[2].Reason)
	assert.Equal(t, "power_change_planned", plan.Resources[3].Reason)
	assert.Contains(t, logs.String(), "resource_id=wildcard type=Instance schedule_key=AnyDay action=none status=skipped reason=schedule_no_action")
	assert.Contains(t, logs.String(), "resource_id=off type=Instance schedule_key=AnyDay action=off status=skipped reason=action_filtered")
	assert.Contains(t, logs.String(), "resource_id=on type=Instance schedule_key=AnyDay action=on status=planned reason=power_change_planned")
	assert.NotContains(t, logs.String(), "resource_id=untagged")
	assert.Zero(t, h.writes.Load())
}
func TestNodeFailureDoesNotHideOtherResults(t *testing.T) {
	c, h, _ := testController(item("vm", "Instance", "1"))
	h.failNode = "one"
	// Model a two-node DB system: the first failure must not hide the second outcome.
	plan := Result{
		Region: "test",
		Resources: []ResourceResult{
			{
				ID:     "db",
				Type:   "DbSystem",
				Status: "planned",
				Operations: []handler.Operation{
					{
						ID:     "one",
						Type:   "DbNode",
						Action: "on",
						Status: "planned",
					},
					{
						ID:     "two",
						Type:   "DbNode",
						Action: "on",
						Status: "planned",
					},
				},
			},
		},
	}
	result, err := c.Execute(context.Background(), plan)
	assert.Error(t, err)
	assert.NotEmpty(t, result.Error)
	assert.Equal(t, int32(2), h.writes.Load())
	require.Len(t, result.Resources, 1)
	require.Len(t, result.Resources[0].Operations, 2)
	assert.Equal(
		t,
		"submitted",
		result.Resources[0].Operations[1].Status,
		"lost partial execution results",
	)
}

// A handler's service-specific discovery method must never be invoked: all
// inventory comes from the Search response, including MySQL and HeatWave.
type discoveryTrap struct {
	*handlerMock
	calls int
}

func (h *discoveryTrap) Discover(context.Context, string) ([]rs.ResourceSummary, error) {
	h.calls++
	return nil, errors.New("service-specific discovery must not run")
}
func TestUniformSearchDiscovery(t *testing.T) {
	c, h, search := testController(
		item("shared-id", "MysqlDbSystem", "1"),
		item("shared-id", "MysqlHeatWaveCluster", "0"),
		item("unrelated", "Bucket", "1"),
		item("removed-service", "BigDataService", "1"),
	)
	trap := &discoveryTrap{handlerMock: h}
	c.handler = trap
	plan, err := c.Plan(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "query all resources", QUERY)
	assert.Equal(t, 2, search.calls, "standard Search pagination must be used")
	assert.Zero(t, trap.calls, "no supplementary discovery")
	require.Len(t, plan.Resources, 2, "filter unrelated types and deduplicate by type and ID")
	assert.Equal(t, int32(2), h.plans.Load())
	assert.Zero(t, h.writes.Load())
	// Missing Search records must not produce synthetic children or API listing.
	c, h, _ = testController(item("parent", "MysqlDbSystem", "1"))
	plan, err = c.Plan(context.Background())
	require.NoError(t, err)
	require.Len(t, plan.Resources, 1)
	assert.Equal(t, "MysqlDbSystem", plan.Resources[0].Type)
	assert.Equal(t, int32(1), h.plans.Load())
}

func TestTaggedOnlyReportKeepsScheduleCandidates(t *testing.T) {
	untagged := item("untagged", "Instance", "1")
	untagged.DefinedTags = map[string]map[string]any{"PilotSchedule": {"AnyDay": "defined-value"}}
	untagged.FreeformTags = map[string]string{"Schedule.AnyDay": "freeform-value"}
	c, h, search := testController(untagged, item("tagged", "Instance", "0"), item("bucket", "Bucket", "1"))
	c.taggedOnly = true
	var logs bytes.Buffer
	c.log = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	plan, err := c.Plan(context.Background())
	require.NoError(t, err)
	require.Len(t, plan.Resources, 1)
	assert.Equal(t, "tagged", plan.Resources[0].ID)
	assert.Equal(t, "off", plan.Resources[0].Action)
	assert.Equal(t, 2, search.calls)
	assert.EqualValues(t, 1, h.plans.Load())
	assert.Zero(t, h.writes.Load())
	assert.Contains(t, logs.String(), "tag_namespace=Schedule search_items=6 candidates=1 excluded_unsupported_type=2 excluded_missing_namespace=2 duplicates=1")
	assert.Contains(t, logs.String(), "resource_id=untagged type=Instance reason=missing_schedule_namespace expected_namespace=Schedule defined_namespaces=[PilotSchedule] freeform_tag_keys=[Schedule.AnyDay]")
	assert.Contains(t, logs.String(), "resource_id=bucket type=Bucket reason=unsupported_type")
	assert.NotContains(t, logs.String(), "defined-value")
	assert.NotContains(t, logs.String(), "freeform-value")
}

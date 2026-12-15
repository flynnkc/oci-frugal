package handler

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/flynnkc/oci-frugal/src/pkg/action"
	"github.com/flynnkc/oci-frugal/src/pkg/controller/task"
	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var keyOnce sync.Once
var testKey string

func testProvider(t *testing.T) common.ConfigurationProvider {
	t.Helper()
	keyOnce.Do(func() {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			panic(err)
		}
		testKey = string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
	})
	return common.NewRawConfigurationProvider("synthetic-tenancy", "synthetic-user", "us-ashburn-1", "synthetic-fingerprint", testKey, nil)
}

type countLimiter struct{ calls atomic.Int32 }

func (l *countLimiter) Acquire(ctx context.Context) bool { l.calls.Add(1); return ctx.Err() == nil }

type testDispatcher func(*http.Request) (*http.Response, error)

func (f testDispatcher) Do(r *http.Request) (*http.Response, error) { return f(r) }
func jsonResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}, "Opc-Request-Id": {"synthetic-request"}}, Body: io.NopCloser(strings.NewReader(body))}
}

type serviceCase struct{ kind, path, on, off, start, stop string }

var serviceCases = []serviceCase{
	{"AutonomousDatabase", "/autonomousDatabases/synthetic-resource", "AVAILABLE", "STOPPED", "start", "stop"},
	{"InstancePool", "/instancePools/synthetic-resource", "RUNNING", "STOPPED", "start", "softstop"},
	{"MysqlDbSystem", "/dbSystems/synthetic-resource", "ACTIVE", "INACTIVE", "start", "stop"},
	{"MysqlHeatWaveCluster", "/dbSystems/synthetic-resource/heatWaveCluster", "ACTIVE", "INACTIVE", "start", "stop"},
	{"DataScienceNotebookSession", "/notebookSessions/synthetic-resource", "ACTIVE", "INACTIVE", "activate", "deactivate"},
	{"DataScienceModelDeployment", "/modelDeployments/synthetic-resource", "ACTIVE", "INACTIVE", "activate", "deactivate"},
	{"PostgresqlDbSystem", "/dbSystems/synthetic-resource", "ACTIVE", "INACTIVE", "start", "stop"},
	{"IntegrationInstance", "/integrationInstances/synthetic-resource", "ACTIVE", "INACTIVE", "start", "stop"},
	{"ContainerInstance", "/containerInstances/synthetic-resource", "ACTIVE", "INACTIVE", "start", "stop"},
	{"GoldenGateDeployment", "/deployments/synthetic-resource", "ACTIVE", "INACTIVE", "start", "stop"},
}

// Exercise real SDK request construction/signing/unmarshalling against an in-memory
// dispatcher. This catches incorrect resource IDs, endpoints, verbs and bodies.
func TestServicesPlanAndSubmitThroughSDK(t *testing.T) {
	for _, service := range serviceCases {
		for _, desired := range []action.Action{action.ON, action.OFF} {
			t.Run(service.kind+"/"+desired.String(), func(t *testing.T) {
				state, method := service.off, service.start
				if desired == action.OFF {
					state, method = service.on, service.stop
				}
				reads, writes := 0, 0
				limiter := &countLimiter{}
				httpClient := testDispatcher(func(req *http.Request) (*http.Response, error) {
					assert.Contains(t, req.URL.Host, "us-phoenix-1", "SetRegion must reach every SDK client")
					if req.Method == http.MethodGet {
						reads++
						assert.True(t, strings.HasSuffix(req.URL.Path, service.path), req.URL.Path)
						return jsonResponse(200, fmt.Sprintf(`{"lifecycleState":%q}`, state)), nil
					}
					writes++
					assert.Equal(t, http.MethodPost, req.Method)
					assert.True(t, strings.HasSuffix(req.URL.Path, service.path+"/actions/"+method), req.URL.Path)
					assert.NotEmpty(t, req.Header.Get("Authorization"), "SDK signing should remain intact")
					var payload map[string]interface{}
					if req.Body != nil {
						data, _ := io.ReadAll(req.Body)
						if len(data) > 0 {
							assert.NoError(t, json.Unmarshal(data, &payload))
						}
					}
					if service.kind == "MysqlDbSystem" && desired == action.OFF {
						assert.Equal(t, "FAST", payload["shutdownType"])
					}
					if service.kind == "GoldenGateDeployment" {
						assert.Equal(t, "DEFAULT", payload["type"])
					}
					return jsonResponse(202, `{}`), nil
				})
				h, err := NewResourceHandler(HandlerOpts{ConfigProvider: testProvider(t), Limiter: limiter, HTTPClient: httpClient})
				require.NoError(t, err)
				h.SetRegion("us-phoenix-1")
				ops, err := h.Plan(context.Background(), task.NewTask(desired, resource(service.kind, "synthetic-resource")))
				require.NoError(t, err)
				require.Len(t, ops, 1)
				assert.Equal(t, "planned", ops[0].Status)
				assert.Zero(t, writes, "planning must remain read-only")
				if service.kind == "MysqlHeatWaveCluster" {
					assert.Equal(t, "synthetic-resource", ops[0].ParentID)
				}
				op, err := h.Execute(context.Background(), ops[0])
				require.NoError(t, err)
				assert.Equal(t, "submitted", op.Status)
				assert.Equal(t, "synthetic-request", op.RequestID)
				assert.Equal(t, 2, reads, "execution must recheck state")
				assert.Equal(t, 1, writes)
				assert.Equal(t, int32(3), limiter.calls.Load(), "reads and write must all pass the HTTP budget")
			})
		}
	}
}

func TestServiceRechecksFailuresAndNoops(t *testing.T) {
	for _, service := range serviceCases {
		for _, scenario := range []string{"already_on", "already_off", "stale", "transition", "unknown", "read_failure", "write_failure", "canceled"} {
			t.Run(service.kind+"/"+scenario, func(t *testing.T) {
				reads, writes := 0, 0
				desired := action.ON
				httpClient := testDispatcher(func(req *http.Request) (*http.Response, error) {
					if req.Method == http.MethodGet {
						reads++
						state := service.off
						switch scenario {
						case "already_on":
							state = service.on
						case "already_off":
							state = service.off
						case "stale":
							if reads > 1 {
								state = service.on
							}
						case "transition":
							state = "UPDATING"
						case "unknown":
							state = "UNRECOGNIZED_STATE"
						case "read_failure":
							return jsonResponse(404, `{"code":"NotAuthorizedOrNotFound","message":"synthetic read failure"}`), nil
						}
						return jsonResponse(200, fmt.Sprintf(`{"lifecycleState":%q}`, state)), nil
					}
					writes++
					return jsonResponse(400, `{"code":"InvalidParameter","message":"synthetic write failure"}`), nil
				})
				h, err := NewResourceHandler(HandlerOpts{ConfigProvider: testProvider(t), Limiter: &countLimiter{}, HTTPClient: httpClient})
				require.NoError(t, err)
				if scenario == "already_off" {
					desired = action.OFF
				}
				ctx := context.Background()
				if scenario == "canceled" {
					canceled, cancel := context.WithCancel(ctx)
					cancel()
					ctx = canceled
				}
				ops, err := h.Plan(ctx, task.NewTask(desired, resource(service.kind, "synthetic-resource")))
				switch scenario {
				case "transition", "unknown", "read_failure", "canceled":
					require.Error(t, err)
				default:
					require.NoError(t, err)
					require.Len(t, ops, 1)
					op, err := h.Execute(ctx, ops[0])
					if scenario == "write_failure" {
						require.Error(t, err)
						assert.Equal(t, "failed", op.Status)
						assert.Equal(t, "rejected", op.Submission)
					} else {
						require.NoError(t, err)
						assert.Equal(t, "noop", op.Status)
					}
				}
				if scenario == "write_failure" {
					assert.Equal(t, 1, writes)
				} else {
					assert.Zero(t, writes)
				}
				if scenario == "canceled" {
					assert.Zero(t, reads)
				}
			})
		}
	}
}

func TestPoolHardStop(t *testing.T) {
	writes := 0
	httpClient := testDispatcher(func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodGet {
			return jsonResponse(200, `{"lifecycleState":"RUNNING"}`), nil
		}
		writes++
		assert.True(t, strings.HasSuffix(req.URL.Path, "/actions/stop"))
		return jsonResponse(202, `{}`), nil
	})
	h, err := NewResourceHandler(HandlerOpts{ConfigProvider: testProvider(t), Limiter: &countLimiter{}, HTTPClient: httpClient, Shutdown: "hard"})
	require.NoError(t, err)
	op, err := h.Execute(context.Background(), Operation{ID: "synthetic-resource", Type: "InstancePool", Action: "off"})
	require.NoError(t, err)
	assert.Equal(t, "submitted", op.Status)
	assert.Equal(t, 1, writes)
}

func TestSubmissionAfterTimeout(t *testing.T) {
	for _, dispatched := range []bool{false, true} {
		ctx, cancel := context.WithCancel(context.Background())
		if !dispatched {
			cancel()
		}
		writes := 0
		h, err := NewResourceHandler(HandlerOpts{
			ConfigProvider: testProvider(t),
			Limiter:        &countLimiter{},
			HTTPClient: testDispatcher(func(req *http.Request) (*http.Response, error) {
				if req.Method == http.MethodGet {
					return jsonResponse(http.StatusOK, `{"lifecycleState":"STOPPED"}`), nil
				}
				writes++
				return jsonResponse(http.StatusRequestTimeout, `{"code":"RequestTimeout"}`), nil
			}),
		})
		require.NoError(t, err)
		op, err := h.Execute(ctx, Operation{ID: "synthetic", Type: "InstancePool", Action: "on"})
		cancel()
		require.Error(t, err)
		require.Equal(t, "failed", op.Status)
		if dispatched {
			assert.Equal(t, 1, writes)
			assert.Equal(t, "uncertain", op.Submission)
		} else {
			assert.Zero(t, writes)
			assert.Equal(t, "not_attempted", op.Submission)
		}
	}
}

func TestPostgresqlStoppedAlias(t *testing.T) {
	for _, state := range []string{"INACTIVE", "STOPPED"} {
		op, err := classify(Operation{ID: "synthetic-resource", Type: "PostgresqlDbSystem", Action: "off", State: state})
		require.NoError(t, err)
		assert.Equal(t, "noop", op.Status)
		op.Action = "on"
		op, err = classify(op)
		require.NoError(t, err)
		assert.Equal(t, "planned", op.Status)
	}
}

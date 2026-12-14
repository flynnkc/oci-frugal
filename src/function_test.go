package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/flynnkc/oci-frugal/src/pkg/configuration"
	"github.com/flynnkc/oci-frugal/src/pkg/controller"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFunctionRegions(t *testing.T) {
	env := map[string]string{"OCI_RESOURCE_PRINCIPAL_REGION": "us-phoenix-1"}
	lookup := func(key string) (string, bool) { value, ok := env[key]; return value, ok }
	regions, err := functionRegions(lookup)
	require.NoError(t, err)
	assert.Empty(t, regions)
	env["FRUGAL_REGION"] = "us-sanjose-1"
	regions, err = functionRegions(lookup)
	require.NoError(t, err)
	assert.Equal(t, []string{"us-sanjose-1"}, regions)
	env["FRUGAL_REGIONS"] = "us-ashburn-1, eu-frankfurt-1"
	regions, err = functionRegions(lookup)
	require.NoError(t, err)
	assert.Equal(t, []string{"us-ashburn-1", "eu-frankfurt-1"}, regions)
	for _, invalid := range []string{"", "iad", "us-ashburn-1,", "us-ashburn-1,us-ashburn-1"} {
		env["FRUGAL_REGIONS"] = invalid
		_, err := functionRegions(lookup)
		require.ErrorContains(t, err, "distinct full OCI region names")
	}
}

func TestFunctionRejectsInvalidRegionBeforeAuth(t *testing.T) {
	env := func(key string) (string, bool) { return "", key == "FRUGAL_REGIONS" }
	status, body := invokeFunction(context.Background(), env, io.Discard, dependencies{})
	assert.Equal(t, http.StatusInternalServerError, status)
	assert.Equal(t, 2, body.(errorResponse).ExitCode)
	assert.Contains(t, body.(errorResponse).Error, "distinct full OCI region names")
}

func TestFunctionRegionSelection(t *testing.T) {
	// Mocked dependencies never sign requests, so the file-backed provider
	// can be configured with paths to nonexistent credentials.
	dir := t.TempDir()
	t.Setenv("OCI_RESOURCE_PRINCIPAL_VERSION", "2.2")
	t.Setenv("OCI_RESOURCE_PRINCIPAL_REGION", "us-phoenix-1")
	t.Setenv("OCI_RESOURCE_PRINCIPAL_RPST", filepath.Join(dir, "token"))
	t.Setenv("OCI_RESOURCE_PRINCIPAL_PRIVATE_PEM", filepath.Join(dir, "key"))
	t.Setenv("OCI_RESOURCE_PRINCIPAL_PRIVATE_PEM_PASSPHRASE", filepath.Join(dir, "passphrase"))

	subscribed := []string{"us-phoenix-1", "us-ashburn-1"}
	for _, tc := range []struct {
		name, scope string
		overrides   map[string]string
		want        []string
		discoverErr error
	}{
		{name: "default", want: subscribed},
		{
			name: "explicit", scope: "eu-frankfurt-1", want: []string{"eu-frankfurt-1"},
			overrides: map[string]string{
				"FRUGAL_TIMEZONE": "America/New_York", "FRUGAL_TAG_NAMESPACE": "PilotSchedule",
				"FRUGAL_RATE": "3.5", "FRUGAL_BURST": "7",
			},
		},
		{name: "discovery fails", discoverErr: errors.New("region discovery denied")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := func(key string) (string, bool) {
				if key == "FRUGAL_REGIONS" && tc.scope != "" {
					return tc.scope, true
				}
				value, ok := tc.overrides[key]
				return value, ok
			}
			wantTimezone, wantNamespace := "UTC", "Schedule"
			wantRate, wantBurst := 5.0, 10
			if tc.overrides != nil {
				wantTimezone, wantNamespace = "America/New_York", "PilotSchedule"
				wantRate, wantBurst = 3.5, 7
			}
			discoveryCalls := 0
			deps := dependencies{
				regions: func(context.Context, *configuration.Configuration) ([]string, error) {
					discoveryCalls++
					return subscribed, tc.discoverErr
				},
				controller: func(opts controller.ControllerOpts) (controller.Controller, error) {
					assert.NoError(t, tc.discoverErr, "discovery failure must stop regional planning")
					assert.Equal(t, wantRate, opts.Rate)
					assert.Equal(t, wantBurst, opts.Burst)
					assert.Equal(t, wantNamespace, *opts.TagNamespace)
					return &fakeController{region: *opts.Region}, nil
				},
			}
			var logs bytes.Buffer
			status, body := invokeFunction(context.Background(), env, &logs, deps)
			assert.Contains(t, logs.String(), "timezone="+wantTimezone)
			if tc.scope == "" {
				assert.Equal(t, 1, discoveryCalls)
			} else {
				assert.Zero(t, discoveryCalls)
			}
			result, ok := body.(report)
			require.True(t, ok, "expected a run report, got %v", body)
			if tc.discoverErr != nil {
				assert.Equal(t, http.StatusInternalServerError, status)
				assert.Equal(t, 1, result.ExitCode)
				assert.Equal(t, tc.discoverErr.Error(), result.Error)
				assert.Empty(t, result.Regions)
				return
			}
			assert.Equal(t, http.StatusOK, status)
			assert.Zero(t, result.ExitCode)
			assert.Equal(t, len(tc.want), result.Summary.Regions)
			assert.Equal(t, "dry_run", result.Phase)
			var regions []string
			for _, region := range result.Regions {
				regions = append(regions, region.Region)
			}
			assert.Equal(t, tc.want, regions)
		})
	}
}

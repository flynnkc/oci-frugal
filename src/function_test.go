package main

import (
	"context"
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFunctionRegions(t *testing.T) {
	env := map[string]string{"OCI_RESOURCE_PRINCIPAL_REGION": "us-phoenix-1"}
	lookup := func(key string) (string, bool) { value, ok := env[key]; return value, ok }
	regions, err := functionRegions(lookup)
	require.NoError(t, err)
	assert.Equal(t, []string{"us-phoenix-1"}, regions)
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

func TestFunctionRejectsMissingRegionBeforeAuth(t *testing.T) {
	status, body := invokeFunction(context.Background(), noEnv, io.Discard, dependencies{})
	assert.Equal(t, http.StatusInternalServerError, status)
	assert.Contains(t, body.(map[string]string)["error"], "distinct full OCI region names")
}

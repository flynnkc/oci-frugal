# Controlled internal pilot runbook

## Before enabling writes

Close the pilot gates in [READINESS.md](READINESS.md). Record the owner and backup,
approved resources/services, principal, region, timezone, tag namespace, cadence,
report retention location and alert destination in an access-controlled internal
record. Do not commit tenant inventories or credentials here.

Build a reviewed revision with `make check`. Record revision, toolchain version
and binary checksum; retain the previous known-good binary. Run with a dedicated,
least-privilege principal. Have the IAM reviewer confirm Resource Search visibility
and service power permissions, including that unrelated resources are excluded.
Restrict Schedule tag editing to approved administrators.

Use one executor and a scheduler that prevents overlapping invocations. Scheduler
protection must also cover manual runs. A process-local state check cannot prevent
multiple hosts issuing requests. Set explicit region, timezone, namespace, timeout
and action. Set `-rate` and `-burst` to the budget allocated to this tool in each
region (defaults: 2 attempts/second, burst 4), leaving headroom for other callers.
Review regional API usage summaries for attempts, retries, throttling and cumulative
limiter wait. Independent invocations do not share budgets. Do not rely on host
timezone or the all-regions default.

## Preview and enable

When migrating OCI-AutoScale tags, include values above `1` in the preview review.
Any positive integer in an hourly schedule or a `DayOfMonth` entry requests power
on. Existing tags with those values can now produce start requests. Resource
capacity and shape remain as configured in OCI.

For an explicitly authorized sandbox target (replace example values):

```sh
/tmp/oci-frugal -dry-run -region us-ashburn-1 -tz America/New_York -tag PilotSchedule -timeout 10m
```

This authenticates and reads OCI. Check for `exit_code: 0` and `phase: dry_run`.
Review the summary for search items, reported resources and operation outcomes.
Inspect the resource IDs, selected schedule keys, planning reasons and DB node
operations against the approved inventory.
Discovery is not proof that all intended resources were visible. Compare against
an independently approved inventory. Fix all planning failures before execution.

After approval for sandbox writes, use the same options without `-dry-run`.
Execution replans; it does not consume the previously reviewed dry-run artifact.
Changes to tags/inventory between runs therefore affect the actions. Keep the
pilot small and review the fresh execution report. Compute defaults to soft stop;
use hard stop only when explicitly approved. Verify actual final states in OCI:
`submitted` only confirms request acceptance.

Store stdout JSON and stderr separately with restrictive access. Alert on exit 1
(runtime failure), exit 2 (configuration error), missing/late runs and per-operation
failures. Exit 0 does not establish eventual completion. Monitor completion via
OCI during the pilot. Do not automatically loop failed invocations.

## Failure and recovery

1. Disable the external scheduler and ensure no other invocation remains active.
   Cancellation prevents future work where possible; accepted cloud requests persist.
2. Preserve the JSON report, diagnostics, binary revision and OCI request IDs in
   restricted storage. Inspect every node operation for partially successful DB work.
3. Reconcile actual cloud states and audit events, particularly after request
   timeouts. Do not assume an error means OCI rejected a write.
4. Correct IAM, tags or resource state through the approved operator process.
   Restore desired power state selectively if needed; there is no transactional undo.
5. Preview again and authorize a scoped retry only after states are stable. Re-enable
   the scheduler once the cause is understood and the owner approves recovery.

For a binary regression, disable scheduling, restore the retained known-good
binary/configuration, preview and validate before resuming. Reverting code does
not reverse power operations already accepted by OCI.

## Added service inputs

Review [resource support](RESOURCE_SUPPORT.md) when enabling the new adapters.
All resource inventory comes from OCI Resource Search, including MySQL and
HeatWave. A resource missing from Search is not scheduled; there is no service
listing fallback, synthetic child or special HeatWave tag namespace. Independent
HeatWave scheduling requires a Search record compatible with its parent-ID API.
Frugal does not coordinate pool/member or parent/child operations; their scopes and
dependency ordering belong to the platform engineer and invoking workflow.

## OCI Functions

See the [deployment guide](../DEPLOYMENT_GUIDE.md) for packaging, configuration,
and scheduling.

Set `FRUGAL_REGIONS` to the approved list for a region-scoped pilot. With both
`FRUGAL_REGIONS` and `FRUGAL_REGION` unset, the function discovers all ready
subscribed regions and needs the tenancy-level subscription lookup grant.
Before upgrading an existing function that relied on its local region, set
`FRUGAL_REGIONS` to that region to retain its scope.
[Region discovery IAM policy](../DEPLOYMENT_GUIDE.md#grant-region-discovery)

The handler returns compact JSON. HTTP gateway invocations use status 500 for
configuration or run failures. For direct and scheduled invocations, alert on
a nonzero JSON `exit_code`, the `error` field, and platform errors. The Go FDK
can deliver an error report as a successful transport response. Function reports omit resources
without the selected schedule tag namespace.

If the regional discovery log shows Search items and zero candidates, check
`tag_namespace` and the counts for unsupported types and missing namespaces.
With `FRUGAL_LOG_LEVEL=debug`, match the instance OCID against the
**Resource excluded during discovery** logs. These show the reason and, for
namespace mismatches, the defined namespaces and free-form tag keys returned
by Resource Search. If the OCID is absent from the Search results, verify the
region and the function principal's visibility into the instance compartment.

The function starts its work deadline before configuration and authentication.
It reserves five seconds before a shorter platform deadline for returning the
report, and caps work at 275 seconds even if the platform allows more time.
The default regional limiter permits five HTTP attempts per second with a
burst of ten. Set `FRUGAL_RATE` and `FRUGAL_BURST` from sandbox measurements
for the approved workload.
After all regions finish planning, it estimates time at the configured regional
rate without crediting unused burst tokens. It budgets two attempts for each
planned write and one for each planned no-op recheck, plus five seconds for the
last request. An oversized estimate blocks all writes. Retries, throttling,
latency, or state changes can still exhaust the budget during execution.

Before enabling writes, measure invocation-to-report time for cold and warm
runs at the approved maximum scope. Record Search page counts, planning and
execution times, peak power requests and DB nodes per region, attempts, limiter
wait, throttling, memory, and serialized report size. Dry-run measures discovery and planning. Use
separately authorized sandbox writes to measure execution and partial failures.
Set the regional rate and burst from those measurements and verify the peak
workload produces a complete report in under 300 seconds. Keep invocations
serialized and reconcile uncertainty or missing reports before re-invoking.

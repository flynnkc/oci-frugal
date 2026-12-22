# OCI Frugal

OCI Frugal starts and stops Oracle Cloud Infrastructure (OCI) resources on an
hourly schedule stored in defined tags. Run it from the CLI or deploy it to OCI
Functions. Each run plans actions for every selected region before submitting
power requests and returns a JSON report.

## Supported resources

Supported power operations:

| Resource | On | Off |
| --- | --- | --- |
| Compute instance (including independently tagged OKE/pool members) | START | SOFTSTOP by default; STOP with `-shutdown hard` |
| Compute instance pool | Start pool | Softstop pool by default; stop with `-shutdown hard` |
| VM DB system | START for each DB node | STOP for each DB node |
| Autonomous Database | Start | Stop |
| Analytics instance | Start | Stop |
| MySQL DB system | Start | Stop with MySQL FAST shutdown |
| HeatWave cluster (requires a compatible Search record) | Start | Stop |
| Data Science notebook session | Activate | Deactivate |
| Data Science model deployment | Activate | Deactivate |
| PostgreSQL DB system | Start | Stop |
| Integration instance | Start | Stop |
| Container Instance | Start | Stop |
| GoldenGate deployment | Start | Stop |

Base Database support covers VM DB systems. Frugal uses the Database API to
enumerate all nodes of a discovered VM DB system, following pagination.
See [resource support](docs/RESOURCE_SUPPORT.md) for adapter type names and
lifecycle requirements.

Frugal discovers resources through OCI Resource Search and filters the results
to supported types. MySQL and HeatWave scheduling requires compatible Search
records. Independent HeatWave scheduling requires an identifier accepted by
the HeatWave power API.

Platform engineers own resource selection, savings/shape considerations, scheduling
of pool members versus pools, and dependencies between services. Frugal does not
estimate savings, coordinate parent/child schedules, drain application workloads,
or order service startup/shutdown. Native pool operations and independently tagged
member-instance operations are both supported.

Frugal submits power actions at each resource's configured capacity and shape.

## Build and preview

Build from the repository root with Go 1.26.11 or newer, as specified in
`go.mod`. Configure an OCI principal with discovery and read permissions, and
apply the [schedule tags](#schedule-tags) to the resources you intend to manage.

```sh
go build -o /tmp/oci-frugal ./src
/tmp/oci-frugal -dry-run -region us-ashburn-1 -tz America/New_York
```

Dry runs authenticate to OCI and make read requests to discover and validate
operations. Review the JSON report against your intended inventory and actions.
Use the same settings for execution once writes are authorized for that scope.
Execution plans again using current inventory and schedule tags.

```sh
/tmp/oci-frugal -dry-run=false -region us-ashburn-1 -tz America/New_York
```

API key authentication defaults to `~/.oci/config`, profile `DEFAULT`. The CLI also
supports `instance_principal`, `resource_principal`, and `workload_principal`. OCI
credentials and IAM permissions must allow resource discovery and reads of managed
resources; execution also requires the corresponding service power permissions.
Scheduling never creates namespaces or tag definitions automatically.

## OCI Functions

Build a code-only OCI Functions archive for your application's architecture.

```sh
make function-archive FUNCTION_ARCH=multi
```

Use `multi` for a multi-architecture application, `arm64` for an ARM-only
application, or `amd64` for an x86-only application. Check the architecture on
the OCI Functions application details page. Upload the matching ZIP from
`bin/` with **Create from archive** and select runtime `ol9`.

The function uses resource principal authentication and defaults to dry-run.
Set `FRUGAL_DRY_RUN=false` to enable request submission after validating the
target. By default, the function discovers and plans all ready subscribed
regions in the tenancy. Set `FRUGAL_REGIONS` to a comma-separated list of full
OCI region names to limit the run. The existing `FRUGAL_REGION` override still
applies when `FRUGAL_REGIONS` is unset. See the [region discovery IAM policy](DEPLOYMENT_GUIDE.md#grant-region-discovery)
for the all-regions default. The function takes its settings from the environment
and ignores the invocation payload.

Functions defaults to the `UTC` schedule timezone and the `Schedule` tag
namespace. Its regional limiter defaults to five HTTP attempts per second
with a burst of ten. Use `FRUGAL_TIMEZONE`, `FRUGAL_TAG_NAMESPACE`,
`FRUGAL_RATE`, and `FRUGAL_BURST` to override these settings.

The application allows up to 275 seconds of work, shortened by
`FRUGAL_TIMEOUT` or the invocation deadline. It budgets the execution phase
before allowing writes. A full run reaches request submission and produces a
JSON report. See the [deployment guide](DEPLOYMENT_GUIDE.md) for the setup and
validation workflow.

## Schedule tags

Create a defined tag namespace named `Schedule` (or set `-tag`). Within it, create the
tag keys you use. The [deployment helper](DEPLOYMENT_GUIDE.md#create-the-schedule-namespace-and-keys)
can create the namespace and key definitions. Hourly values have exactly 24
comma-separated tokens, indexed from midnight in the selected timezone:

- `0`: power off.
- Any positive decimal integer (`1`, `2`, `128`, etc.): power on.
- `*`: leave the resource unchanged.

Example: `Schedule.AnyDay` starts at 08:00 and stops at 18:00:

```text
0,0,0,0,0,0,0,0,1,1,1,1,1,1,1,1,1,1,0,0,0,0,0,0
```

A trailing `# comment` is supported. Positive integers may have a leading `+` or
leading zeros. Use the literal `0` for power off. Tokens such as negative numbers,
fractions, empty hourly slots, and `(cpu:memory)` return errors. The entire selected
schedule is validated before any operation is planned, including hours other than
the current hour.

The case-sensitive precedence, from lowest to highest, is:

1. `AnyDay`
2. `WeekDay` or `Weekend`
3. Day name, such as `Monday`
4. Nth weekday, such as `Monday2`
5. `DayOfMonth`, such as `1:0,15:3,28:*`

`DayOfMonth` accepts the same power values and sets one value for all hours on each
listed day. Duplicate days, days outside 1–31, and malformed pairs are errors.
Resources without the namespace, without an applicable schedule, or with `*` for the
current hour are skipped.

One instant is captured at the start of a run and evaluated in the configured timezone
for every region, including daylight saving time when applicable. The CLI defaults
to the host's local timezone and OCI Functions defaults to UTC. Run separate scoped
invocations if regions need different schedules.

## Flags and environment

The following defaults apply to the CLI. Flags override environment variables.
See [OCI Functions](#oci-functions) for function defaults and region selection.

| Flag | Environment variable | Default |
| --- | --- | --- |
| `-dry-run` | `FRUGAL_DRY_RUN` | `false` |
| `-action` | `FRUGAL_ACTION_TYPE` | `all` (`all`, `on`, `off`) |
| `-shutdown` | `FRUGAL_SHUTDOWN` | `soft` (`soft`, `hard`) |
| `-rate` | `FRUGAL_RATE` | `2` HTTP attempts/second per region |
| `-burst` | `FRUGAL_BURST` | `4` requests per region |
| `-timeout` | `FRUGAL_TIMEOUT` | `10m` for the entire run |
| `-tz` | `FRUGAL_TIMEZONE` | Host local timezone |
| `-region` | `FRUGAL_REGION` | All ready subscribed regions |
| `-tag` | `FRUGAL_TAG_NAMESPACE` | `Schedule` |
| `-auth` | `FRUGAL_AUTH_TYPE` | `api_key` |
| `-config-file` | `FRUGAL_FILE` | `~/.oci/config` |
| `-profile` | `FRUGAL_PROFILE` | `DEFAULT` |
| `-key-pass` | `FRUGAL_KEY_PASS` | Empty; prefer the environment over a process argument |
| `-v` | `FRUGAL_LOG_LEVEL` | `info` |

Invalid action, shutdown, timezone, timeout, and log-level settings return errors.
`-action on` and `-action off` filter power actions; they do not mean scale up or scale
down.

## Reports and logging

Standard output contains one JSON document. Diagnostics and help go to standard error.
Exit codes are:

| Code | Meaning |
| --- | --- |
| `0` | Planning or request submission succeeded, or help was shown |
| `1` | Discovery, planning, cancellation, execution, or output failed |
| `2` | Invalid arguments or configuration |

All regions are planned before execution begins. A discovery or planning error in any
region blocks all writes, with report phase `blocked`. A successful dry run has phase
`dry_run`. Execution has phase `execution`; the top-level `error` and exit code identify
failures. The JSON `exit_code` uses the same values for the CLI and OCI Functions.
Functions callers can check it in the response body, including scheduled invocations.

Run reports include a `summary` with region and failure counts, raw Resource Search
items, resource and operation totals by status, and uncertain submissions. Search
items include duplicate and filtered matches. Resource and operation totals count
the entries retained in the report, including partial results on failed runs.

Each resource records its action, status, operations, and any error. The
`schedule_key` identifies the selected tag key when available, and
`planning_reason` explains the planning decision. DB node operations
include their parent DB system ID. Statuses are `skipped`, `planned`, `noop`,
`submitted`, and `failed`. `planned` operations in a blocked report were **not
executed**. A failed resource can include both submitted and failed node operations, so
inspect its individual operations before retrying.

Failed operations include a `submission` field indicating `not_attempted`,
`rejected`, or `uncertain`. Reconcile uncertain outcomes against OCI before
retrying.

`submitted` means OCI accepted the request. It does not mean an asynchronous start or
stop has finished. OCI request IDs are included when available. State is read again
before each write, and already satisfied requests become `noop`. Transitional, failed,
deleted, and unknown states return errors instead of sending conflicting requests.
Execution continues collecting other resource/node outcomes after individual failures;
previously accepted writes cannot be rolled back.

There are eight workers and one shared request limiter per region. The CLI
defaults to **2 HTTP attempts/second with a burst of 4**. OCI Functions
defaults to **5 HTTP attempts/second with a burst of 10**.
Use `-rate` / `FRUGAL_RATE` and `-burst` / `FRUGAL_BURST` to tune the budget;
flags override environment values. Rates must be finite and positive with a
representable refill interval, and bursts must be positive integers.

Resource Search and all resource-service clients share the regional budget.
Reads, node discovery, state checks, writes **and SDK retries** consume tokens
at the SDK HTTP dispatcher. Authentication/credential refresh and initial Identity
region discovery are outside this budget. Different processes have independent
budgets; this does not reserve tenancy capacity or coordinate with other callers.
These defaults are a starting allocation, not an OCI service limit. Leave headroom
for other automation and tune using observed throttling and run duration.

A 429 applies a shared regional cooldown: exponential backoff with jitter starts
at 2–4 seconds and grows to 30–60 seconds. The dispatcher does not replay requests;
SDK retry eligibility and retry limits remain unchanged. A cooldown also delays
other pending calls in that region. No blanket application mutation retry is added.
Each SDK operation has a 30-second deadline, including limiter waits, retry backoff
and HTTP attempts, inside the overall run timeout. Waiting can therefore time out
before a request is sent. Interrupt and termination signals cancel the run.
Limiter goroutines close on completion and construction failure.

Debug logs include each HTTP attempt, retry attempt number, status and wait time.
Regional info summaries include HTTP attempt count, retries, 429 count and cumulative
limiter wait (summed across workers, so it can exceed wall-clock run duration).
For example, to reserve a smaller local budget:

```sh
/tmp/oci-frugal -dry-run -region us-ashburn-1 -rate 1 -burst 2 -v debug
```

### Execution progress

At the default info level, logs show each scheduling decision for resources with
the selected namespace, including the tag key, action and reason. The final log
includes the exit code and run counts. Use `-v debug` (or
`FRUGAL_LOG_LEVEL=debug`) for discovery pages, untagged skips, per-operation details
and the 15-second heartbeat. Diagnostics go to stderr and stdout contains the
final JSON report.

```sh
/tmp/oci-frugal -dry-run -region us-ashburn-1 -tz America/New_York -v debug > report.json
```

The heartbeat indicates the process is active, including while waiting on rate
limits or SDK responses; it does not indicate cloud operation completion. Debug
and info logs contain resource identifiers and should be handled as infrastructure metadata.

## Scheduled operation

Use an external scheduler for the CLI or configure an OCI Functions trigger.
Serialize scheduled and manual invocations against the same resources. Scope
access through the OCI principal's compartment permissions and explicit region
selection. Verify final resource states in OCI. See the
[operations runbook](docs/OPERATIONS.md) for rollout, monitoring, recovery, and
preview checks for schedules migrated from OCI-AutoScale.

## Contributing and security

Run `make check` for local validation. The test suite uses mocked OCI clients.
See [CONTRIBUTING.md](CONTRIBUTING.md) for review and testing and
[SECURITY.md](SECURITY.md) for credential handling and vulnerability reporting.

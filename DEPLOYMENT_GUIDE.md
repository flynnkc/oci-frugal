# Deploy Frugal to OCI Functions

Deploy Frugal as a code-only Go function using the OCI managed runtime `ol9`.
Start with an approved sandbox application in an OC1 region. You need permission
to create and invoke the function and an IAM administrator who can grant its
resource principal access to the pilot resources. [OCI code-only prerequisites](https://docs.oracle.com/en-us/iaas/Content/Functions/Tasks/functions-codeonly-creating.htm)

## 1. Build the archive

From the repository root, use Go 1.26.11 or newer, `make`, and `zip`. Select the
architecture of the **OCI Functions application**.

| Application architecture | Build command | Output |
| --- | --- | --- |
| ARM | `make function-archive FUNCTION_ARCH=arm64` | `bin/oci-frugal-function-arm64.zip` |
| x86 | `make function-archive FUNCTION_ARCH=amd64` | `bin/oci-frugal-function-amd64.zip` |
| Multi-architecture | `make function-archive FUNCTION_ARCH=multi` | `bin/oci-frugal-function-multi.zip` |

Single-architecture archives contain `func` at the root. The multi-architecture
archive contains `fn-arch-x86/func` and `fn-arch-arm/func`. Each entry is a static
Linux executable that starts the Go FDK directly. Keep the archive and its
checksum with the reviewed Git revision for rollback. [OCI Go archive requirements](https://docs.oracle.com/en-us/iaas/Content/Functions/Tasks/functions-codeonly-go.htm)

## 2. Create and configure the function

1. Open the Functions tab of the application in the OCI Console and choose
   **Create from archive**. Upload the ZIP for your application's architecture,
   choose runtime `ol9`, and name the function `oci-frugal`.
2. Set memory to **512 MB** for the initial pilot and the synchronous timeout to
   **300 seconds**. Set the detached timeout to **300 seconds** before scheduling.
3. Add the function to a dedicated dynamic group scoped to its function OCID.
   Grant only the permissions needed to discover and read the approved pilot
   resources at first. Grant service-specific power permissions after the preview
   and before the authorized write test. [OCI resource principal setup](https://docs.oracle.com/en-us/iaas/Content/Functions/Tasks/functionsaccessingociresources.htm)
4. Set the function configuration using the approved pilot values.

| Setting | Pilot configuration |
| --- | --- |
| `FRUGAL_DRY_RUN` | `true`. This is also the function default. |
| `FRUGAL_REGIONS` | Comma-separated full region names. When omitted, Frugal uses `FRUGAL_REGION` if set, then the function's own region. |
| `FRUGAL_TIMEZONE` | Schedule timezone, such as `America/New_York`. |
| `FRUGAL_TAG_NAMESPACE` | Defined tag namespace, such as `PilotSchedule`. |
| `FRUGAL_ACTION_TYPE` | `all`, `on`, or `off`. |
| `FRUGAL_RATE` and `FRUGAL_BURST` | Approved regional API budget. Defaults are two attempts per second and a burst of four. |

Authentication comes from the function resource principal. Configuration is read
from the environment. The invocation payload is ignored. See the [schedule tag
reference](README.md#schedule-tags) for the tag syntax.

## 3. Preview and measure

Invoke the function synchronously with dry-run enabled. If your Fn context is
configured for the sandbox, use the following command with the application name.

```sh
fn invoke 'your-sandbox-application' oci-frugal < /dev/null
```

Confirm that the JSON reports `"phase":"dry_run"` and review the resource IDs,
actions, and planned operations against the approved inventory. Check the JSON
`error` field even when the invocation transport succeeds. A dry run
authenticates and reads OCI resources. [OCI invocation options](https://docs.oracle.com/en-us/iaas/Content/Functions/Tasks/functionsinvokingfunctions.htm)

Measure end-to-end time for cold and warm runs at peak scope. Dry runs measure
discovery and planning. Use a separate, authorized sandbox write test to measure
request submission and verify final states. A full run finishes when the report
is returned after submission. OCI resource transitions can continue afterward.
Frugal caps work at 275 seconds and blocks writes when its execution estimate
exceeds the remaining time. See [timing and recovery](docs/OPERATIONS.md#oci-functions)
for the acceptance checks.

## 4. Schedule and update

After the sandbox passes the timing and write checks, set `FRUGAL_DRY_RUN=false`
and configure an OCI resource schedule. Scheduled invocations use detached mode.
Configure restricted result retention and alert on missing reports, JSON errors,
and uncertain submissions. Keep scheduled and manual invocations serialized.
[OCI function scheduling](https://docs.oracle.com/en-us/iaas/Content/Functions/Tasks/functionsscheduling.htm)

For an update, pause the schedule and wait for active invocations to finish.
Rebuild the archive for the same application architecture, upload it to the
existing code-only function, and preview with dry-run enabled. Restore the
intended dry-run setting before resuming the schedule. If validation fails,
restore the previous reviewed archive and reconcile uncertain submissions against
OCI before re-invoking. Restoring the archive affects future invocations only.

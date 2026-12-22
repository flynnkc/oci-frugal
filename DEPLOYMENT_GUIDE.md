# Deploy Frugal to OCI Functions

Deploy Frugal as a code-only Go function using the OCI managed runtime `ol9`.
Start with an approved sandbox application in an OC1 region. You need permission
to create and invoke the function and an IAM administrator who can grant its
resource principal access to the resources in scope. [OCI code-only prerequisites](https://docs.oracle.com/en-us/iaas/Content/Functions/Tasks/functions-codeonly-creating.htm)

## 1. Build the archive

From the repository root, use Go 1.26.11 or newer, `make`, and `zip`. Select the
architecture shown on the **OCI Functions application** details page.

| Application architecture | Build command | Output |
| --- | --- | --- |
| ARM | `make function-archive FUNCTION_ARCH=arm64` | `bin/oci-frugal-function-arm64.zip` |
| x86 | `make function-archive FUNCTION_ARCH=amd64` | `bin/oci-frugal-function-amd64.zip` |
| Multi-architecture | `make function-archive FUNCTION_ARCH=multi` | `bin/oci-frugal-function-multi.zip` |

Single-architecture archives contain `func` at the root. The multi-architecture
archive contains both directory entries, `fn-arch-x86/` and `fn-arch-arm/`,
with a static Linux `func` executable in each. If OCI reports that the archive
must have per-architecture directories, build with `FUNCTION_ARCH=multi` and
upload `bin/oci-frugal-function-multi.zip`. Keep the archive and its checksum
with the reviewed Git revision for rollback.
[OCI Go archive requirements](https://docs.oracle.com/en-us/iaas/Content/Functions/Tasks/functions-codeonly-go.htm)

## 2. Create and configure the function

1. Open the Functions tab of the application in the OCI Console and choose
   **Create from archive**. Upload the ZIP for your application's architecture,
   choose runtime `ol9`, and name the function `oci-frugal`.
2. Set memory to **512 MB** for initial validation and the synchronous timeout to
   **300 seconds**. Set the detached timeout to **300 seconds** before scheduling.
3. Configure the function for the approved deployment scope.

| Setting | Configuration |
| --- | --- |
| `FRUGAL_DRY_RUN` | `true`. This is also the function default. |
| `FRUGAL_REGIONS` | Optional comma-separated list of distinct full OCI region names. When omitted, Frugal uses `FRUGAL_REGION` if set or discovers all ready subscribed regions. |
| `FRUGAL_TIMEZONE` | Schedule timezone. Defaults to `UTC`. Set an IANA timezone such as `America/New_York` for schedules defined in local time. |
| `FRUGAL_TAG_NAMESPACE` | Defined tag namespace. Defaults to `Schedule`. Set a custom name such as `SandboxSchedule` if the tag definitions use it. |
| `FRUGAL_ACTION_TYPE` | `all`, `on`, or `off`. |
| `FRUGAL_RATE` and `FRUGAL_BURST` | Regional API budget. Defaults are five HTTP attempts per second and a burst of ten. |

Authentication comes from the function resource principal. Configuration is read
from the environment. The invocation payload is ignored. See the [schedule tag
reference](README.md#schedule-tags) for the tag syntax.

## 3. Configure IAM

### Create the function's dynamic group

This group contains the Frugal function and authorizes its workload API calls.
For the schedule's permission to invoke Frugal, use the
[direct Resource Scheduler grant](#grant-resource-scheduler-invocation-permissions).

1. Copy the function OCID from its details page after creating it.
2. In the OCI Console, open **Identity & Security → Domains**, select the
   identity domain, then open **Dynamic groups → Create dynamic group**.
3. Name the group `frugal-function` and enter this rule, replacing the
   placeholder with the function OCID.

   ```text
   resource.id = '<function-ocid>'
   ```

4. Create the group and copy its OCID. If you recreate the function, update the
   rule to match its new OCID. Allow for IAM propagation before testing.
   [OCI resource principal setup](https://docs.oracle.com/en-us/iaas/Content/Functions/Tasks/functionsaccessingociresources.htm)

### Grant region discovery

If both region variables are unset, the function calls OCI Identity to list
the tenancy's region subscriptions and plans every subscription in the
`READY` state. Add this statement to a policy in the tenancy root for that
default. Replace the placeholder with the function's dynamic group OCID.
An explicit region selection skips the subscription lookup.
[OCI Identity policy reference](https://docs.oracle.com/en-us/iaas/Content/Identity/Reference/iampolicyreference.htm)

```text
Allow dynamic-group id <function-dynamic-group-ocid> to inspect tenancies in tenancy where request.operation = 'ListRegionSubscriptions'
```

### Create workload policies

In **Identity & Security → Policies**, create a policy in the approved
workload compartment or an ancestor. In the policy editor, paste the blocks
for the resource types you schedule. Replace `<function-dynamic-group-ocid>`
with the OCID from the previous step and `<workload-compartment-ocid>` with
the compartment containing the managed resources. Apply the statements in
each approved workload compartment. Include child compartments in your scope
review because OCI policy grants are inherited.

**For a live run, apply the full block for each enabled service.** Frugal
needs discovery and lifecycle reads as well as IAM authorization for the
power operations it submits when `FRUGAL_DRY_RUN=false`. For a read-only
preview, apply only the `inspect` and `read` statements for discovery and
lifecycle checks, and keep `FRUGAL_DRY_RUN=true`.

Resource Search uses service-resource permissions for visibility and needs
no separate grant. Compare preview results with the approved inventory.
Keep schedule-tag administration with approved operators.
[OCI Search policy reference](https://docs.oracle.com/en-us/iaas/Content/Identity/Reference/searchpolicyreference.htm)

#### Compute instances

```text
Allow dynamic-group id <function-dynamic-group-ocid> to read instances in compartment id <workload-compartment-ocid>
Allow dynamic-group id <function-dynamic-group-ocid> to use instances in compartment id <workload-compartment-ocid> where all {request.operation = 'InstanceAction', request.permission = 'INSTANCE_POWER_ACTIONS'}
```

[OCI IAM reference](https://docs.oracle.com/en-us/iaas/Content/Identity/policyreference/corepolicyreference_topic-Details_for_Verb__ResourceType_Combinations.htm)

#### Compute instance pools

```text
Allow dynamic-group id <function-dynamic-group-ocid> to read instance-pools in compartment id <workload-compartment-ocid>
Allow dynamic-group id <function-dynamic-group-ocid> to use instance-pools in compartment id <workload-compartment-ocid> where any {request.operation = 'StartInstancePool', request.operation = 'SoftstopInstancePool', request.operation = 'StopInstancePool'}
Allow dynamic-group id <function-dynamic-group-ocid> to use instances in compartment id <workload-compartment-ocid> where any {request.operation = 'StartInstancePool', request.operation = 'SoftstopInstancePool', request.operation = 'StopInstancePool'}
```

Apply the member-instance grant in the compartment that contains the pool members. Verify the chosen stop mode in the sandbox. [OCI IAM reference](https://docs.oracle.com/en-us/iaas/Content/Identity/policyreference/corepolicyreference_topic-Details_for_Verb__ResourceType_Combinations.htm)

#### Base Database VM systems

```text
Allow dynamic-group id <function-dynamic-group-ocid> to inspect db-systems in compartment id <workload-compartment-ocid>
Allow dynamic-group id <function-dynamic-group-ocid> to inspect db-nodes in compartment id <workload-compartment-ocid>
Allow dynamic-group id <function-dynamic-group-ocid> to manage db-nodes in compartment id <workload-compartment-ocid> where all {request.operation = 'DbNodeAction', request.permission = 'DB_NODE_POWER_ACTIONS'}
```

[OCI IAM reference](https://docs.oracle.com/en/cloud/paas/base-database/guide/policy-details.html)

#### Autonomous Database

```text
Allow dynamic-group id <function-dynamic-group-ocid> to read autonomous-databases in compartment id <workload-compartment-ocid>
Allow dynamic-group id <function-dynamic-group-ocid> to use autonomous-databases in compartment id <workload-compartment-ocid> where any {request.operation = 'StartAutonomousDatabase', request.operation = 'StopAutonomousDatabase'}
```

[OCI IAM reference](https://docs.oracle.com/en-us/iaas/autonomous-database-serverless/doc/autonomous-database-iam-policies.html)

#### Analytics

```text
Allow dynamic-group id <function-dynamic-group-ocid> to read analytics-instances in compartment id <workload-compartment-ocid>
Allow dynamic-group id <function-dynamic-group-ocid> to use analytics-instances in compartment id <workload-compartment-ocid> where any {request.operation = 'StartAnalyticsInstance', request.operation = 'StopAnalyticsInstance'}
```

[OCI IAM reference](https://docs.oracle.com/en-us/iaas/analytics-cloud/doc/permissions-manage-analytics-cloud-instances.html)

#### MySQL DB systems

```text
Allow dynamic-group id <function-dynamic-group-ocid> to read mysql-instances in compartment id <workload-compartment-ocid>
Allow dynamic-group id <function-dynamic-group-ocid> to use mysql-instances in compartment id <workload-compartment-ocid> where any {request.operation = 'StartDbSystem', request.operation = 'StopDbSystem'}
```

[OCI IAM reference](https://docs.oracle.com/en-us/iaas/mysql-database/doc/individual-resource-types.html)

#### HeatWave clusters

```text
Allow dynamic-group id <function-dynamic-group-ocid> to read mysql-heatwave in compartment id <workload-compartment-ocid>
Allow dynamic-group id <function-dynamic-group-ocid> to use mysql-heatwave in compartment id <workload-compartment-ocid> where any {request.operation = 'StartHeatWaveCluster', request.operation = 'StopHeatWaveCluster'}
```

Confirm Resource Search returns a compatible record before enabling independent HeatWave scheduling. [OCI IAM reference](https://docs.oracle.com/en-us/iaas/mysql-database/doc/individual-resource-types.html)

#### Data Science notebooks and model deployments

```text
Allow dynamic-group id <function-dynamic-group-ocid> to inspect data-science-notebook-sessions in compartment id <workload-compartment-ocid>
Allow dynamic-group id <function-dynamic-group-ocid> to read data-science-notebook-sessions in compartment id <workload-compartment-ocid> where request.operation = 'GetNotebookSession'
Allow dynamic-group id <function-dynamic-group-ocid> to use data-science-notebook-sessions in compartment id <workload-compartment-ocid> where any {request.operation = 'ActivateNotebookSession', request.operation = 'DeactivateNotebookSession'}
Allow dynamic-group id <function-dynamic-group-ocid> to read data-science-model-deployments in compartment id <workload-compartment-ocid>
Allow dynamic-group id <function-dynamic-group-ocid> to use data-science-model-deployments in compartment id <workload-compartment-ocid> where any {request.operation = 'ActivateModelDeployment', request.operation = 'DeactivateModelDeployment'}
```

Apply the statements for the resource type you schedule. If it uses a private endpoint, add the endpoint read permission for the relevant activate and deactivate operations in the endpoint compartment. [OCI IAM reference](https://docs.oracle.com/en-us/iaas/Content/data-science/using/policies.htm)

```text
Allow dynamic-group id <function-dynamic-group-ocid> to read data-science-private-endpoints in compartment id <endpoint-compartment-ocid> where any {request.operation = 'ActivateNotebookSession', request.operation = 'DeactivateNotebookSession', request.operation = 'ActivateModelDeployment', request.operation = 'DeactivateModelDeployment'}
```

#### PostgreSQL DB systems

```text
Allow dynamic-group id <function-dynamic-group-ocid> to read postgres-db-systems in compartment id <workload-compartment-ocid>
Allow dynamic-group id <function-dynamic-group-ocid> to manage postgres-db-systems in compartment id <workload-compartment-ocid> where any {request.operation = 'StartDbSystem', request.operation = 'StopDbSystem'}
```

Test this operation-scoped power grant on an approved sandbox DB system before scheduling. Oracle documents the APIs, but its IAM reference omits their permission mapping. [PostgreSQL start and stop APIs](https://docs.oracle.com/en-us/iaas/Content/postgresql/stop-start-db.htm) [OCI IAM reference](https://docs.oracle.com/en-us/iaas/Content/postgresql/policies.htm)

#### Integration

```text
Allow dynamic-group id <function-dynamic-group-ocid> to read integration-instance in compartment id <workload-compartment-ocid>
Allow dynamic-group id <function-dynamic-group-ocid> to use integration-instance in compartment id <workload-compartment-ocid> where any {request.operation = 'StartIntegrationInstance', request.operation = 'StopIntegrationInstance'}
```

[OCI IAM reference](https://docs.oracle.com/en/cloud/paas/integration-cloud/oracle-integration-oci/iam-policies-oracle-integration.html)

#### Container Instances

```text
Allow dynamic-group id <function-dynamic-group-ocid> to read compute-container-instances in compartment id <workload-compartment-ocid>
Allow dynamic-group id <function-dynamic-group-ocid> to inspect compute-containers in compartment id <workload-compartment-ocid>
Allow dynamic-group id <function-dynamic-group-ocid> to use compute-container-instances in compartment id <workload-compartment-ocid> where any {request.operation = 'StartContainerInstance', request.operation = 'StopContainerInstance'}
```

[OCI IAM reference](https://docs.oracle.com/en-us/iaas/Content/container-instances/permissions/policy-reference.htm)

#### GoldenGate

```text
Allow dynamic-group id <function-dynamic-group-ocid> to read goldengate-deployments in compartment id <workload-compartment-ocid>
Allow dynamic-group id <function-dynamic-group-ocid> to use goldengate-deployments in compartment id <workload-compartment-ocid> where any {request.operation = 'StartDeployment', request.operation = 'StopDeployment'}
```

[OCI IAM reference](https://docs.oracle.com/en/cloud/paas/goldengate-service/ocigg/oracle-cloud-infrastructure-goldengate-policies.html)

### Grant invocation access

Use the first statement if the deployment group needs to create and configure
the function. Use the second to let a reviewer invoke the specific function.
Replace the group and compartment placeholders with their OCIDs. Use the
function's OCID in the invocation condition.
[OCI Functions access controls](https://docs.oracle.com/en-us/iaas/Content/Functions/Tasks/functionsrestrictinguseraccess.htm)

```text
Allow group id <deployment-group-ocid> to manage functions-family in compartment id <function-compartment-ocid>
Allow group id <reviewer-group-ocid> to use fn-invocation in compartment id <function-compartment-ocid> where target.function.id = '<function-ocid>'
```

### Grant Resource Scheduler invocation permissions

If you use OCI Resource Scheduler, grant the schedule administrators permission
to create and manage the schedule. Apply the statement at the tenancy root.

```text
Allow group id <schedule-admin-group-ocid> to manage resource-schedule-family in tenancy
```

After creating the schedule, copy its OCID. To grant invocation directly to
that schedule, apply this policy with the schedule OCID, function compartment
OCID, and function OCID. The conditions restrict the grant to that schedule
and function. This grant requires only the schedule's resource principal.

```text
Allow any-user to use fn-invocation in compartment id <function-compartment-ocid> where all {request.principal.type = 'resourceschedule', request.principal.id = '<schedule-ocid>', target.function.id = '<function-ocid>'}
```

[Resource Scheduler IAM policy reference](https://docs.oracle.com/en-us/iaas/Content/resource-scheduler/tasks/listing-schedules.htm)
[OCI function invocation policies](https://docs.oracle.com/en-us/iaas/Content/Functions/Tasks/functionsrestrictinguseraccess.htm)

### Create policies with the OCI CLI

Create the function's dynamic group first. Pass its name in the default
identity domain, such as `frugal-function`, or qualify it for another domain,
such as `Operations/frugal-function`. The helper also accepts a dynamic group
OCID. It generates grants for all supported workload types when you omit the
service list. Append specific service names, such as `compute base-database`,
to limit the grants. The helper requires `jq` for preview and uses the OCI CLI
in the tenancy's home region for creation. [OCI IAM policy subjects](https://docs.oracle.com/en-us/iaas/Content/Identity/policysyntax/subject.htm)
If `OCI_CLI_PROFILE` selects a session-token profile, add `--auth security_token`
before `workload`, or set `OCI_CLI_AUTH=security_token` for both deployment
helpers. [OCI CLI token-based authentication](https://docs.oracle.com/en-us/iaas/Content/API/SDKDocs/clitoken.htm)

```sh
export OCI_CLI_PROFILE='your-oci-profile'
export OCI_CLI_REGION='your-tenancy-home-region'
tenancy_ocid='<tenancy-ocid>'
workload_compartment_ocid='<workload-compartment-ocid>'
function_group='frugal-function'

sh scripts/deploy-policies.sh workload \
    "$tenancy_ocid" "$workload_compartment_ocid" frugal-workload "$function_group"
sh scripts/deploy-policies.sh --apply workload \
    "$tenancy_ocid" "$workload_compartment_ocid" frugal-workload "$function_group"
```

The first command previews the policy JSON locally. The second attaches it
at the tenancy root and waits for it to become active. The helper prints the
attachment OCID and reports whether it created or reused the policy. In
**Identity & Security → Policies**, select the tenancy root to find the
workload policy by name. The region subscription grant applies to the tenancy.
Workload grants apply in the specified compartment and its descendants. Use
a unique policy name when repeating the command for another workload compartment.

For tenancy-wide workload access, pass `"$tenancy_ocid"` in both OCID positions.
This generates `in tenancy` statements for the selected workload types.
Use a compartment OCID in the second position to limit the workload scope.
[OCI IAM policy locations](https://docs.oracle.com/en-us/iaas/Content/Identity/policysyntax/location.htm)

Add `--read-only` before `workload` for read-only IAM grants, or
`--skip-region-discovery` when the function uses an explicit region selection.
For pool members or Data Science private endpoints in another compartment,
use `--pool-member-compartment` or `--endpoint-compartment` with that OCID.
Run `sh scripts/deploy-policies.sh --help` for all service names. For deployment
operator and invocation permissions, use the policy statements under
[Grant invocation access](#grant-invocation-access).

Reruns reuse an identical active policy. If an existing policy with the same
name has different statements, review and edit it in OCI before rerunning.

### Create the schedule namespace and keys

Use a profile that can manage tag namespaces in the chosen compartment.
The helper previews locally with `jq` and uses the OCI CLI in the tenancy's
home region for `--apply`. Pass the same namespace name configured in
`FRUGAL_TAG_NAMESPACE`. Omit the key arguments to create all supported
schedule keys. Omit the namespace as well to use `Schedule`.
For a session-token profile, add `--auth security_token` before the compartment
OCID or set `OCI_CLI_AUTH=security_token`.

```sh
tag_compartment_ocid='<tag-namespace-compartment-ocid>'

sh scripts/deploy-schedule-tags.sh "$tag_compartment_ocid" SandboxSchedule AnyDay WeekDay Weekend
sh scripts/deploy-schedule-tags.sh --apply "$tag_compartment_ocid" SandboxSchedule AnyDay WeekDay Weekend
```

The helper reuses active definitions with matching names and creates missing
keys as text-valued defined tags. If a run stops partway through, rerun the
command to create the remaining keys. Apply schedule values to approved
resources separately using the [schedule tag syntax](README.md#schedule-tags).
[OCI tag namespace permissions](https://docs.oracle.com/en-us/iaas/Content/Security/Reference/tagging_security.htm)

## 4. Preview and measure

Invoke the function synchronously with dry-run enabled. If your Fn context is
configured for the sandbox, use the following command with the application name.

```sh
fn invoke 'your-sandbox-application' oci-frugal < /dev/null
```

Confirm that the JSON reports `"phase":"dry_run"` and `"exit_code":0`. Use the
summary, resource decisions and planned operations to compare with the approved
inventory. Check the body even when the invocation transport succeeds. A dry run
authenticates and reads OCI resources. [OCI invocation options](https://docs.oracle.com/en-us/iaas/Content/Functions/Tasks/functionsinvokingfunctions.htm)

Measure end-to-end time for cold and warm runs at peak scope. Dry runs measure
discovery and planning. For the authorized sandbox write test, apply the full
workload policy blocks, set `FRUGAL_DRY_RUN=false`, and invoke the function
against the approved scope. Verify that intended power requests are accepted,
the resources reach their expected final states, and IAM denies out-of-scope
power operations. Restore dry-run mode until you are ready for scheduled writes.
A full run finishes when the report is returned after submission. OCI resource
transitions can continue afterward.
Frugal caps work at 275 seconds and blocks writes when its execution estimate
exceeds the remaining time. See [timing and recovery](docs/OPERATIONS.md#oci-functions)
for the acceptance checks.

## 5. Schedule and update

### Create an hourly schedule

Keep `FRUGAL_DRY_RUN=true` and confirm the function's detached invocation
timeout is 300 seconds. Apply the [schedule administrator grant](#grant-resource-scheduler-invocation-permissions)
before creating the schedule.

1. In the OCI Console, select the function's region. Open **Governance &
   Administration → Resource Scheduler → Schedules** and choose **Create schedule**.
2. Name the schedule `oci-frugal-hourly`, select its compartment, and choose
   **Start** as the action. For a function target, this action invokes the function.
3. Use **Static** resource selection. Filter by the function's compartment and
   the **Function** resource type (shown as **FunctionsFunction** in some views).
   Select only the deployed `oci-frugal` function. If **Apply parameters** appears,
   leave the body unset. Frugal reads its configuration from the environment.
4. On the **Schedule** page, choose **Form interface**, set **Interval** to
   **Hourly**, and set **Repeat every** to **1**. Choose a future start date and
   time that allows for IAM setup and propagation. For runs at five minutes past
   each UTC hour, choose a start time such as **13:05** in UTC. Leave the end date
   blank for an ongoing schedule.
5. Review the action, selected function, and recurrence, then choose
   **Create schedule**. Open the new schedule and copy its OCID. Apply the
   [direct scheduler invocation policy](#grant-resource-scheduler-invocation-permissions)
   using that OCID.

Resource Scheduler fires on the configured cadence. Frugal uses
`FRUGAL_TIMEZONE` to select the schedule tag and hour for each invocation.
[OCI Resource Scheduler setup](https://docs.oracle.com/en-us/iaas/Content/resource-scheduler/tasks/create-manage.htm)
[OCI function scheduling](https://docs.oracle.com/en-us/iaas/Content/Functions/Tasks/functionsscheduling.htm)

### Verify and enable scheduled writes

Scheduled invocations run in detached mode. Enable OCI Functions logging for the
application and restrict access to the logs. You can also configure success
and failure destinations for OCI invocation status records.
[OCI detached invocation configuration](https://docs.oracle.com/en-us/iaas/Content/Functions/Tasks/functionsinvokingfunctions.htm)

Check the schedule's next run time. After the first scheduled invocation, find
Frugal's **Run finished** log entry and confirm `phase=dry_run` and `exit_code=0`.
Compare the scheduling decisions in the logs with the approved scope. Alert on
missing runs, platform errors, nonzero `exit_code` values, and uncertain
submissions. Use the synchronous preview in step 4 when you need the full JSON
report.

Set `FRUGAL_DRY_RUN=false` to enable scheduled writes after the sandbox passes
the timing and write checks. Keep scheduled and manual invocations serialized.

### Update a scheduled function

For an update, pause the schedule and wait for active invocations to finish.
Rebuild the archive for the same application architecture, upload it to the
existing code-only function, and preview with dry-run enabled. Restore the
intended dry-run setting before resuming the schedule. If validation fails,
restore the previous reviewed archive and reconcile uncertain submissions against
OCI before re-invoking. Restoring the archive affects future invocations only.

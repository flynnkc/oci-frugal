# Resource support and scheduling

All resource kinds use the existing hourly schedule syntax, timezone, action
filters, dry-run mode, regional request budget, run deadline and JSON reporting.
Planning is read-only. Execution rechecks state, skips already satisfied actions,
rejects transitional/unknown states and records accepted submissions separately
from completion. This CLI does not wait for asynchronous power operations to finish.

## Discovery and resource types

| Service | Report/search resource type | Stable on / off states |
| --- | --- | --- |
| Compute | Instance | RUNNING / STOPPED |
| Compute pools | InstancePool | RUNNING / STOPPED |
| Base Database | DbSystem (plans DbNode operations) | AVAILABLE / STOPPED for each node |
| Autonomous Database | AutonomousDatabase | AVAILABLE / STOPPED |
| Analytics | AnalyticsInstance | ACTIVE / INACTIVE |
| MySQL | MysqlDbSystem | ACTIVE / INACTIVE |
| HeatWave | MysqlHeatWaveCluster (requires compatible Search record) | ACTIVE / INACTIVE |
| Data Science notebooks | DataScienceNotebookSession | ACTIVE / INACTIVE |
| Data Science model deployments | DataScienceModelDeployment | ACTIVE / INACTIVE |
| PostgreSQL | PostgresqlDbSystem | ACTIVE / INACTIVE (also accepts STOPPED) |
| Integration | IntegrationInstance | ACTIVE / INACTIVE |
| Container Instances | ContainerInstance | ACTIVE / INACTIVE |
| GoldenGate | GoldenGateDeployment | ACTIVE / INACTIVE |

The added adapters match resource type names without case sensitivity. Existing
Compute, Base Database and Analytics report names retain their original spelling.
The Base Database adapter's existing VM-only scope is unchanged.

All resource inventory uses the same `query all resources` request, standard
Search pagination and local supported-type filtering. Unrelated resource types
are ignored. Results are deduplicated by resource type and OCID, preserving distinct
targets that share an identifier. Search failures block writes through the existing
planning barrier. Service-specific reads still validate lifecycle state and, for
Base Database, enumerate the DB nodes needed for an operation.

There are no fallback ListDbSystems/ListCompartments discovery calls, synthetic
resources or service-specific tag namespaces. Visibility depends on the principal's
permissions and OCI's Search indexing. If OCI does not return a supported resource,
Frugal does not discover or schedule it. No live inventory completeness claim is
made by the local tests. See Oracle's
[Search resource catalog](https://docs.oracle.com/en-us/iaas/Content/Search/Concepts/queryoverview.htm).
The table lists adapter identifiers; it does not assert that OCI Search currently
indexes every type with those names.

## MySQL and HeatWave Search availability

MySQL and HeatWave use the same discovery contract as every other service: a
Search record with a supported resource type, identifier and normal defined tags
under `Schedule` (or `-tag`). No extra compartment-listing IAM permission is needed.
Missing Search support is treated as an OCI service gap, without a CLI workaround.

The HeatWave power API addresses the cluster by its parent DB system OCID. The
retained adapter therefore requires a Search identifier compatible with that API.
Until OCI exposes a compatible record, independent HeatWave scheduling is not
available through the CLI. Frugal does not create a child record from a MySQL
parent, remap tags from `ScheduleHeatWave`, or infer future OCI Search identifiers.
When OCI exposes an independent HeatWave OCID, its mapping to the power API's parent
DB system ID will need verification.

MySQL DB shutdown uses FAST mode. `-shutdown soft|hard` controls Compute instances
and native Compute pool operations, with soft as the default. No capacity, shape
or cluster-size changes are submitted when starting any service.

Platform engineers choose parent/child schedules, tag inheritance, pool/member
schedules and startup order. Frugal does not arbitrate those choices, infer savings,
or add cost-based eligibility checks to the new adapters. Different resources can
execute concurrently. Operators must arrange dependencies outside this invocation.

## SDK, permissions and verification

PostgreSQL start/stop requires the SDK update to v65.120.0, which raises this
repository's minimum Go version to 1.25. CI reads its version from go.mod.

The principal needs discovery/read permissions and the corresponding service
start/stop or activate/deactivate permissions. New adapters do not provision tags,
override GoldenGate resource locks, terminate resources or add blanket retries.
Review service-specific IAM and API availability for your region and principal.

The regression suite uses mocked HTTP dispatch with synthetic credentials. It
checks SDK paths, verbs, request bodies, IDs, regional routing, request-budget
participation, lifecycle rechecks, no-ops, failures and cancellation for every new
adapter. Sandbox validation of each adopted service remains an operator activity.

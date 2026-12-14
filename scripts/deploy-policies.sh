#!/bin/sh
set -eu

usage() {
    cat <<'EOF'
Usage:
  sh scripts/deploy-policies.sh [options] workload <tenancy-ocid> <workload-scope-ocid> <policy-name> <function-dynamic-group-ocid> [service ...]
  sh scripts/deploy-policies.sh [--apply] [--auth MODE] deployer <function-compartment-ocid> <policy-name> <group-ocid>
  sh scripts/deploy-policies.sh [--apply] [--auth MODE] invoker <function-compartment-ocid> <policy-name> <group-or-dynamic-group-ocid> <function-ocid>
  sh scripts/deploy-policies.sh [--apply] [--auth MODE] schedule-admin <tenancy-ocid> <policy-name> <group-ocid>

Options before any command:
  --apply                         Create the policy in OCI. Default is a local JSON preview.
  --auth MODE                     OCI CLI authentication mode, such as security_token.

Workload options:
  --read-only                     Include only discovery and lifecycle reads.
  --skip-region-discovery         Omit the region-subscription grant for explicitly scoped runs.
  --pool-member-compartment OCID   Grant instance pool member access in this compartment.
  --endpoint-compartment OCID      Grant selected Data Science resources private endpoint access.

Workload scope accepts a compartment OCID or the same tenancy OCID for tenancy-wide access.

Services (defaults to all listed services):
  compute compute-pools base-database autonomous-database analytics mysql heatwave
  data-science-notebooks data-science-models postgresql integration container-instances goldengate
EOF
}

fail() {
    printf '%s\n' "$*" >&2
    exit 1
}

check_ocid() {
    case "$2" in
        *[!a-zA-Z0-9._-]*) fail "Invalid $1 OCID: $2" ;;
        "ocid1.$1."?*) ;;
        *) fail "Expected a $1 OCID, got: $2" ;;
    esac
}

grant() {
    if [ "$2" = "$policy_compartment" ]; then
        location=tenancy
    else
        location="compartment id $2"
    fi
    printf 'Allow dynamic-group id %s to %s in %s%s\n' "$principal" "$1" "$location" "${3:-}"
}

power() {
    if [ "$read_only" = false ]; then
        grant "$@"
    fi
}

grant_endpoint() {
    if [ "$read_only" = false ] && [ -n "$endpoint_compartment" ]; then
        grant "read data-science-private-endpoints" "$endpoint_compartment" \
            " where any {request.operation = 'Activate$1', request.operation = 'Deactivate$1'}"
    fi
}

workload_statements() {
    if [ "$region_discovery" = true ]; then
        printf "Allow dynamic-group id %s to inspect tenancies in tenancy where request.operation = 'ListRegionSubscriptions'\n" "$principal"
    fi
    for service do
        case "$service" in
            compute)
                grant "read instances" "$workload_compartment"
                power "use instances" "$workload_compartment" " where all {request.operation = 'InstanceAction', request.permission = 'INSTANCE_POWER_ACTIONS'}"
                ;;
            compute-pools)
                grant "read instance-pools" "$workload_compartment"
                power "use instance-pools" "$workload_compartment" " where any {request.operation = 'StartInstancePool', request.operation = 'SoftstopInstancePool', request.operation = 'StopInstancePool'}"
                power "use instances" "$member_compartment" " where any {request.operation = 'StartInstancePool', request.operation = 'SoftstopInstancePool', request.operation = 'StopInstancePool'}"
                ;;
            base-database)
                grant "inspect db-systems" "$workload_compartment"
                grant "inspect db-nodes" "$workload_compartment"
                power "manage db-nodes" "$workload_compartment" " where all {request.operation = 'DbNodeAction', request.permission = 'DB_NODE_POWER_ACTIONS'}"
                ;;
            autonomous-database)
                grant "read autonomous-databases" "$workload_compartment"
                power "use autonomous-databases" "$workload_compartment" " where any {request.operation = 'StartAutonomousDatabase', request.operation = 'StopAutonomousDatabase'}"
                ;;
            analytics)
                grant "read analytics-instances" "$workload_compartment"
                power "use analytics-instances" "$workload_compartment" " where any {request.operation = 'StartAnalyticsInstance', request.operation = 'StopAnalyticsInstance'}"
                ;;
            mysql)
                grant "read mysql-instances" "$workload_compartment"
                power "use mysql-instances" "$workload_compartment" " where any {request.operation = 'StartDbSystem', request.operation = 'StopDbSystem'}"
                ;;
            heatwave)
                grant "read mysql-heatwave" "$workload_compartment"
                power "use mysql-heatwave" "$workload_compartment" " where any {request.operation = 'StartHeatWaveCluster', request.operation = 'StopHeatWaveCluster'}"
                ;;
            data-science-notebooks)
                grant "inspect data-science-notebook-sessions" "$workload_compartment"
                grant "read data-science-notebook-sessions" "$workload_compartment" " where request.operation = 'GetNotebookSession'"
                power "use data-science-notebook-sessions" "$workload_compartment" " where any {request.operation = 'ActivateNotebookSession', request.operation = 'DeactivateNotebookSession'}"
                grant_endpoint NotebookSession
                ;;
            data-science-models)
                grant "read data-science-model-deployments" "$workload_compartment"
                power "use data-science-model-deployments" "$workload_compartment" " where any {request.operation = 'ActivateModelDeployment', request.operation = 'DeactivateModelDeployment'}"
                grant_endpoint ModelDeployment
                ;;
            postgresql)
                grant "read postgres-db-systems" "$workload_compartment"
                power "manage postgres-db-systems" "$workload_compartment" " where any {request.operation = 'StartDbSystem', request.operation = 'StopDbSystem'}"
                ;;
            integration)
                grant "read integration-instance" "$workload_compartment"
                power "use integration-instance" "$workload_compartment" " where any {request.operation = 'StartIntegrationInstance', request.operation = 'StopIntegrationInstance'}"
                ;;
            container-instances)
                grant "read compute-container-instances" "$workload_compartment"
                grant "inspect compute-containers" "$workload_compartment"
                power "use compute-container-instances" "$workload_compartment" " where any {request.operation = 'StartContainerInstance', request.operation = 'StopContainerInstance'}"
                ;;
            goldengate)
                grant "read goldengate-deployments" "$workload_compartment"
                power "use goldengate-deployments" "$workload_compartment" " where any {request.operation = 'StartDeployment', request.operation = 'StopDeployment'}"
                ;;
            *) fail "Unsupported workload service: $service" ;;
        esac
    done
}

apply=false
read_only=false
region_discovery=true
member_compartment=
endpoint_compartment=
while [ "$#" -gt 0 ]; do
    case "$1" in
        -h|--help) usage; exit 0 ;;
        --apply) apply=true ;;
        --auth)
            case ${2:-} in
                ''|-*) fail "Provide an OCI CLI authentication mode for --auth." ;;
            esac
            export OCI_CLI_AUTH="$2"
            shift
            ;;
        --read-only) read_only=true ;;
        --skip-region-discovery) region_discovery=false ;;
        --pool-member-compartment|--endpoint-compartment)
            [ "$#" -ge 2 ] || fail "Provide a compartment OCID for $1."
            check_ocid compartment "$2"
            if [ "$1" = --pool-member-compartment ]; then
                member_compartment=$2
            else
                endpoint_compartment=$2
            fi
            shift
            ;;
        -*) fail "Unknown option: $1" ;;
        *) break ;;
    esac
    shift
done

if [ "$#" -lt 4 ]; then
    usage >&2
    exit 2
fi

mode=$1
shift
if [ "$mode" != workload ] && {
    [ "$read_only" = true ] || [ "$region_discovery" = false ] ||
        [ -n "$member_compartment" ] || [ -n "$endpoint_compartment" ]
}; then
    fail "Workload options require the workload command."
fi

policy_compartment=$1
case "$mode" in
    workload)
        [ "$#" -ge 4 ] || fail "Provide the workload policy arguments. See --help."
        check_ocid tenancy "$policy_compartment"
        workload_compartment=$2
        case "$workload_compartment" in
            "$policy_compartment") ;;
            ocid1.tenancy.*) fail "For tenancy-wide workload access, pass the same tenancy OCID in both positions." ;;
            *) check_ocid compartment "$workload_compartment" ;;
        esac
        member_compartment=${member_compartment:-$workload_compartment}
        policy_name=$3
        principal=$4
        check_ocid dynamicgroup "$principal"
        shift 4
        if [ "$#" -eq 0 ]; then
            set -- compute compute-pools base-database autonomous-database analytics mysql heatwave \
                data-science-notebooks data-science-models postgresql integration container-instances goldengate
        fi
        policy_lines=$(workload_statements "$@")
        ;;
    deployer|schedule-admin)
        [ "$#" -eq 3 ] || fail "See --help for $mode arguments."
        policy_name=$2
        check_ocid group "$3"
        if [ "$mode" = deployer ]; then
            check_ocid compartment "$policy_compartment"
            policy_lines="Allow group id $3 to manage functions-family in compartment id $policy_compartment"
        else
            check_ocid tenancy "$policy_compartment"
            policy_lines="Allow group id $3 to manage resource-schedule-family in tenancy"
        fi
        ;;
    invoker)
        [ "$#" -eq 4 ] || fail "See --help for invoker arguments."
        check_ocid compartment "$policy_compartment"
        policy_name=$2
        case "$3" in
            ocid1.dynamicgroup.*) principal_type=dynamic-group; check_ocid dynamicgroup "$3" ;;
            *) principal_type=group; check_ocid group "$3" ;;
        esac
        check_ocid fnfunc "$4"
        policy_lines="Allow $principal_type id $3 to use fn-invocation in compartment id $policy_compartment where target.function.id = '$4'"
        ;;
    *) fail "Unknown policy type: $mode. See --help." ;;
esac
[ -n "$policy_name" ] || fail "Provide a policy name."
command -v jq >/dev/null 2>&1 || fail "Install jq to prepare the policy JSON."
statements=$(printf '%s\n' "$policy_lines" | jq -Rces 'split("\n") | map(select(length > 0)) | unique')

description="OCI Frugal deployment policy"
if [ "$apply" = false ]; then
    printf 'Previewing policy "%s". Add --apply to create it in OCI.\n' "$policy_name" >&2
    jq -n --arg compartmentId "$policy_compartment" --arg name "$policy_name" \
        --arg description "$description" --argjson statements "$statements" \
        '{compartmentId: $compartmentId, name: $name, description: $description, statements: $statements}'
    exit 0
fi

command -v oci >/dev/null 2>&1 || fail "Install and configure the OCI CLI to apply the policy."
printf 'Checking for policy "%s" in %s.\n' "$policy_name" "$policy_compartment" >&2
if existing=$(oci iam policy list --compartment-id "$policy_compartment" \
    --name="$policy_name" --all --output json --query '{data: data || `[]`}'); then
    # OCI CLI can print nothing for a successful list with no matches.
    existing=${existing:-'{"data":[]}'}
else
    status=$?
    printf 'OCI policy lookup failed for "%s" (exit %s).\n' "$policy_name" "$status" >&2
    exit "$status"
fi

existing_count=$(printf '%s\n' "$existing" | jq -er '
    .data | if type == "array" then length else error("Expected a policy list from OCI.") end
') || fail "Could not read the policy list for $policy_name."
if [ "$existing_count" -gt 0 ]; then
    if printf '%s\n' "$existing" | jq -e --argjson statements "$statements" '
        .data | length == 1 and (.[0] |
            ."lifecycle-state" == "ACTIVE" and (.statements | sort) == ($statements | sort))
    ' >/dev/null; then
        printf 'Reusing active policy "%s" in %s.\n' "$policy_name" "$policy_compartment" >&2
        printf '%s\n' "$existing" | jq '.data[0]'
        exit 0
    fi
    fail "Policy $policy_name already exists with different statements or is not active. Review it in OCI before retrying."
fi

printf 'Creating policy "%s" in %s and waiting for ACTIVE.\n' "$policy_name" "$policy_compartment" >&2
if created=$(oci iam policy create --compartment-id "$policy_compartment" \
    --name="$policy_name" --description "$description" --statements "$statements" \
    --wait-for-state ACTIVE --max-wait-seconds 120 --no-retry --output json --query '@'); then
    policy_id=$(printf '%s\n' "$created" | jq -er '
        .data | select(."lifecycle-state" == "ACTIVE") | .id | select(type == "string" and length > 0)
    ') || fail "OCI did not return an active policy OCID for $policy_name. Check the policy in OCI before retrying."
    printf 'Created active policy "%s" (%s) in %s.\n' "$policy_name" "$policy_id" "$policy_compartment" >&2
    printf '%s\n' "$created"
else
    status=$?
    printf 'OCI could not confirm creation of "%s" (exit %s). Check the policy in %s before retrying.\n' \
        "$policy_name" "$status" "$policy_compartment" >&2
    if [ -n "$created" ]; then
        printf '%s\n' "$created"
    fi
    exit "$status"
fi

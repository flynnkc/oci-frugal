#!/bin/sh
set -eu

usage() {
    cat <<'EOF'
Usage: sh scripts/deploy-schedule-tags.sh [--apply] [--auth MODE] <compartment-ocid> [namespace [key ...]]

Defaults to the Schedule namespace and all supported schedule keys. Specify
individual keys after the namespace to create a subset. Use the exact casing
from the schedule tag reference.

Preview as JSON by default. Use --apply with the OCI CLI configured for the
tenancy's home region to create the namespace and any missing key definitions.
Use --auth security_token to authenticate with an OCI CLI session profile.
EOF
}

fail() {
    printf '%s\n' "$*" >&2
    exit 1
}

apply=false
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
        -*) fail "Unknown option: $1" ;;
        *) break ;;
    esac
    shift
done
if [ "$#" -eq 0 ]; then
    usage >&2
    exit 2
fi

compartment=$1
shift
case "$compartment" in
    ocid1.compartment.*|ocid1.tenancy.*) ;;
    *) fail "Provide the compartment or tenancy OCID for the schedule namespace." ;;
esac

namespace=${1-Schedule}
if [ "$#" -gt 0 ]; then
    shift
fi
command -v jq >/dev/null 2>&1 || fail "Install jq to prepare the schedule tag definitions."
jq -en --arg namespace "$namespace" '
    $namespace | test("^[!-~]+$") and (contains(".") | not)
' >/dev/null || fail "Use a namespace name with printable ASCII characters and no spaces or periods."

keys=$(jq -cne --args '
    ["Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday", "Sunday"] as $days
    | (["AnyDay", "WeekDay", "Weekend", "DayOfMonth"] + $days
        + [$days[] as $day | range(1; 6) | $day + tostring]) as $supported
    | $ARGS.positional as $requested
    | ($requested - $supported) as $invalid
    | if ($invalid | length) > 0 then error("Unsupported schedule keys: " + ($invalid | join(", ")))
      elif ($requested | length) == 0 then $supported
      else [$supported[] | select(. as $key | $requested | index($key))]
      end
' -- "$@")

if [ "$apply" = false ]; then
    jq -n --arg compartmentId "$compartment" --arg namespace "$namespace" \
        --argjson keys "$keys" '{compartmentId: $compartmentId, namespace: $namespace, keys: $keys}'
    exit 0
fi

command -v oci >/dev/null 2>&1 || fail "Install and configure the OCI CLI to deploy schedule tag definitions."
namespaces=$(oci iam tag-namespace list --compartment-id "$compartment" --all --output json)
namespace_id=$(printf '%s\n' "$namespaces" | jq -er --arg name "$namespace" '
    if (.data | type) != "array" then error("Expected a namespace list from OCI.") else .data end
    | map(select((.name | ascii_downcase) == ($name | ascii_downcase))) as $matches
    | if ($matches | length) == 0 then ""
      elif ($matches | length) == 1 and ($matches[0] |
          .name == $name and ."lifecycle-state" == "ACTIVE" and ."is-retired" != true
          and (.id | type == "string" and length > 0))
      then $matches[0].id
      else error("Namespace conflict for " + $name + ". Check its casing and lifecycle state in OCI.")
      end
')

if [ -z "$namespace_id" ]; then
    created=$(oci iam tag-namespace create --compartment-id "$compartment" \
        --name="$namespace" --description "Power schedule tags for OCI Frugal" \
        --wait-for-state ACTIVE --max-wait-seconds 120 --no-retry --output json)
    namespace_id=$(printf '%s\n' "$created" | jq -er '.data.id | select(type == "string" and length > 0)')
fi

tags=$(oci iam tag list --tag-namespace-id "$namespace_id" --all --output json)
missing=$(printf '%s\n' "$tags" | jq -cer --argjson keys "$keys" '
    (if (.data | type) != "array" then error("Expected a tag key list from OCI.") else .data end) as $tags
    | [$keys[] as $key
        | [$tags[] | select((.name | ascii_downcase) == ($key | ascii_downcase))] as $matches
        | if ($matches | length) == 0 then $key
          elif ($matches | length) == 1 and ($matches[0] |
              .name == $key and ."lifecycle-state" == "ACTIVE" and ."is-retired" != true)
          then empty
          else error("Tag key conflict for " + $key + ". Check its casing and lifecycle state in OCI.")
          end]
')

missing_lines=$(printf '%s\n' "$missing" | jq -r '.[]')
if [ -n "$missing_lines" ]; then
    while IFS= read -r key; do
        oci iam tag create --tag-namespace-id "$namespace_id" --name="$key" \
            --description "OCI Frugal power schedule for $key" \
            --wait-for-state ACTIVE --max-wait-seconds 120 --no-retry --output json >/dev/null
    done <<EOF
$missing_lines
EOF
fi

jq -n --arg namespaceId "$namespace_id" --arg namespace "$namespace" \
    --argjson keys "$keys" --argjson createdKeys "$missing" \
    '{namespaceId: $namespaceId, namespace: $namespace, keys: $keys, createdKeys: $createdKeys}'

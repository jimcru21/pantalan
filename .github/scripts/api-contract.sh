#!/usr/bin/env bash
set -euo pipefail

# Run from the repository root. CI passes a tag only for release builds.
spec=docs/openapi-v1.json
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
GOBIN="$work" go install github.com/oasdiff/oasdiff@v1.46.0

validate() {
  "$work/oasdiff" validate --allow-external-refs=false --fail-on WARN "$1"
}

compare() {
  local changed
  "$work/oasdiff" breaking --allow-external-refs=false --fail-on WARN \
    --severity-levels .github/api-compatibility-levels.txt "$1" "$2" || return

  # OpenAPI's text/event-stream schema cannot describe the names and payloads
  # inside the stream. Preserve existing wire events; clients ignore new ones.
  changed=$(jq -r -s '
    def shape: walk(if type == "object" then del(.description) else . end);
    .[1] as $next | .[0].paths | to_entries[] as $path |
    $path.value | to_entries[] | select(.value | type == "object") as $op |
    ($op.value["x-sse-events"] // {} | to_entries[]) as $event |
    select(($event.value | shape) != ($next.paths[$path.key][$op.key]["x-sse-events"][$event.key] | shape)) |
    "\($op.key | ascii_upcase) \($path.key): changed or removed SSE event \($event.key)"
  ' "$1" "$2") || return
  if [[ -n $changed ]]; then
    printf '%s\n' "$changed" >&2
    return 1
  fi
}

# Protect against a rule/config upgrade that quietly stops rejecting breaks
# or starts rejecting additions that v1 explicitly allows.
check_comparison() {
  cat > "$work/base.json" <<'JSON'
{
  "openapi":"3.0.3", "info":{"title":"Contract check","version":"1"},
  "paths":{"/example":{"get":{
    "parameters":[{"in":"query","name":"limit","schema":{"type":"integer","default":10}}],
    "responses":{"200":{"description":"Success","content":{"application/json":{"schema":{
      "type":"object","required":["state"],"properties":{"state":{"type":"string","enum":["ready"]}}
    }}}},"409":{"description":"Conflict"}},
    "x-sse-events":{"done":{"data":{"type":"string","enum":["ready"]}}}
  }}}
}
JSON
  local op='.paths["/example"].get' expr
  validate "$work/base.json"
  jq "$op.parameters += [{in:\"query\",name:\"page\",schema:{type:\"integer\",default:1}}] |
      $op.responses[\"200\"].content[\"application/json\"].schema.properties.next = {type:\"string\"} |
      $op[\"x-sse-events\"].heartbeat = {data:{type:\"string\"}}" \
    "$work/base.json" > "$work/compatible.json"
  validate "$work/compatible.json"
  compare "$work/base.json" "$work/compatible.json"
  for expr in '.paths = {}' "del($op.responses[\"409\"])" \
    "$op.parameters[0].required = true" "$op.parameters[0].schema.default = 20" \
    "$op[\"x-sse-events\"].done.data.enum += [\"failed\"]" \
    "$op.responses[\"200\"].content[\"application/json\"].schema.properties.state.enum += [\"failed\"]"; do
    jq "$expr" "$work/base.json" > "$work/breaking.json"
    if compare "$work/base.json" "$work/breaking.json"; then
      echo "Compatibility check accepted a breaking change: $expr" >&2
      return 1
    else
      # 1 is a reported break; parser/tool failures must not pass this test.
      [[ $? == 1 ]] || return 1
    fi
  done
}

compare_published() {
  local tag=$1 baseline
  if [[ $tag == v0.* ]]; then
    echo 'v0.x Releases are not subject to v1 compatibility'
    return
  fi
  # GitHub orders its result by creation, not publication, and a patch on an
  # older release line can publish after a higher version.
  baseline=$(gh api --paginate --slurp 'repos/{owner}/{repo}/releases?per_page=100' |
    jq -r '[.[][] | select(.draft == false and .prerelease == false and
      (.tag_name | test("^v1\\.[0-9]+\\.[0-9]+$")))] |
      sort_by(.published_at, .id) | last | .tag_name // ""')
  if [[ -z $baseline ]]; then
    # An unpublished v1.0.0 tag must not prevent PRs from repairing its gate.
    # After publication the maintainer-set marker persists independently of
    # any Release or tag, so loss of both cannot silently reset the baseline.
    if [[ $tag != v1.0.0 && ( ${PANTALAN_API_V1_REQUIRED:-} == true || $tag == v1.* ) ]]; then
      echo 'Required published stable v1 Automation API baseline is unavailable' >&2
      return 1
    fi
    echo 'No stable v1 Release has been published; validating the initial contract'
    return
  fi
  echo "Comparing against published $baseline/openapi-v1.json"
  gh release download "$baseline" --pattern openapi-v1.json --dir "$work"
  test -s "$work/openapi-v1.json"
  validate "$work/openapi-v1.json"
  compare "$work/openapi-v1.json" "$spec"
}

if [[ ${1:-} == --publish ]]; then
  [[ $# == 3 && $2 == v1.* && ${PANTALAN_API_V1_REQUIRED:-} == true ]] || {
    echo 'Publishing a v1 contract requires PANTALAN_API_V1_REQUIRED=true' >&2
    exit 1
  }
  spec=$3
  validate "$spec"
  compare_published "$2"
  exit 0
fi

validate "$spec"
check_comparison
case $# in
  0) ;; # offline check
  1) compare_published "$1" ;;
  *) echo 'Usage: api-contract.sh [release-tag (empty on pull requests)]' >&2; exit 2 ;;
esac

# Print token-accessible exclusions explicitly for maintainer review. Being
# listed here does not grant (or remove) any runtime privileges.
jq -r '."x-pantalan-exclusions" | to_entries[] | select(.value.tokenAccessible == true) |
  "Review token-accessible exclusion: \(.key) — \(.value.reason)"' "$spec"

tests=(
  TestAutomationRouteInventory TestAutomationProjectAppDeployment
  TestTheAPIRefusesAMissingOrWrongCredentialWith401 TestMFARoutesRejectTheAdminTokenAndCrossOrigin
  TestProjectNamesAreRequiredAndUniqueWithoutRegardToCase
  TestBackUpNowTakesABackupThatIsListedAndDownloadsAsStored TestDeletingABackupAndDeletingItsDatabase
  TestRestoringABackupTakesABeforeRestoreBackupThenLoadsTheBackup
  TestAFinishedDeploymentsLogStreamsInFullThenDone TestARunningDeploymentsLogStreamsAsItIsWritten
  TestADeploymentLogStreamWhoseDeploymentIsGoneEndsWithDoneDeleted
  TestAReconnectResumesTheDeploymentLogWithNoRepeatedOrMissingBytes TestALastEventIDThatIsNoOffsetIsRefused
  TestAFirstConnectReplaysTheLast256KiBAfterAnOmissionEvent
  TestAnAppLogStartsFromItsLast200LinesAndFollowsNewOutput TestAReconnectedAppLogGoesOnAfterTheLastLineItGot
  TestAnAppLogReconnectingAfterItsContainerWasReplacedIsDone TestAnAppLogRefusesALastEventIDThatIsNoPlaceInIt
  TestAStoppedAppsLogSaysItIsStoppedAndFollowsAgainOnceStarted TestAnAppWithNoLiveDeploymentSaysSoRatherThanAnEmptyLog
  TestADatabaseLogStartsFromItsLast200LinesAndFollowsNewOutput TestADatabaseLogEndsWithDoneWhenTheDatabaseStops
  TestAReconnectedDatabaseLogGoesOnAfterTheLastLineItGot TestADatabaseLogRejectsInvalidCursorsButAcceptsAnOlderTimestamp
  TestInstallationBackupVerificationAPI
)
pattern=$(IFS='|'; printf '^(%s)$' "${tests[*]}")
listed=$(go test ./internal/httpapi -list "$pattern")
for name in "${tests[@]}"; do
  grep -Fxq "$name" <<< "$listed" || { echo "Missing Automation API gate test: $name" >&2; exit 1; }
done
go test -race ./internal/httpapi -count=1 -run "$pattern"

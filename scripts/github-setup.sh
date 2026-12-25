#!/usr/bin/env bash
# Applies the GitHub settings of this repository. Safe to run again.
#
#   gh auth login          # an account that is admin of the repository
#   bash scripts/github-setup.sh
#
# Run it after the first push of main: afterwards, main only takes pull requests.
set -euo pipefail

repo="${1:-mecanoc/terraform-provider-fleetspace}"
here="$(cd "$(dirname "$0")/.." && pwd)"

put() { gh api --silent --method "$1" "repos/$repo$2" "${@:3}"; }

echo "== $repo"
[ "$(gh api "repos/$repo" --jq .permissions.admin)" = true ] || { echo "you are not admin of $repo" >&2; exit 1; }
[ "$(gh api "repos/$repo" --jq .visibility)" = public ] || { echo "$repo is not public: rulesets may be refused on a free plan" >&2; exit 1; }

echo "merges: squash only, the title of the PR becomes the commit"
put PATCH "" --input - <<'JSON'
{
  "allow_squash_merge": true, "allow_merge_commit": false, "allow_rebase_merge": false,
  "squash_merge_commit_title": "PR_TITLE", "squash_merge_commit_message": "PR_BODY",
  "delete_branch_on_merge": true, "allow_update_branch": true, "has_wiki": false, "has_projects": false,
  "security_and_analysis": {
    "secret_scanning": { "status": "enabled" },
    "secret_scanning_push_protection": { "status": "enabled" }
  }
}
JSON

echo "actions: read-only token, pinned actions, approval of outside pull requests"
put PUT /actions/permissions --input - <<'JSON'
{ "enabled": true, "allowed_actions": "selected", "sha_pinning_required": true }
JSON
put PUT /actions/permissions/selected-actions --input - <<'JSON'
{
  "github_owned_allowed": true, "verified_allowed": false,
  "patterns_allowed": ["hashicorp/setup-terraform@*", "goreleaser/goreleaser-action@*"]
}
JSON
put PUT /actions/permissions/workflow --input - <<'JSON'
{ "default_workflow_permissions": "read", "can_approve_pull_request_reviews": false }
JSON
put PUT /actions/permissions/fork-pr-contributor-approval --input - <<'JSON'
{ "approval_policy": "all_external_contributors" }
JSON

echo "security: alerts, private reports, CodeQL, frozen releases"
put PUT /vulnerability-alerts
put PUT /automated-security-fixes
put PUT /private-vulnerability-reporting
put PUT /immutable-releases
put PATCH /code-scanning/default-setup --input - <<'JSON'
{ "state": "configured", "query_suite": "default" }
JSON

echo "environment release: open to v* tags only"
put PUT /environments/release --input - <<'JSON'
{ "deployment_branch_policy": { "protected_branches": false, "custom_branch_policies": true } }
JSON
have="$(gh api "repos/$repo/environments/release/deployment-branch-policies" --jq '.branch_policies[] | select(.name == "v*" and .type == "tag") | .id')"
if [ -z "$have" ]; then
  put POST /environments/release/deployment-branch-policies --input - <<'JSON'
{ "name": "v*", "type": "tag" }
JSON
fi

echo "rulesets"
for file in "$here"/.github/rulesets/*.json; do
  name="$(jq -r .name "$file")"
  id="$(gh api "repos/$repo/rulesets?includes_parents=false" --paginate --jq ".[] | select(.name == \"$name\") | .id")"
  if [ -n "$id" ]; then
    put PUT "/rulesets/$id" --input "$file"
    echo "  updated: $name"
  else
    put POST /rulesets --input "$file"
    echo "  created: $name"
  fi
done

echo
echo "Secrets of the release environment (see RELEASING.md):"
gh secret list --repo "$repo" --env release || true

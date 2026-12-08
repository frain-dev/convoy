#!/usr/bin/env bash
set -euo pipefail

attempts=$1
mode=${2:-}
for ((attempt = 0; attempt < attempts; attempt++)); do
  response=$(gh api "repos/frain-dev/${REPO}/actions/runs/${RUN_ID}" || true)
  status=$(jq -r '.status // empty' <<< "$response" 2>/dev/null || true)
  if [[ "$status" == completed ]]; then
    conclusion=$(jq -r '.conclusion // empty' <<< "$response")
    if [[ "$conclusion" != success ]]; then
      echo "::error::${REPO} SDK generation failed: ${conclusion}"
      exit 1
    fi
    exit 0
  fi
  sleep 30
done

if [[ "$mode" == --final ]]; then
  echo "::error::Timed out waiting for ${REPO} SDK generation"
  exit 1
fi
echo "pending=true" >> "$GITHUB_OUTPUT"

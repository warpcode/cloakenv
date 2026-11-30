#!/usr/bin/env bash
# ==============================================================================
# scripts/check-terminology.sh
#
# Fails if unreleased or removed behaviour is described with forbidden
# compatibility/prior-product terminology ("legacy") in current-facing docs,
# skills, configuration examples, or Go source/tests.
#
# Exit status: 0 if clean, 1 if any match is found.
# ==============================================================================

set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "${REPO_ROOT}"

TARGETS=(
    "README.md"
    "AGENTS.md"
    "CHANGELOG.md"
    "CONTRIBUTING.md"
    "docs"
    ".github/skills"
    "internal"
    "main.go"
    "examples"
)

EXISTING_TARGETS=()
for target in "${TARGETS[@]}"; do
    if [ -e "${target}" ]; then
        EXISTING_TARGETS+=("${target}")
    fi
done

echo "==> Checking repository terminology..."

MATCHES=""
if [ ${#EXISTING_TARGETS[@]} -gt 0 ]; then
    MATCHES=$(grep -rnIi "legacy" "${EXISTING_TARGETS[@]}" || true)
fi

if [ -n "${MATCHES}" ]; then
    echo "  [FAIL] Prohibited terminology detected (use 'removed', 'unsupported', or 'not provided'):"
    echo "${MATCHES}"
    exit 1
fi

echo "  [PASS] Terminology check passed with zero matches."

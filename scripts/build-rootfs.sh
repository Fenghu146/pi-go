#!/usr/bin/env bash
# Entry point kept at the documented path; the implementation lives next to the
# overlay it packs.
set -euo pipefail
exec "$(cd "$(dirname "${BASH_SOURCE[0]}")/../sandbox" && pwd)/build-rootfs.sh" "$@"

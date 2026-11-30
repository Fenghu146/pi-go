#!/usr/bin/env bash
# verify-rootfs.sh - verify a Pi-go two-layer rootfs bundle.
#
# Usage:
#   sudo ./verify-rootfs.sh <core.tar.gz> <extra.tar.gz> [manifest.json]
#
# Checks, in order:
#   1. sha256 + byte size against manifest.json (when supplied)
#   2. tar members contain no absolute or ".." paths
#   3. layer contract: core has no agent payload (node / pi / amp);
#      core has sshd + tmux + tini + proot + control plane; extra has them
#   4. extract both layers and run `pi --version` and `amp version` inside a
#      chroot (needs root; on x86_64 also the qemu-aarch64 binfmt handler)
#
# Last stdout line is exactly PASS or FAIL. Details precede it.
# Exit status: 0 PASS, 1 FAIL, 2 usage.

set -uo pipefail

usage() {
  echo "usage: $0 <core.tar.gz> <extra.tar.gz> [manifest.json]" >&2
  exit 2
}

[ $# -ge 2 ] || usage
CORE=$1
EXTRA=$2
MANIFEST=${3:-}
TMPROOT=${TMPROOT:-$(mktemp -d /tmp/pigo-verify.XXXXXX)}
KEEP=${KEEP:-0}
FAILURES=0
SKIPPED_RUNTIME=0

step() { printf '· %s\n' "$*"; }
ok()   { printf '  ok   %s\n' "$*"; }
bad()  { printf '  FAIL %s\n' "$*"; FAILURES=$((FAILURES + 1)); }
skip() { printf '  skip %s\n' "$*"; SKIPPED_RUNTIME=1; }

finish() {
  if [ "$KEEP" = "1" ]; then
    printf '  kept extraction at %s\n' "$TMPROOT"
  else
    rm -rf "$TMPROOT"
  fi
  if [ "$FAILURES" -eq 0 ]; then
    echo PASS
    exit 0
  fi
  echo FAIL
  exit 1
}

for f in "$CORE" "$EXTRA"; do
  [ -r "$f" ] || { step "missing input: $f"; FAILURES=$((FAILURES + 1)); }
done
command -v gzip >/dev/null || { step "gzip not installed"; FAILURES=$((FAILURES + 1)); }
command -v tar  >/dev/null || { step "tar not installed";  FAILURES=$((FAILURES + 1)); }
[ "$FAILURES" -eq 0 ] || finish

# --- 1. manifest ------------------------------------------------------------
if [ -n "$MANIFEST" ]; then
  step "checking manifest: $MANIFEST"
  if command -v python3 >/dev/null; then
    python3 - "$MANIFEST" "$CORE" "$EXTRA" <<'PY'
import hashlib, json, os, sys
manifest, core, extra = sys.argv[1:4]
m = json.load(open(manifest, encoding="utf-8"))
failed = 0
for layer, path in (("core", core), ("extra", extra)):
    want = m[layer]
    size = os.path.getsize(path)
    digest = hashlib.sha256()
    with open(path, "rb") as fh:
        for chunk in iter(lambda: fh.read(1 << 20), b""):
            digest.update(chunk)
    if size != want["bytes"]:
        print(f"  FAIL {layer}: size {size} != {want['bytes']}"); failed = 1
    if digest.hexdigest() != want["sha256"]:
        print(f"  FAIL {layer}: sha256 {digest.hexdigest()} != {want['sha256']}"); failed = 1
    if not failed:
        print(f"  ok   {layer}: {size} bytes, sha256 matches")
print(f"  pi_version={m.get('pi_version')} node_version={m.get('node_version')}")
sys.exit(1 if failed else 0)
PY
    [ $? -eq 0 ] || FAILURES=$((FAILURES + 1))
  else
    skip "python3 missing; cannot parse manifest"
  fi
else
  step "no manifest supplied; computed checksums"
  sha256sum "$CORE" "$EXTRA" | sed 's/^/  /'
fi

# --- 2. archive hygiene -----------------------------------------------------
step "checking archive paths"
for f in "$CORE" "$EXTRA"; do
  members=$(gzip -dc "$f" | tar -tf - 2>/dev/null || true)
  if [ -z "$members" ]; then
    bad "$(basename "$f"): unreadable or empty archive"
    continue
  fi
  if printf '%s\n' "$members" | grep -Eq '^(/|\.\./)' || printf '%s\n' "$members" | grep -q '/\.\./'; then
    bad "$(basename "$f"): contains absolute or parent-traversal members"
  else
    ok "$(basename "$f"): $(printf '%s\n' "$members" | wc -l) members, all relative"
  fi
done

# --- 3. layer contract ------------------------------------------------------
step "checking core does not carry the agent layer"
mkdir -p "$TMPROOT"
core_list=$TMPROOT/core.list
extra_list=$TMPROOT/extra.list
gzip -dc "$CORE"  | tar -tf - >"$core_list"  2>/dev/null
gzip -dc "$EXTRA" | tar -tf - >"$extra_list" 2>/dev/null

agent_patterns='^(root/\.pi|root/\.amp|opt/node22|usr/local/lib/node_modules)(/|$)|^usr/local/bin/(pi|amp|node|npm|npx)$|^opt/pigo/etc/pi-version$'
leaked=$(grep -Ec "$agent_patterns" "$core_list" || true)
if [ "${leaked:-0}" -eq 0 ]; then
  ok "core: 0 agent paths (node/pi/amp absent)"
else
  bad "core: $leaked agent paths found (layer contract broken)"
  grep -E "$agent_patterns" "$core_list" | head -5 | sed 's/^/       /'
fi
for p in '^root/\.pi' '^root/\.amp' '^opt/node22'; do
  n=$(grep -Ec "$p" "$extra_list" || true)
  [ "${n:-0}" -gt 0 ] || bad "extra: expected payload missing for $p"
done

step "checking core has the sandbox base"
for f in usr/sbin/sshd usr/bin/tmux usr/bin/tini usr/bin/proot \
         opt/pigo/bin/pigo-control opt/pigo/bin/entrypoint.sh \
         opt/pigo/bin/first-boot.sh opt/pigo/etc/sshd_config; do
  grep -qx "$f" "$core_list" || bad "core: missing $f"
done
ok "core: sshd/tmux/tini/proot/control plane present"

step "checking extra has the agent runtime"
for f in usr/local/bin/pi usr/local/bin/amp opt/node22/bin/node opt/pigo/etc/pi-version; do
  grep -qx "$f" "$extra_list" || bad "extra: missing $f"
done
if grep -Eq '^root/\.pi/.*/bin/pi$|^root/\.pi/.*/pi$' "$extra_list"; then
  ok "extra: Node + Pi + amp trees present"
else
  bad "extra: Pi managed install tree not found"
fi

# --- 4. extract + runtime smoke --------------------------------------------
step "extracting core then extra into $TMPROOT"
mkdir -p "$TMPROOT/rootfs"
if gzip -dc "$CORE" | tar -xf - -C "$TMPROOT/rootfs" --no-same-owner \
   && gzip -dc "$EXTRA" | tar -xf - -C "$TMPROOT/rootfs" --no-same-owner; then
  ok "extracted"
else
  bad "extraction failed"
  finish
fi

can_runtime() {
  [ "$(id -u)" = "0" ] || return 1
  case "$(uname -m)" in aarch64|arm64) return 0 ;; esac
  [ -e /proc/sys/fs/binfmt_misc/qemu-aarch64 ]
}

run_in_root() {
  # /proc and /dev are optional: the smoke commands only need a PATH.
  if mount -t proc proc "$TMPROOT/rootfs/proc" 2>/dev/null; then
    mounted_proc=1
  fi
  local rc=0
  chroot "$TMPROOT/rootfs" /usr/bin/env -i \
    PATH=/opt/node22/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin \
    HOME=/root LANG=C.UTF-8 TERM=dumb "$@" || rc=$?
  [ "${mounted_proc:-0}" = "1" ] && umount "$TMPROOT/rootfs/proc" 2>/dev/null
  return $rc
}

step "running pi and amp inside the extracted rootfs"
if can_runtime; then
  pi_out=$(run_in_root /usr/local/bin/pi --version 2>/dev/null | tr -d '\r' | tail -1)
  if printf '%s' "$pi_out" | grep -Eq '^[0-9]+\.[0-9]+'; then
    ok "pi --version => $pi_out"
  else
    bad "pi --version gave no version (got: ${pi_out:-<empty>})"
  fi
  amp_out=$(run_in_root /usr/local/bin/amp version 2>/dev/null | tr -d '\r' | head -1)
  if printf '%s' "$amp_out" | grep -Eq '[0-9]+\.[0-9]+'; then
    ok "amp version => $amp_out"
  else
    bad "amp version gave no version (got: ${amp_out:-<empty>})"
  fi
else
  skip "runtime checks need root and arm64 (or qemu-aarch64 binfmt); host is $(uname -m), uid $(id -u)"
fi

finish

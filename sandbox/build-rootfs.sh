#!/usr/bin/env bash
# build-rootfs.sh - build the Pi-go Ubuntu 24.04 arm64 rootfs as two layers.
#
# Produces, in $OUT:
#   pigo-rootfs-core-<ver>-arm64.tar.zst    minimum set: shell, tmux, sshd,
#                                           control plane, tini, proot, git
#   pigo-rootfs-extra-<ver>-arm64.tar.zst   Node 22 + Pi + dev tools, unpacked
#                                           in the background on first launch
#   manifest.json                           version, sizes, sha256, layer lists
#
# Requires: mmdebstrap, zstd, tar, sha256sum, and the ability to chroot into
# arm64 (native on an arm64 host; on x86_64 the qemu-aarch64-static binfmt
# handler must be registered, e.g. `apt install qemu-user-static`).
#
# Usage:
#   sandbox/build-rootfs.sh [--out DIR] [--version X] [--jobs N] [--keep]
#
# Environment:
#   PI_VERSION      Pi npm version to pin (default below, written to
#                   /opt/pigo/etc/pi-version and used for PI_SELF_UPDATE_COMMAND)
#   NODE_VERSION    Node tarball version installed under /opt/node22
#   MIRROR          Ubuntu ports mirror
#   SKIP_PI=1       build without Pi (faster debug builds; chat then fails
#                   with a clear "pi not installed" error)
#   AMP_INSTALL=1   try to install Amp CLI (default 1; failure is a warning)

set -euo pipefail

HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
REPO=$(cd "$HERE/.." && pwd)

OUT=${OUT:-$REPO/dist/rootfs}
VERSION=${VERSION:-0.1.0}
PI_VERSION=${PI_VERSION:-1.7.0}
NODE_VERSION=${NODE_VERSION:-22.19.0}
MIRROR=${MIRROR:-http://ports.ubuntu.com/ubuntu-ports}
SUITE=${SUITE:-noble}
JOBS=${JOBS:-$(nproc)}
SKIP_PI=${SKIP_PI:-0}
AMP_INSTALL=${AMP_INSTALL:-1}
KEEP=0

while [ $# -gt 0 ]; do
  case "$1" in
    --out) OUT=$2; shift 2 ;;
    --version) VERSION=$2; shift 2 ;;
    --jobs) JOBS=$2; shift 2 ;;
    --keep) KEEP=1; shift ;;
    -h|--help) sed -n '2,30p' "$0"; exit 0 ;;
    *) echo "unknown argument: $1" >&2; exit 2 ;;
  esac
done

[ "$(id -u)" = "0" ] || die "run as root: sudo $0 $*"
[ -f /usr/share/keyrings/ubuntu-archive-keyring.gpg ] || die \
  "missing ubuntu-archive-keyring (apt install ubuntu-keyring on Debian hosts)"

log() { printf '\033[1;36m[build-rootfs]\033[0m %s\n' "$*"; }
die() { printf '\033[1;31m[build-rootfs] %s\033[0m\n' "$*" >&2; exit 1; }

for bin in mmdebstrap zstd tar sha256sum; do
  command -v "$bin" >/dev/null || die "missing dependency: $bin"
done

HOST_ARCH=$(uname -m)
if [ "$HOST_ARCH" != "aarch64" ] && [ "$HOST_ARCH" != "arm64" ]; then
  [ -e /proc/sys/fs/binfmt_misc/qemu-aarch64 ] || die \
    "arm64 chroot needs qemu-aarch64 binfmt (apt install qemu-user-static) on $HOST_ARCH"
fi

WORK=$(mktemp -d /tmp/pigo-rootfs.XXXXXX)
cleanup() { [ "$KEEP" = "1" ] || rm -rf "$WORK"; }
trap cleanup EXIT

CORE_PKGS="bash coreutils procps sed grep findutils tar gzip xz-utils zstd less \
ca-certificates curl git tini proot tmux openssh-server openssh-client \
ncurses-term locales tzdata iproute2 netcat-openbsd"
EXTRA_PKGS="python3 python3-venv ripgrep jq vim-tiny unzip file rsync tree"

log "building $SUITE arm64 rootfs in $WORK (jobs=$JOBS)"

# --- 1. base filesystem -----------------------------------------------------
# --variant=minbase keeps systemd out: it cannot run under proot.
mmdebstrap \
  --architectures=arm64 \
  --variant=minbase \
  --components=main,universe \
  --include="$CORE_PKGS $EXTRA_PKGS" \
  --aptopt='Acquire::Languages "none"' \
  "$SUITE" "$WORK/rootfs.tar" "$MIRROR" >"$WORK/mmdebstrap.log" 2>&1 || {
    tail -40 "$WORK/mmdebstrap.log" >&2
    die "mmdebstrap failed (full log: $WORK/mmdebstrap.log)"
  }

mkdir -p "$WORK/rootfs"
tar -xf "$WORK/rootfs.tar" -C "$WORK/rootfs"
ROOT="$WORK/rootfs"

# --- 2. helpers -------------------------------------------------------------
in_root() {
  # chroot with the host's resolv.conf so apt/curl/installer work.
  cp /etc/resolv.conf "$ROOT/etc/resolv.conf" 2>/dev/null || true
  mount -t proc proc "$ROOT/proc" 2>/dev/null || true
  mount -t sysfs sys "$ROOT/sys" 2>/dev/null || true
  mount --bind /dev "$ROOT/dev" 2>/dev/null || true
  set +e
  chroot "$ROOT" /usr/bin/env -i \
    PATH=/opt/node22/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin \
    HOME=/root LANG=C.UTF-8 TERM=dumb DEBIAN_FRONTEND=noninteractive \
    "$@"
  rc=$?
  set -e
  umount "$ROOT/dev" 2>/dev/null || true
  umount "$ROOT/sys" 2>/dev/null || true
  umount "$ROOT/proc" 2>/dev/null || true
  return $rc
}

# --- 3. overlay -------------------------------------------------------------
log "copying overlay and control plane"
cp -a "$HERE/overlay/." "$ROOT/"
chmod 0755 "$ROOT/opt/pigo/bin/"*.sh
install -d -m 0755 "$ROOT/opt/pigo/bin" "$ROOT/opt/pigo/etc" "$ROOT/opt/pigo/state" \
  "$ROOT/opt/pigo/skills" "$ROOT/workspace" "$ROOT/workspace/inbox" \
  "$ROOT/run/pigo" "$ROOT/var/lib/pigo" "$ROOT/var/log/pigo"
chmod 1777 "$ROOT/tmp"

if [ -x "$REPO/api/pigo-control-arm64" ]; then
  install -m 0755 "$REPO/api/pigo-control-arm64" "$ROOT/opt/pigo/bin/pigo-control"
else
  log "api/pigo-control-arm64 missing, building it with the host Go toolchain"
  ( cd "$REPO/api" && CGO_ENABLED=0 GOOS=linux GOARCH=arm64 \
      go build -trimpath -ldflags='-s -w' -o pigo-control-arm64 ./cmd/pigo-control )
  install -m 0755 "$REPO/api/pigo-control-arm64" "$ROOT/opt/pigo/bin/pigo-control"
fi

# /dev is NOT bind-mounted from Android; the image provides symlinks that only
# exist for convention. The host binds exactly seven device nodes over this dir.
rm -rf "$ROOT/dev"/* 2>/dev/null || true
mkdir -p "$ROOT/dev/pts"
ln -sf /proc/self/fd "$ROOT/dev/fd"
ln -sf /proc/self/fd/0 "$ROOT/dev/stdin"
ln -sf /proc/self/fd/1 "$ROOT/dev/stdout"
ln -sf /proc/self/fd/2 "$ROOT/dev/stderr"

# --- 4. Node 22 -------------------------------------------------------------
log "installing Node $NODE_VERSION under /opt/node22"
node_dir="node-v${NODE_VERSION}-linux-arm64"
node_tar="$WORK/$node_dir.tar.xz"
curl -fsSL --retry 3 -o "$node_tar" "https://nodejs.org/dist/v${NODE_VERSION}/${node_dir}.tar.xz" \
  || die "cannot download Node $NODE_VERSION"
# Pin published SHA256 rather than trusting the transport.
node_sha=$(curl -fsSL "https://nodejs.org/dist/v${NODE_VERSION}/SHASUMS256.txt" \
  | awk -v f="$node_dir.tar.xz" '$2 == f {print $1}')
[ -n "$node_sha" ] || die "no SHA256 for $node_dir.tar.xz"
echo "$node_sha  $node_tar" | sha256sum -c - >/dev/null || die "Node tarball checksum mismatch"
mkdir -p "$ROOT/opt/node22"
tar -xJf "$node_tar" -C "$ROOT/opt/node22" --strip-components=1
ln -sfn /opt/node22/bin/node "$ROOT/usr/local/bin/node"
ln -sfn /opt/node22/bin/npm "$ROOT/usr/local/bin/npm"
ln -sfn /opt/node22/bin/npx "$ROOT/usr/local/bin/npx"

# --- 5. Pi ------------------------------------------------------------------
if [ "$SKIP_PI" = "0" ]; then
  log "installing Pi $PI_VERSION (official installer, fallback to npm)"
  pi_ok=0
  if in_root /bin/sh -c "curl -fsSL https://pi.dev/install.sh | sh" </dev/null; then
    pi_ok=1
  else
    log "official installer failed; falling back to a pinned npm install"
    if in_root /bin/sh -c "npm install -g --ignore-scripts @earendil-works/pi-coding-agent@${PI_VERSION}"; then
      pi_ok=1
    fi
  fi
  [ "$pi_ok" = "1" ] || die "Pi installation failed (installer and npm both)"

  # The official installer drops the binary in the managed dir and relies on a
  # shell rc PATH entry. Non-login spawns (control plane, sshd) do not read that,
  # so pin a stable launcher at /usr/local/bin/pi.
  pi_target=$(in_root /bin/sh -c '
    for c in /root/.pi/agent/bin/pi /usr/local/bin/pi /opt/pi/bin/pi; do
      [ -x "$c" ] && { echo "$c"; exit 0; }
    done
    command -v pi 2>/dev/null || true
  ')
  [ -n "$pi_target" ] || die "Pi installed but no pi binary found"
  log "pi binary: $pi_target"
  cat >"$ROOT/usr/local/bin/pi" <<EOS
#!/bin/sh
# Stable launcher: the control plane and sshd do not inherit shell rc PATH.
PATH="\$(dirname "$pi_target"):/opt/node22/bin:\$PATH"
export PATH
exec "$pi_target" "\$@"
EOS
  chmod 0755 "$ROOT/usr/local/bin/pi"
  # Smoke test: the chat transport is useless if the binary cannot run here.
  pi_ver=$(in_root /bin/sh -c '/usr/local/bin/pi --version' 2>/dev/null | tr -d '\r' | tail -1 || true)
  [ -n "$pi_ver" ] || die "pi --version produced no output inside the rootfs"
  log "pi --version => $pi_ver"

  # Protocol smoke test: one get_state round trip over RPC.
  rpc_out=$(in_root /bin/sh -c \
    'printf "{\"id\":\"probe\",\"type\":\"get_state\"}\n" | timeout 180 /usr/local/bin/pi --mode rpc --no-session' \
    2>/dev/null | head -1 || true)
  case "$rpc_out" in
    *'"command":"get_state"'*) log "rpc get_state ok" ;;
    *) log "WARNING: rpc get_state probe gave no response (emulation may be slow): $rpc_out" ;;
  esac
  log "pi --version => $pi_ver"
  echo "$PI_VERSION" >"$ROOT/opt/pigo/etc/pi-version"
else
  log "SKIP_PI=1: rootfs has no Pi; chat will fail with 'pi not installed'"
  echo "none" >"$ROOT/opt/pigo/etc/pi-version"
fi

# --- 6. Amp (optional) ------------------------------------------------------
if [ "$AMP_INSTALL" = "1" ]; then
  log "installing Amp CLI (failure is non-fatal)"
  if in_root /bin/bash -c "curl -fsSL https://ampcode.com/install.sh | bash" </dev/null; then
    # The installer puts amp under ~/.amp and adds ~/.local/bin to a shell rc
    # that non-login spawns never read. Pin a PATH-independent launcher.
    if [ -x "$ROOT/root/.amp/bin/amp" ]; then
      cat >"$ROOT/usr/local/bin/amp" <<'EOS'
#!/bin/sh
exec /root/.amp/bin/amp "$@"
EOS
      chmod 0755 "$ROOT/usr/local/bin/amp"
      log "amp version => $(in_root /bin/sh -c '/usr/local/bin/amp version' 2>/dev/null | head -1 || echo unknown)"
    else
      log "WARNING: amp installer ran but /root/.amp/bin/amp is missing"
    fi
  else
    log "WARNING: Amp install failed; /api/status will show amp=unknown"
  fi
fi

# --- 7. metadata ------------------------------------------------------------
echo "$VERSION" >"$ROOT/opt/pigo/VERSION"
printf 'Pi-go %s\nPRoot is NOT a security sandbox. See /opt/pigo/skills/README.md.\n' \
  "$VERSION" >"$ROOT/etc/motd"

# --- 8. split core / extra --------------------------------------------------
# dpkg decides ownership: a path belongs to the extra layer only when every
# package that owns it is in EXTRA_PKGS. Everything else stays in core, so the
# core layer alone boots sshd and the control plane.
log "computing layer split from dpkg ownership"
extra_paths="$WORK/extra.paths"
in_root /bin/sh -c "
  set -e
  for p in $EXTRA_PKGS; do dpkg-query -L \"\$p\" 2>/dev/null || true; done | sort -u > /tmp/extra.own
  for p in $CORE_PKGS; do dpkg-query -L \"\$p\" 2>/dev/null || true; done | sort -u > /tmp/core.own
  comm -23 /tmp/extra.own /tmp/core.own
" >"$extra_paths"
# Node and Pi are not dpkg-owned: ship the whole trees in extra.
cat >>"$extra_paths" <<'EOF'
/opt/node22
/usr/local/bin/node
/usr/local/bin/npm
/usr/local/bin/npx
/usr/local/bin/pi
/usr/local/lib/node_modules
/root/.pi
/root/.amp
/root/.local/bin/amp
/usr/local/bin/amp
/opt/pigo/etc/pi-version
EOF

mkdir -p "$OUT"
python3 - "$ROOT" "$extra_paths" "$WORK/core.tar" "$WORK/extra.tar" <<'PY'
import os, sys, tarfile

root, list_path, core_out, extra_out = sys.argv[1:5]
extra = set()
for line in open(list_path, encoding="utf-8", errors="replace"):
    p = line.strip()
    if p:
        extra.add(p.rstrip("/"))

def in_extra(rel):
    rel = "/" + rel
    for e in extra:
        if rel == e or rel.startswith(e + "/"):
            return True
    return False

core = tarfile.open(core_out, "w", format=tarfile.PAX_FORMAT)
ext = tarfile.open(extra_out, "w", format=tarfile.PAX_FORMAT)
skipped = 0
counts = {"core": 0, "extra": 0}
for dirpath, dirnames, filenames in os.walk(root):
    rel_dir = os.path.relpath(dirpath, root)
    for name in list(dirnames) + filenames:
        full = os.path.join(dirpath, name)
        rel = os.path.normpath(os.path.join(rel_dir, name))
        if rel.startswith(".."):
            continue
        target = ext if in_extra(rel) else core
        # Skip volatile paths that belong to the device, not the image.
        if rel.startswith(("proc/", "sys/", "dev/pts/", "var/cache/apt/", "var/lib/apt/lists/")):
            skipped += 1
            continue
        try:
            target.add(full, arcname=rel, recursive=False)
            counts["extra" if target is ext else "core"] += 1
        except OSError:
            skipped += 1
core.close(); ext.close()
print(f"packed core={counts['core']} extra={counts['extra']} skipped={skipped}")
PY

# Release artifacts are gzip: Android decompresses them with java.util.zip,
# because zstd-jni ships linux/glibc native libraries that bionic cannot load.
core_name="pigo-rootfs-core-${VERSION}-arm64.tar.gz"
extra_name="pigo-rootfs-extra-${VERSION}-arm64.tar.gz"
log "compressing layers (gzip -9)"
gzip -9 -c "$WORK/core.tar"  > "$OUT/$core_name"
gzip -9 -c "$WORK/extra.tar" > "$OUT/$extra_name"

core_sha=$(sha256sum "$OUT/$core_name" | awk '{print $1}')
extra_sha=$(sha256sum "$OUT/$extra_name" | awk '{print $1}')
core_size=$(stat -c%s "$OUT/$core_name")
extra_size=$(stat -c%s "$OUT/$extra_name")

cat >"$OUT/manifest.json" <<EOF
{
  "format": 1,
  "name": "pi-go-rootfs",
  "version": "${VERSION}",
  "arch": "arm64",
  "suite": "${SUITE}",
  "compression": "gzip",
  "pi_version": "$(cat "$ROOT/opt/pigo/etc/pi-version")",
  "node_version": "${NODE_VERSION}",
  "core": {"file": "${core_name}", "sha256": "${core_sha}", "bytes": ${core_size}},
  "extra": {"file": "${extra_name}", "sha256": "${extra_sha}", "bytes": ${extra_size}},
  "layers": ["core", "extra"]
}
EOF
# Keep a copy inside the image so /api/status can report the rootfs version.
cp "$OUT/manifest.json" "$ROOT/opt/pigo/state/rootfs-manifest.json"

log "done:"
ls -lh "$OUT" | sed 's/^/    /'
log "core layer boots sshd + control plane; extra layer is unpacked after first launch"
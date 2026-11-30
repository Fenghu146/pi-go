#!/usr/bin/env bash
# build-proot.sh - build an Android (bionic) proot for arm64-v8a.
#
# talloc is linked statically, so the output is a single executable whose only
# NEEDED entries are Android system libraries. Ubuntu's proot cannot be shipped:
# its ELF interpreter is /lib/ld-linux-aarch64.so.1, which does not exist on
# Android (see docs/decisions/targetsdk-28.md and AGENTS.md).
#
# Env:
#   ANDROID_NDK_HOME  required
#   API               Android API level to target (default 28, matches minSdk)
#   PROOT_REPO/REF    default termux/proot @ master
#   TALLOC_REPO/REF   default samba talloc @ master
#   OUT               output dir (default dist/proot)
set -euo pipefail

API=${API:-28}
OUT=${OUT:-dist/proot}
WORK=${WORK:-$(mktemp -d)}
PROOT_REPO=${PROOT_REPO:-https://github.com/termux/proot}
PROOT_REF=${PROOT_REF:-master}
TALLOC_URL=${TALLOC_URL:-https://www.samba.org/ftp/talloc/talloc-2.4.2.tar.gz}

: "${ANDROID_NDK_HOME:?ANDROID_NDK_HOME must point at an NDK (r23+)}"

HOST_TAG=linux-x86_64
TOOLCHAIN="$ANDROID_NDK_HOME/toolchains/llvm/prebuilt/$HOST_TAG"
CC="$TOOLCHAIN/bin/aarch64-linux-android${API}-clang"
AR="$TOOLCHAIN/bin/llvm-ar"
RANLIB="$TOOLCHAIN/bin/llvm-ranlib"
STRIP="$TOOLCHAIN/bin/llvm-strip"
PREFIX="$WORK/sysroot"

log() { printf '[build-proot] %s\n' "$*"; }

[ -x "$CC" ] || { log "missing compiler: $CC"; exit 1; }
mkdir -p "$OUT" "$PREFIX"
# Absolute, because the build cd's into the talloc/proot trees.
LOG_DIR="$(pwd)/build/logs"
mkdir -p "$LOG_DIR"
CONF_LOG="$LOG_DIR/talloc-configure.log"
MAKE_LOG="$LOG_DIR/talloc-make.log"
PROOT_LOG="$LOG_DIR/proot-make.log"

# Never swallow build output: a truncated log turns one CI round into zero
# information. Full logs are kept and uploaded as artifacts.
run_logged() {
  local log=$1; shift
  mkdir -p "$(dirname "$log")"
  if ! "$@" >"$log" 2>&1; then
    echo "----- $log (tail 120) -----"
    tail -n 120 "$log" || true
    echo "----- end $log -----"
    return 1
  fi
  tail -n 20 "$log" || true
}

# --- 1. talloc (static) ------------------------------------------------------
# The samba git server refuses anonymous clones here (exit 128), and the
# release tarball is the better cross-compile target anyway. TALLOC_SHA is the
# sha256 of that tarball, recorded so the build is reproducible.
log "downloading talloc $TALLOC_URL"
curl -fsSL "$TALLOC_URL" -o "$WORK/talloc.tar.gz"
TALLOC_SHA=$(sha256sum "$WORK/talloc.tar.gz" | awk '{print $1}')
log "talloc tarball sha256 $TALLOC_SHA"
mkdir -p "$WORK/talloc"
tar -xzf "$WORK/talloc.tar.gz" -C "$WORK/talloc" --strip-components=1

log "configuring talloc (this is where a host-toolchain problem usually shows up)"
cd "$WORK/talloc"
# talloc uses waf behind ./configure; python3 must be present on the runner.
# waf cannot run target binaries, and AC_RUN_IFELSE-style probes (the LFS
# family among them) report "not found" purely because the check could not be
# executed. Feed it known answers instead of failing every run test.
# If a check is still missing, waf names it and this file gets one more line.
CROSS_ANSWERS="$WORK/cross-answers.txt"
cat > "$CROSS_ANSWERS" <<'ANSWERS'
Checking getconf LFS_CFLAGS: fail
Checking for large file support without additional flags: ok
Checking for -D_FILE_OFFSET_BITS=64: fail
Checking for -D_LARGE_FILES: fail
ANSWERS

CC="$CC" AR="$AR" RANLIB="$RANLIB" CFLAGS="-D_FILE_OFFSET_BITS=64 -D_LARGEFILE_SOURCE" \
  run_logged "$CONF_LOG" \
  ./configure --host=aarch64-linux-android --prefix="$PREFIX" \
    --disable-python --disable-rpath \
    --without-gettext --cross-compile --cross-answers="$CROSS_ANSWERS"

run_logged "$MAKE_LOG" make -j"$(nproc)"
run_logged "$MAKE_LOG" make install
log "talloc static lib: $(ls -l "$PREFIX/lib/libtalloc.a" 2>/dev/null || echo MISSING)"

# --- 2. proot ---------------------------------------------------------------
log "cloning proot from $PROOT_REPO"
git clone --quiet "$PROOT_REPO" "$WORK/proot"
git -C "$WORK/proot" fetch --quiet --depth 1 origin "$PROOT_REF"
git -C "$WORK/proot" checkout --quiet FETCH_HEAD
PROOT_COMMIT=$(git -C "$WORK/proot" rev-parse HEAD)
log "proot commit $PROOT_COMMIT"

cd "$WORK/proot/src"
# Link talloc statically; -static-libgcc keeps the only shared deps to bionic.
run_logged "$PROOT_LOG" \
  make -j"$(nproc)" \
  CC="$CC" LD="$CC" \
  CFLAGS="-O2 -I$PREFIX/include" \
  LDFLAGS="-L$PREFIX/lib -static-libgcc" \
  LIBS="-ltalloc -ldl"

BIN="$WORK/proot/src/proot"
[ -f "$BIN" ] || { log "proot binary not produced"; exit 1; }
cp "$BIN" "$OUT/proot"
"$STRIP" "$OUT/proot" || true
chmod 755 "$OUT/proot"

# --- 3. assertions (also enforced again in CI) ------------------------------
log "interpreter:"; readelf -l "$OUT/proot" | grep -i interpreter || true
log "file:"; file "$OUT/proot"
log "NEEDED:"; readelf -d "$OUT/proot" | grep NEEDED || true

fail=0
readelf -l "$OUT/proot" | grep -qi 'interpreter.*linker64' \
  || { log "FAIL: interpreter is not /system/bin/linker64"; fail=1; }
readelf -d "$OUT/proot" | grep NEEDED | grep -qi 'libtalloc\|ld-linux' \
  && { log "FAIL: NEEDED still references libtalloc or ld-linux"; fail=1; }
[ "$fail" -eq 0 ] || exit 1

printf 'proot %s\ntalloc-tarball %s\n' "$PROOT_COMMIT" "$TALLOC_SHA" > "$OUT/proot.commit.txt"
sha256sum "$OUT/proot" | awk '{print $1}' > "$OUT/proot.sha256"
log "done: $(ls -l "$OUT/proot" | awk '{print $5}') bytes, sha256 $(cat "$OUT/proot.sha256")"

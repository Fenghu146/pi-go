#!/bin/sh
# first-boot.sh is idempotent. The Android host calls it (through proot) before
# the control plane on every launch, so a half-created rootfs heals itself.
set -eu

mkdir -p /run/pigo /var/lib/pigo /var/log/pigo /opt/pigo/state /workspace/sessions /workspace/.pi
chmod 700 /root/.ssh 2>/dev/null || true
chmod 1777 /tmp 2>/dev/null || true

# Host keys are generated per device, never shipped in the rootfs image.
if [ ! -f /etc/ssh/ssh_host_ed25519_key ]; then
  ssh-keygen -A >/dev/null 2>&1 || echo "first-boot: ssh-keygen failed" >&2
fi

if [ ! -s /opt/pigo/state/layers.json ]; then
  printf '{"core":"ready","extra":"pending"}\n' >/opt/pigo/state/layers.json
fi

# DNS: Android has no /etc/resolv.conf inside proot, but netd exposes the
# servers as properties that /system/bin/getprop can read (we bind /system).
if [ -x /system/bin/getprop ]; then
  {
    for p in net.dns1 net.dns2 net.dns3 net.dns4; do
      ns=$(/system/bin/getprop "$p" 2>/dev/null || true)
      case "$ns" in
        ""|"0.0.0.0"|"::"|"127.0.0.1") continue ;;
      esac
      echo "nameserver $ns"
    done
  } >/etc/resolv.conf.new
  [ -s /etc/resolv.conf.new ] && mv /etc/resolv.conf.new /etc/resolv.conf
fi

# /workspace is the only writable area; keep the layout predictable.
for d in inbox sessions .pi; do
  [ -d "/workspace/$d" ] || mkdir -p "/workspace/$d"
done

exit 0

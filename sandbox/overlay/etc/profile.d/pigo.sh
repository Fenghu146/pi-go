# Pi-go shell defaults. Sourced by login shells (ssh, `bash -l`).
export PATH=/opt/pigo/bin:/root/.pi/agent/bin:/opt/node22/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
export PIGO_ROOT=/opt/pigo
export LANG=C.UTF-8
export TERM=${TERM:-xterm-256color}

# Pi must not self-update inside the sandbox: keep the version the rootfs was
# built with. The control plane exports the same value for non-login spawns.
if [ -r /opt/pigo/etc/pi-version ]; then
  PI_VER=$(cat /opt/pigo/etc/pi-version)
  export PI_SELF_UPDATE_COMMAND="npm install -g @earendil-works/pi-coding-agent@${PI_VER}"
fi

PS1='\[\e[1;36m\]pigo\[\e[0m\]:\w\$ '
alias tmux-main='tmux -u attach -t pigo || tmux -u new -s pigo'

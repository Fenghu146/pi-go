# Pi-go skills

This directory is bind-mounted read-only at `/opt/pigo/skills`. Nothing here is
writable from the sandbox, so a compromised agent cannot plant instructions that
survive into the next session.

v1 ships no skills. Add a directory per skill with a `SKILL.md`, then reference
it from an agent manifest's `args` (for Pi: `--skill /opt/pigo/skills/<name>`).
Keep skills text-only: they are instructions, not a place to stash binaries or
credentials.

<!-- ccr-overview-v2 -->

### 🟢 Approval recommended

The SysV init-script installation changes have no active review issues.

**No open issues** 🎉

<details>
<summary><strong>What changed in this PR</strong></summary>

Fixes SysV init-script installation in Linux packages, restoring service setup on non-systemd hosts while avoiding conflicts on systemd hosts.

**Changes:**
- Uses the packaged script under `/opt/osquery/share/osquery/initd`.
- Handles fresh RPM installs alongside upgrades and Debian configuration.
- Skips init-script installation when systemd is running.

| File | Description |
| ---- | ----------- |
| `tools/​deployment/​linux_packaging/​postinst` | Corrects the script path, accepts RPM install arguments, and adds systemd detection. |
</details>

<sub>Review effort: Balanced</sub>
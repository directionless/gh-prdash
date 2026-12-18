<!-- ccr-overview-v2 -->

### 🟡 Changes recommended

Critical path-validation bypasses and stale mount data can still trigger attacker-controlled automounts, while concurrent macOS mount-table access risks corrupted security checks or invalid memory access.

<details open>
<summary><strong>4 open issues</strong></summary>

- <picture><source media="(prefers-color-scheme: dark)" srcset="https://github.githubassets.com/static/images/icons/copilot-code-review/high-v2-dark.svg"><source media="(prefers-color-scheme: light)" srcset="https://github.githubassets.com/static/images/icons/copilot-code-review/high-v2-light.svg"><img src="https://github.githubassets.com/static/images/icons/copilot-code-review/high-v2-light.png" alt="High severity" width="62" height="18" align="texttop"></picture> [getmntinfo static storage races with concurrent mount queries](https://github.com/osquery/osquery/pull/9401#discussion_r4952204001) · New
- <picture><source media="(prefers-color-scheme: dark)" srcset="https://github.githubassets.com/static/images/icons/copilot-code-review/high-v2-dark.svg"><source media="(prefers-color-scheme: light)" srcset="https://github.githubassets.com/static/images/icons/copilot-code-review/high-v2-light.svg"><img src="https://github.githubassets.com/static/images/icons/copilot-code-review/high-v2-light.png" alt="High severity" width="62" height="18" align="texttop"></picture> [Missing-path fallback bypasses mount checks after .. traversal](https://github.com/osquery/osquery/pull/9401#discussion_r4952204104) · New
- <picture><source media="(prefers-color-scheme: dark)" srcset="https://github.githubassets.com/static/images/icons/copilot-code-review/high-v2-dark.svg"><source media="(prefers-color-scheme: light)" srcset="https://github.githubassets.com/static/images/icons/copilot-code-review/high-v2-light.svg"><img src="https://github.githubassets.com/static/images/icons/copilot-code-review/high-v2-light.png" alt="High severity" width="62" height="18" align="texttop"></picture> [Stale cached mounts can authorize new automounts](https://github.com/osquery/osquery/pull/9401#discussion_r4952204165) · New
- <picture><source media="(prefers-color-scheme: dark)" srcset="https://github.githubassets.com/static/images/icons/copilot-code-review/high-v2-dark.svg"><source media="(prefers-color-scheme: light)" srcset="https://github.githubassets.com/static/images/icons/copilot-code-review/high-v2-light.svg"><img src="https://github.githubassets.com/static/images/icons/copilot-code-review/high-v2-light.png" alt="High severity" width="62" height="18" align="texttop"></picture> [Manifest symlinks bypass full-path mount validation](https://github.com/osquery/osquery/pull/9401#discussion_r4952204249) · New
</details>

<details>
<summary><strong>What changed in this PR</strong></summary>

This PR hardens `chrome_extensions` against Preferences paths that could contact remote machines with osquery’s privileges.

**Changes:**
- Adds Windows path validation and POSIX automount-aware resolution.
- Routes both Preferences path consumers through a shared helper.
- Adds resolver tests and Chrome integration coverage.

| File | Description |
| ---- | ----------- |
| `osquery/​tables/​applications/​chrome/​utils.h` | Declares the shared path helper. |
| `osquery/​tables/​applications/​chrome/​utils.cpp` | Validates extension paths from Preferences. |
| `osquery/​tables/​applications/​chrome/​tests/​utils.cpp` | Adds path-safety coverage and adjusts fixtures. |
| `osquery/​filesystem/​tests/​local_path.cpp` | Tests Windows rules and POSIX traversal. |
| `osquery/​filesystem/​local_path.h` | Defines resolver and mount-table interfaces. |
| `osquery/​filesystem/​local_path.cpp` | Implements validation, resolution, and mount caching. |
| `osquery/​filesystem/​CMakeLists.txt` | Registers new sources, headers, and tests. |
</details>

<sub>Review effort: Balanced</sub>
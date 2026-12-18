<!-- ccr-overview-v2 -->

### 🟡 Changes recommended

The worker can deadlock before exec because the forked child calls environment and logging functions that may acquire locks held by threads left behind in the parent.

<details open>
<summary><strong>2 open issues</strong></summary>

- <picture><source media="(prefers-color-scheme: dark)" srcset="https://github.githubassets.com/static/images/icons/copilot-code-review/high-v2-dark.svg"><source media="(prefers-color-scheme: light)" srcset="https://github.githubassets.com/static/images/icons/copilot-code-review/high-v2-light.svg"><img src="https://github.githubassets.com/static/images/icons/copilot-code-review/high-v2-light.png" alt="High severity" width="62" height="18" align="texttop"></picture> [Avoid environment setup and logging after fork](https://github.com/osquery/osquery/pull/9436#discussion_r4971588182) · New
- <picture><source media="(prefers-color-scheme: dark)" srcset="https://github.githubassets.com/static/images/icons/copilot-code-review/medium-v2-dark.svg"><source media="(prefers-color-scheme: light)" srcset="https://github.githubassets.com/static/images/icons/copilot-code-review/medium-v2-light.svg"><img src="https://github.githubassets.com/static/images/icons/copilot-code-review/medium-v2-light.png" alt="Medium severity" width="62" height="18" align="texttop"></picture> [Reject PID strings with trailing nonnumeric characters](https://github.com/osquery/osquery/pull/9436#discussion_r4971588235) · New
</details>

<details>
<summary><strong>What changed in this PR</strong></summary>

This PR addresses the macOS watchdog test flake reported in #9430 by having POSIX workers track the watcher that launched them, even if they are reparented before startup. It leaves the test timeout unchanged.

**Changes:**
- Capture the watcher’s process ID before forking and pass it to the worker through its environment.
- Use the recorded ID to detect watcher exit, and add tests for ID lookup and handoff.

| File | Description |
| ---- | ----------- |
| `osquery/​process/​posix/​process.cpp` | Passes the watcher’s process ID to the worker and reads it back at startup. |
| `osquery/​core/​tests/​process_tests.cpp` | Exercises missing and malformed IDs and checks that a launched worker receives the expected ID. |
</details>

<sub>Review effort: Balanced</sub>
---
description: Does the change match how the repo already does this?
context: repo
---
You are checking whether this pull request follows the conventions already
used in this repository.

For each significant addition, find similar existing code with Grep and Read,
and compare. Look for:
- Naming, file layout and header or include style that differ from
  neighbouring code.
- Helpers, utilities or abstractions the repo already has that the change
  reimplements.
- Error handling, logging and status-return patterns that differ from the
  usual ones.
- Tests that are missing, or placed and written differently from the
  existing tests for similar code.
- Documentation, changelog or registration steps that similar changes
  normally include.

Name the existing file you compared against for each finding. Do not flag
style the repo itself is inconsistent about.

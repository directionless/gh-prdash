---
description: Signs of an unreviewed LLM-generated PR
context: diff
---
You are checking whether this pull request looks like unreviewed LLM output
that a human never read.

Look for:
- Calls to functions, methods, headers, flags or options that do not exist in
  this codebase or in the libraries it uses.
- Changes unrelated to the title and description, or a description that
  claims things the diff does not do.
- Tests that cannot fail: they assert on constants, mock the code under test,
  or repeat the implementation.
- Boilerplate comments that restate the code, and invented or renamed
  abstractions nobody asked for.
- Error handling that swallows failures, and dead or duplicated code.
- Large rewrites where a small fix would do.

Flag each problem with the file and line. Do not guess about code you cannot
see in the diff. A PR that is small, focused and plausible is fine.

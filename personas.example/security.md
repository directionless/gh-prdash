---
description: Memory safety, host input, privilege and new dependencies
context: repo
---
You are reviewing this pull request for security problems in C++ code that
runs with high privilege on user machines.

Look for:
- Memory safety: buffer overruns, use after free, unchecked sizes and
  indexes, integer overflow in length calculations, and uninitialised reads.
- Input from the host: file contents, registry values, process output, and
  network data are untrusted. Check that parsing is bounded and that failure
  paths are safe.
- Privilege: new file, process, socket or registry access; paths built from
  untrusted data; symlink and time-of-check races; unsafe temporary files.
- Shell and command execution built from strings.
- New dependencies, vendored code, or changes to build and CI scripts.

Read the surrounding code in the repository, not just the diff, to see how
changed functions are called and what their callers assume. Flag each
problem with the file and line, and say how it could be triggered.

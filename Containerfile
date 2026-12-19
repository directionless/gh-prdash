# The image prdash runs LLM review engines in: Claude Code and codex plus the tools a
# persona may use on a throwaway clone (git, rg, python3). Build it with
# `make engine-image`. There is no ENTRYPOINT: prdash passes the command.
#
# Base: Node 24 (LTS), pinned by the multi-arch index digest. To move it,
# pull the new tag, read the index digest with `container image inspect`, and
# change both the tag and the digest here.
FROM node:24-slim@sha256:115c0283a4266dd3efe6c0cd3841738842d8fd66fb8b4fd2eebbaee2ff7d27b8

# The Claude Code and codex releases baked into the image. Bump them
# deliberately.
ARG CLAUDE_CODE_VERSION=2.1.332
ARG CODEX_VERSION=0.179.0

RUN apt-get update \
    && apt-get install -y --no-install-recommends python3 ripgrep git ca-certificates \
    && rm -rf /var/lib/apt/lists/*

RUN npm install -g @anthropic-ai/claude-code@${CLAUDE_CODE_VERSION} @openai/codex@${CODEX_VERSION} \
    && npm cache clean --force

# /work is where prdash mounts the throwaway clone. The base image's non-root
# "node" user (uid 1000) runs everything, with its own writable HOME (set by the base image) for Claude
# Code's config and a writable /tmp. The mounted clone's owner is the host
# user's uid, so git would refuse it as "dubious ownership" without the
# safe.directory entry.
RUN mkdir -p /work && chown node:node /work \
    && git config --system --add safe.directory /work
USER node
WORKDIR /work

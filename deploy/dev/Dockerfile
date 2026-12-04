# Arbitron dev/test server: the TOOLS image.
#
# This image carries everything a dev/test Arbitron needs at run time (agent
# CLIs, gate toolchains, a headless browser) but NOT the arbitron binary. The
# binary is built once per main commit and bind-mounted read-only from
# <root>/builds/current (see deploy/dev/arbdev.sh), so the exact binary proven on
# dev is the one promoted to prod (docs/designs/2026-11-30-arb-workflows-design.md
# §9a). Rebuild this image only when a tool version changes.
#
# Versions match the prod host's so dev behaves like prod. Toolchains for your
# own projects don't belong here: put them in a local layer (see arbdev.sh).
FROM ubuntu:26.04

ARG UBUNTU_MIRROR=http://mirrors.edge.kernel.org/ubuntu/
ARG GO_VERSION=1.25.5
ARG GO_SHA256=9e9b755d63b36acf30c12a9a3fc379243714c1c6d3dd72861da637f336ebb35b
ARG NODE_MAJOR=22
ARG CLAUDE_CODE_VERSION=2.1.333
ARG CODEX_VERSION=0.172.0
ARG PI_VERSION=1.7.0
ARG OPENCODE_VERSION=1.19.6
ARG CHROME_HEADLESS_SHELL_VERSION=158.0.8127.88
ARG ARB_UID=1000
ARG ARB_GID=1000

ENV DEBIAN_FRONTEND=noninteractive

# Defaults to the kernel.org mirror (Canonical's archive has been unreachable
# from some hosts); override UBUNTU_MIRROR to use another.
RUN sed -i "s#http://archive.ubuntu.com/ubuntu/#${UBUNTU_MIRROR}#g; s#http://security.ubuntu.com/ubuntu/#${UBUNTU_MIRROR}#g" \
        /etc/apt/sources.list.d/ubuntu.sources \
 && apt-get update \
 && apt-get install -y --no-install-recommends \
        ca-certificates curl gnupg tini \
        bash coreutils git jq make python3 python3-markdown-it rsync ripgrep \
        gcc libc6-dev \
        shellcheck bats bubblewrap sqlite3 unzip xz-utils procps \
        fonts-noto-core fonts-noto-cjk fonts-noto-color-emoji \
        libnss3 libnspr4 libatk1.0-0t64 libatk-bridge2.0-0t64 libcups2t64 \
        libdrm2 libxkbcommon0 libxcomposite1 libxdamage1 libxfixes3 \
        libxrandr2 libgbm1 libasound2t64 libpango-1.0-0 libcairo2 \
        libxshmfence1 libx11-xcb1 libxcb1 libdbus-1-3 \
 && rm -rf /var/lib/apt/lists/*

# Node (NodeSource, as on the host) and the GitHub CLI (GitHub's apt repo).
RUN install -d -m 0755 /etc/apt/keyrings \
 && curl -fsSL https://deb.nodesource.com/gpgkey/nodesource-repo.gpg.key \
      | gpg --dearmor -o /etc/apt/keyrings/nodesource.gpg \
 && echo "deb [signed-by=/etc/apt/keyrings/nodesource.gpg] https://deb.nodesource.com/node_${NODE_MAJOR}.x nodistro main" \
      > /etc/apt/sources.list.d/nodesource.list \
 && curl -fsSL https://cli.github.com/packages/githubcli-archive-keyring.gpg \
      -o /etc/apt/keyrings/githubcli.gpg \
 && echo "deb [signed-by=/etc/apt/keyrings/githubcli.gpg] https://cli.github.com/packages stable main" \
      > /etc/apt/sources.list.d/github-cli.list \
 && apt-get update \
 && apt-get install -y --no-install-recommends nodejs gh \
 && rm -rf /var/lib/apt/lists/*

# Go toolchain (gates run go build/vet/test), checksum-verified. gcc and
# libc6-dev above give it cgo, which go test -race needs.
RUN curl -fsSL -o /tmp/go.tgz "https://go.dev/dl/go${GO_VERSION}.linux-amd64.tar.gz" \
 && echo "${GO_SHA256}  /tmp/go.tgz" | sha256sum -c - \
 && tar -C /usr/local -xzf /tmp/go.tgz \
 && rm /tmp/go.tgz

# Agent harnesses, pinned to prod's versions.
RUN npm install -g --no-audit --no-fund \
        "@anthropic-ai/claude-code@${CLAUDE_CODE_VERSION}" \
        "@openai/codex@${CODEX_VERSION}" \
        "@earendil-works/pi-coding-agent@${PI_VERSION}" \
        "opencode-ai@${OPENCODE_VERSION}" \
 && npm cache clean --force

# Headless browser for workflow layout review (same build as prod's host).
RUN npx --yes @puppeteer/browsers install \
        "chrome-headless-shell@${CHROME_HEADLESS_SHELL_VERSION}" --path /opt/chrome \
 && ln -s "$(find /opt/chrome -type f -name chrome-headless-shell -perm -u+x | head -1)" \
        /usr/local/bin/chrome-headless-shell \
 && chrome-headless-shell --version

# Ubuntu images ship a uid-1000 "ubuntu" user; replace it with "arbitron",
# taking the host user's ids (ARB_UID/ARB_GID, set by arbdev.sh) so the
# bind-mounted home is owned by that user.
RUN (userdel -r ubuntu 2>/dev/null || true) \
 && groupadd -g "${ARB_GID}" arbitron \
 && useradd -m -u "${ARB_UID}" -g arbitron -s /bin/bash arbitron \
 && install -d -o arbitron -g arbitron /opt/arbitron

# Fail the build if any tool is missing. npm's global prefix here is /usr, so
# the agent CLIs land in /usr/bin; arbdev.sh init writes llm.binarypath as
# /usr/bin/claude, and this check keeps the two in step.
RUN test -x /usr/bin/claude && test -x /usr/bin/codex && test -x /usr/bin/pi && test -x /usr/bin/opencode
RUN set -e; for c in claude codex pi opencode gh git go node npm jq shellcheck bats bwrap rg sqlite3; do \
      command -v "$c" >/dev/null 2>&1 || PATH="/usr/local/go/bin:$PATH" command -v "$c" >/dev/null \
        || { echo "missing tool: $c" >&2; exit 1; }; \
    done

COPY entrypoint.sh /usr/local/bin/arbitron-dev-entrypoint
RUN chmod 0755 /usr/local/bin/arbitron-dev-entrypoint

ENV PATH=/home/arbitron/go/bin:/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin \
    GOPATH=/home/arbitron/go \
    SHELL=/bin/bash \
    ARBITRON_LAYOUT_BROWSERPATH=/usr/local/bin/chrome-headless-shell

USER arbitron
WORKDIR /home/arbitron
EXPOSE 9090
ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/arbitron-dev-entrypoint"]

# blipwatch as one small container. Data (accounts, rules, flow grid, encounters) lives in /app/data:
# mount a volume there or it is lost with the container.
# Pinned by digest, so a rebuild cannot pick up a changed base without a commit here. To update:
#   docker buildx imagetools inspect ghcr.io/astral-sh/uv:python3.12-bookworm-slim
FROM ghcr.io/astral-sh/uv:python3.12-bookworm-slim@sha256:e5b65587bce7de595f299855d7385fe7fca39b8a74baa261ba1b7147afa78e58

WORKDIR /app
ENV UV_COMPILE_BYTECODE=1 UV_LINK_MODE=copy UV_NO_CACHE=1

# Dependencies first, so a code change does not reinstall them.
COPY pyproject.toml uv.lock README.md LICENSE ./
RUN uv sync --frozen --no-dev --no-install-project
COPY src ./src
# The page and the coastline, shared with the Go version; the installed package is told where they are.
COPY shared ./shared
RUN uv sync --frozen --no-dev --no-editable

RUN useradd --system --uid 10001 --home-dir /app blip && mkdir -p /app/data && chown blip /app/data
USER blip

ENV PATH="/app/.venv/bin:$PATH" BLIPWATCH_HOST=0.0.0.0 BLIPWATCH_PORT=8377 BLIPWATCH_SHARED=/app/shared
VOLUME /app/data
EXPOSE 8377
HEALTHCHECK --interval=30s --timeout=6s --start-period=20s --retries=3 \
  CMD python -c "import urllib.request; urllib.request.urlopen('http://127.0.0.1:8377/api/about', timeout=5)"
CMD ["blipwatch"]

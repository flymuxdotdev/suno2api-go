# Suno2API Docker Compose stack

Production Docker Compose stack for Suno2API: PostgreSQL, Redis, optional built-in RustFS object storage and an optional MCP server.

```bash
bash init.sh          # generates .env with random secrets and the initial administrator
docker compose up -d
```

The repository root's `docker-compose.yml` is for local development and CI only; deploy with this directory.

Installation guide: [English](../docs/INSTALL.md) · [简体中文](../docs/INSTALL_CN.md) · [日本語](../docs/INSTALL_JA.md) · [Runbook for AI agents](../docs/INSTALL_AGENT.md)

#!/usr/bin/env bash
# Runs godesign's MCP server for the plugin: the spec store and the checks as
# tools, for the module the session is in. See .mcp.json.
set -u

here="$(cd "$(dirname "$0")" && pwd)"
cd "${CLAUDE_PROJECT_DIR:-$PWD}" || exit 1
exec bash "$here/godesign.sh" mcp

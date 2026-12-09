# 1. A skill with Go source, not an MCP server

Status: accepted, 2026-12-09

The check reads Go source and prints a report. An agent can run it from a skill with `run.sh`, and people can run it with `go run`. An MCP server would add a process and a protocol without giving the agent anything a script can't. The tool needs only Go, which every user of it already has.

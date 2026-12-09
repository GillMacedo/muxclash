# 4. Unknown is never clean

Status: accepted, 2026-12-09

A tool that prints "No problems found" for a module it couldn't read is worse than no tool. muxclash exits 3 with no result when a file doesn't parse, doesn't type-check or doesn't end with a newline, when go.mod has no go line (Go would silently switch to the old mux), when modules are missing, when nothing imports net/http, or when it finds no route it can read. Routes it can't read in a module it can are listed as NOTE lines instead, so the summary always says how many registrations were checked.

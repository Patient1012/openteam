-- Claude Code harness selected through the sandboxed Lua plugin extension.
-- Claude Code authenticates via its own mechanism (claude auth login); no
-- credentials are stored in OpenTeam configuration.

config {
    database_path = ".openteam/openteam.db",
    default_harness = "claude",
    max_concurrent = 1,
}

extension("claude", {path = "extensions/claude"})

harness("claude", {
    type = "claude",
    command = "claude",
    dir = "/absolute/path/to/workspace",
    options = {
        model = "claude-sonnet-4-20250514",
        permission_mode = "default",
        max_budget_usd = "5.00",
    },
})

agent("assistant", {
    harness = "claude",
    instructions = "You are a helpful coding assistant.",
})

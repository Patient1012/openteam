-- OpenAI Codex harness selected through the sandboxed Lua plugin extension.
-- Codex authenticates via its own mechanism (codex login); no credentials are
-- stored in OpenTeam configuration.

config {
    database_path = ".openteam/openteam.db",
    default_harness = "codex",
    max_concurrent = 1,
}

extension("codex", {path = "extensions/codex"})

harness("codex", {
    type = "codex",
    command = "codex",
    dir = "/absolute/path/to/workspace",
    options = {
        model = "o3",
        sandbox = "workspace-write",
    },
})

agent("assistant", {
    harness = "codex",
    instructions = "You are a helpful coding assistant.",
})

-- Pi harness selected through the sandboxed Lua plugin-style config.
-- Only config, harness, and agent are available to this script.

config {
    database_path = ".openteam/openteam.db",
    default_harness = "pi",
    max_concurrent = 1,
}

harness("pi", {
    type = "pi",
    command = "pi",
    args = {"--mode", "rpc"},
    -- Pi loads project config, agents, skills, and extensions from this cwd.
    dir = "/absolute/path/to/workspace",
    options = {
        model = "anthropic/claude-sonnet-4-20250514",
        tools = "true",
        interrupt = "true",
        managed_models = "true",
    },
})

agent("assistant", {
    harness = "pi",
    instructions = "You are a helpful assistant.",
})

-- OpenCode harness selected through the sandboxed Lua plugin-style config.
-- Only config, harness, and agent are available to this script.

config {
    database_path = ".openteam/openteam.db",
    default_harness = "opencode",
    max_concurrent = 1,
}

harness("opencode", {
    type = "opencode",
    command = "opencode",
    args = {"acp"},
    -- ACP requires an absolute session cwd; OpenCode uses this directory's
    -- own config, agents, skills, plugins, and MCP servers.
    dir = "/absolute/path/to/workspace",
    options = {
        model = "anthropic/claude-sonnet-5-5",
        permission = "allow_once",
        tools = "true",
        interrupt = "true",
        managed_models = "true",
        sessions = "false",
    },
})

agent("assistant", {
    harness = "opencode",
    instructions = "You are a helpful assistant.",
})

-- OpenCode harness implemented entirely by the Lua opencode extension.
-- The extension owns ACP v1 framing; the Go core only provides the universal
-- harness interface, process API, event bus, and lifecycle.

config {
    database_path = ".openteam/openteam.db",
    default_harness = "opencode",
    max_concurrent = 1,
}

extension("opencode", {path = "extensions/opencode"})

harness("opencode", {
    type = "opencode",
    command = "opencode",
    args = {"acp"},
    -- ACP requires an absolute session cwd. Add this directory to the
    -- extension's manifest permissions.paths before running a real harness.
    dir = "/absolute/path/to/workspace",
    options = {
        model = "anthropic/claude-sonnet-5-5",
        permission = "allow_once",
        tools = "true",
        interrupt = "true",
        managed_models = "true",
    },
})

agent("assistant", {
    harness = "opencode",
    instructions = "You are a helpful assistant.",
})

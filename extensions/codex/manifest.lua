extension {
    name = "codex",
    version = "1.0.0",
    entry = "init.lua",
    permissions = {
        modules = {},
        commands = {"codex"},
        paths = {"."},
        events = {
            "agent.started",
            "agent.stopped",
            "agent.error",
            "message.*",
            "tool.*",
        },
        network = false,
    },
}

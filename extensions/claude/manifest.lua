extension {
    name = "claude",
    version = "1.0.0",
    entry = "init.lua",
    permissions = {
        modules = {},
        commands = {"claude"},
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

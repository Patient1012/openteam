extension {
    name = "opencode",
    version = "1.0.0",
    permissions = {
        modules = {"acp"},
        commands = {"opencode"},
        -- Add the absolute ACP workspace root here when using a real harness.
        paths = {"."},
        events = {
            "agent.started",
            "agent.stopped",
            "agent.error",
            "message.*",
            "tool.*",
        },
    },
}

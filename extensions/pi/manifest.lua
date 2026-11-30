extension {
    name = "pi",
    version = "1.0.0",
    permissions = {
        modules = {"pi"},
        commands = {"pi"},
        -- Add the absolute Pi workspace root here when using a real harness.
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

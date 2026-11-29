-- OpenTeam Lua configuration example.
-- Config scripts may declare config, harness, agent, extension, and team values;
-- OS, file, package, and debug APIs are denied by the sandbox.

config {
    data_dir = ".openteam",
    default_harness = "mock",
    max_concurrent = 2,
}

harness("mock", {
    type = "linejson",
    command = "./bin/mockharness",
    options = {
        tools = "true",
        managed_models = "true",
    },
})

agent("assistant", {
    harness = "mock",
    instructions = "You are a helpful test agent.",
})

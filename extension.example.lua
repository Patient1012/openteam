-- Load the example Lua harness extension and run one agent through it.
-- Copy this file to openteam.lua and run:
--   ./bin/openteam run -config openteam.lua -agent assistant -message hello
config {
    database_path = ".openteam/openteam.db",
    default_harness = "example",
    max_concurrent = 2,
}

extension("example", {path = "extensions/example"})

harness("example", {
    type = "example",
    settings = {prefix = "example: "},
})

agent("assistant", {
    instructions = "You are a helpful assistant.",
})

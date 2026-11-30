local acp = opent.require("acp")

opent.register.harness("opencode", function(spec)
    local state
    local permission = acp.permission(spec.options.permission)
    local tools = acp.bool_option(spec.options.tools, true)
    local interrupt = acp.bool_option(spec.options.interrupt, true)
    local managed_models = acp.bool_option(spec.options.managed_models, true)

    return {
        name = function()
            return "opencode"
        end,
        capabilities = function()
            return {
                sessions = false,
                streaming = true,
                tools = tools,
                interrupt = interrupt,
                managed_models = managed_models,
            }
        end,
        start = function(req)
            local instance, ref = acp.start(spec, req)
            state = instance
            return ref
        end,
        send = function(_, msg)
            acp.send(state, msg)
        end,
        stop = function(_)
            acp.stop(state)
        end,
        close = function()
            acp.close(state)
        end,
    }
end)

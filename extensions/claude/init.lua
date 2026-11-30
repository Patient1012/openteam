local claude = opent.require("claude")

local function bool_option(value, fallback)
    if value == nil or value == "" then
        return fallback
    end
    if value == "true" or value == "1" or value == "yes" then
        return true
    end
    if value == "false" or value == "0" or value == "no" then
        return false
    end
    return fallback
end

opent.register.harness("claude", function(spec)
    local state
    local model = spec.options.model or ""
    local tools = bool_option(spec.options.tools, true)
    local interrupt = bool_option(spec.options.interrupt, true)
    local managed_models = bool_option(spec.options.managed_models, true)

    return {
        name = function()
            return "claude"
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
            state, ref = claude.start(spec, req)
            return ref
        end,
        send = function(_, msg)
            local prompt = state.instructions
            if prompt ~= "" then
                prompt = prompt .. "\n\n"
            end
            prompt = prompt .. msg.text
            state = claude.send(state, prompt)
        end,
        stop = function(_)
            claude.stop(state)
        end,
        close = function()
            claude.close(state)
        end,
    }
end)

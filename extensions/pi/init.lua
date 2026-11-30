local protocol = opent.require("pi")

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

local function validate_model(value)
    if value == nil or value == "" then
        return ""
    end
    local parts = {}
    for part in string.gmatch(value, "[^/]+") do
        table.insert(parts, part)
    end
    if #parts ~= 2 then
        error('pi: model must be provider/id, got "' .. value .. '"')
    end
    return value
end

opent.register.harness("pi", function(spec)
    local state
    local model = validate_model(spec.options.model)
    local tools = bool_option(spec.options.tools, true)
    local interrupt = bool_option(spec.options.interrupt, true)
    local managed_models = bool_option(spec.options.managed_models, true)

    return {
        name = function()
            return "pi"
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
            local instance, ref = protocol.start(spec, req)
            state = instance
            return ref
        end,
        send = function(_, msg)
            protocol.send(state, msg)
        end,
        stop = function(_)
            protocol.stop(state)
        end,
        close = function()
            protocol.close(state)
        end,
    }
end)

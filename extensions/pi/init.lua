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
    local sessions = {}  -- list of {id, external_ref}
    local model = validate_model(spec.options.model)
    local tools = bool_option(spec.options.tools, true)
    local interrupt = bool_option(spec.options.interrupt, true)
    local managed_models = bool_option(spec.options.managed_models, true)

    local function register_session(ref)
        table.insert(sessions, {id = ref.id, external_ref = ref.external_ref or ref.id})
    end

    local function find_session(external_ref)
        for _, s in ipairs(sessions) do
            if s.external_ref == external_ref then
                return s
            end
        end
        return nil
    end

    return {
        name = function()
            return "pi"
        end,
        capabilities = function()
            return {
                sessions = true,
                streaming = true,
                tools = tools,
                interrupt = interrupt,
                managed_models = managed_models,
            }
        end,
        start = function(req)
            local instance, ref = protocol.start(spec, req)
            state = instance
            register_session(ref)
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
        list_sessions = function()
            local refs = {}
            for _, s in ipairs(sessions) do
                table.insert(refs, {id = s.external_ref})
            end
            return refs
        end,
        resume_session = function(ref)
            local s = find_session(ref.id)
            if not s then
                error("pi: session not found: " .. tostring(ref.id))
            end
            -- Reconnect to an existing session by starting the process with
            -- the same session reference. The protocol layer handles the
            -- existing session via get_state.
            local instance, new_ref = protocol.start(spec, {
                task_id = ref.task_id or "",
                agent_id = ref.agent_id or "",
                session_id = ref.id,
                instructions = "",
            })
            state = instance
            register_session(new_ref)
            return new_ref
        end,
        delete_session = function(ref)
            for i, s in ipairs(sessions) do
                if s.external_ref == ref.id then
                    table.remove(sessions, i)
                    return
                end
            end
        end,
    }
end)

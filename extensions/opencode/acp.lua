-- ACP v1 state machine for the OpenCode Lua harness. All protocol work happens
-- on the extension VM dispatcher: stdout callbacks are enqueued there, so this
-- module never blocks waiting for a response.

local M = {}

local PROTOCOL_VERSION = 1

local function publish(state, typ, payload)
    local event = {
        type = typ,
        task_id = state.req.task_id,
        agent_id = state.req.agent_id,
        session_id = state.req.session_id,
        payload = payload or {},
    }
    opent.event.publish(event)
end

local function fail(state, message)
    publish(state, "agent.error", {message = "opencode: " .. message})
end

local function write_message(state, msg)
    local ok, encoded = pcall(opent.json.encode, msg)
    if not ok then
        fail(state, "encode ACP message: " .. tostring(encoded))
        return false
    end
    local sent, err = pcall(function()
        return state.proc:write(encoded)
    end)
    if not sent or not err then
        fail(state, "write ACP message: " .. tostring(err))
        return false
    end
    return true
end

local function send_request(state, method, params, handler)
    state.seq = state.seq + 1
    local id = "req_" .. state.seq
    state.pending[id] = handler
    write_message(state, {
        jsonrpc = "2.0",
        id = id,
        method = method,
        params = params,
    })
end

local function send_notification(state, method, params)
    write_message(state, {jsonrpc = "2.0", method = method, params = params})
end

local function text_from_content(content)
    if type(content) ~= "table" then
        return ""
    end
    if content.type == "text" then
        return content.text or ""
    end
    local result = ""
    for _, block in ipairs(content) do
        if type(block) == "table" and block.type == "text" then
            result = result .. (block.text or "")
        end
    end
    return result
end

local function has_session_capability(state, name)
    local caps = state.agent_caps or {}
    local session_caps = caps.sessionCapabilities
    return type(session_caps) == "table" and session_caps[name] ~= nil
end

local function permission_outcome(state, params)
    local options = (type(params) == "table" and params.options) or {}
    if state.turn and state.turn.cancelled or state.permission == "cancelled" then
        return {outcome = "cancelled"}
    end
    local order = {"allow_once", "allow_always"}
    if state.permission == "allow_always" then
        order = {"allow_always", "allow_once"}
    elseif state.permission == "deny" then
        order = {"reject_once", "reject_always"}
    end
    for _, kind in ipairs(order) do
        for _, option in ipairs(options) do
            if option.kind == kind then
                return {outcome = "selected", optionId = option.optionId}
            end
        end
    end
    return {outcome = "cancelled"}
end

local function handle_agent_request(state, msg)
    local response = {jsonrpc = "2.0", id = msg.id}
    if msg.method == "session/request_permission" then
        response.result = {outcome = permission_outcome(state, msg.params)}
    else
        response.error = {
            code = -32601,
            message = "unsupported client method: " .. tostring(msg.method),
        }
    end
    write_message(state, response)
end

local function handle_notification(state, msg)
    if msg.method ~= "session/update" or type(msg.params) ~= "table" then
        return
    end
    local notice = msg.params
    local update = notice.update
    if type(update) ~= "table" then
        return
    end
    if update.sessionUpdate == "agent_message_chunk" or update.sessionUpdate == "agent_message" then
        local text = text_from_content(update.content)
        if text == "" or not state.turn then
            return
        end
        state.turn.text = state.turn.text .. text
        publish(state, "message.updated", {
            message_id = state.turn.message_id,
            text = state.turn.text,
        })
    elseif update.sessionUpdate == "tool_call" then
        if state.turn and update.toolCallId then
            state.turn.tools[update.toolCallId] = update.title or ""
        end
        publish(state, "tool.started", {
            name = update.title or "",
            input = update.kind or "",
        })
    elseif update.sessionUpdate == "tool_call_update" then
        if update.status ~= "completed" and update.status ~= "failed" then
            return
        end
        local name = update.title or ""
        if state.turn and update.toolCallId then
            name = state.turn.tools[update.toolCallId] or name
        end
        publish(state, "tool.completed", {
            name = name,
            output = text_from_content(update.content),
        })
    end
end

local function handle_response(state, msg)
    local handler = state.pending[tostring(msg.id)]
    if not handler then
        return
    end
    state.pending[tostring(msg.id)] = nil
    if msg.error then
        handler(nil, msg.error.message or "ACP error " .. tostring(msg.error.code))
    else
        handler(msg.result, nil)
    end
end

local function on_line(state, line)
    local ok, msg = pcall(opent.json.decode, line)
    if not ok or type(msg) ~= "table" then
        fail(state, "invalid ACP message: " .. tostring(msg))
        return
    end
    if msg.method and msg.id then
        handle_agent_request(state, msg)
    elseif msg.method then
        handle_notification(state, msg)
    elseif msg.id then
        handle_response(state, msg)
    end
end

local function close_process(state)
    if state.proc then
        state.proc:close()
    end
end

local function flush_prompt(state)
    if not state.ready or not state.pending_prompt or state.in_flight then
        return
    end
    local blocks = {}
    if state.instructions ~= "" and not state.system_prompt then
        table.insert(blocks, {
            type = "text",
            text = state.instructions,
            annotations = {audience = {"assistant"}},
        })
    end
    table.insert(blocks, {type = "text", text = state.pending_prompt})
    state.pending_prompt = nil
    state.in_flight = true

    local turn = state.turn
    send_request(state, "session/prompt", {
        sessionId = state.acp_session,
        prompt = blocks,
    }, function(result, err)
        state.in_flight = false
        if err then
            fail(state, "prompt: " .. err)
            return
        end
        local reason = (type(result) == "table" and result.stopReason) or ""
        if turn.cancelled or (reason ~= "end_turn" and reason ~= "max_tokens") then
            fail(state, 'prompt stopped with "' .. reason .. '"')
            return
        end
        local text = turn.text
        if text == "" then
            text = reason
        end
        publish(state, "message.completed", {
            message_id = turn.message_id,
            text = text,
        })
        state.turn = nil
    end)
end

local function on_initialize(state)
    return function(result, err)
        if err then
            fail(state, "initialize: " .. err)
            close_process(state)
            return
        end
        if type(result) ~= "table" or result.protocolVersion ~= PROTOCOL_VERSION then
            fail(state, "unsupported ACP version")
            close_process(state)
            return
        end
        state.agent_caps = result.agentCapabilities or {}

        local params = {cwd = state.workdir, mcpServers = {}}
        if state.instructions ~= "" and has_session_capability(state, "systemPrompt") then
            params.systemPrompt = {
                content = {{type = "text", text = state.instructions}},
                mode = "append",
            }
            state.system_prompt = true
        end

        send_request(state, "session/new", params, function(created, createErr)
            if createErr then
                fail(state, "session/new: " .. createErr)
                close_process(state)
                return
            end
            if type(created) ~= "table" or not created.sessionId or created.sessionId == "" then
                fail(state, "session/new returned an empty session ID")
                close_process(state)
                return
            end
            state.acp_session = created.sessionId
            if state.model == "" then
                state.ready = true
                publish(state, "agent.started")
                flush_prompt(state)
                return
            end
            send_request(state, "session/set_config_option", {
                sessionId = state.acp_session,
                configId = "model",
                value = state.model,
            }, function(_, modelErr)
                if modelErr then
                    fail(state, "set model: " .. modelErr)
                    close_process(state)
                    return
                end
                state.ready = true
                publish(state, "agent.started")
                flush_prompt(state)
            end)
        end)
    end
end

function M.permission(value)
    local selected = value or "allow_once"
    if selected == "" then
        selected = "allow_once"
    end
    if selected == "allow" then
        return "allow_once"
    elseif selected == "reject" then
        return "deny"
    elseif selected == "allow_once" or selected == "allow_always" or
        selected == "deny" or selected == "cancelled" then
        return selected
    end
    error('opencode: unknown permission option "' .. selected .. '"')
end

function M.bool_option(value, fallback)
    if value == nil or value == "" then
        return fallback
    end
    if value == "true" then
        return true
    end
    if value == "false" then
        return false
    end
    return fallback
end

function M.start(spec, req)
    local state = {
        req = req,
        seq = 0,
        pending = {},
        workdir = spec.options.cwd ~= "" and spec.options.cwd or spec.dir,
        model = spec.options.model or "",
        permission = M.permission(spec.options.permission),
        instructions = req.instructions or "",
        ready = false,
        in_flight = false,
        stopped = false,
        closed = false,
    }
    local command = spec.command ~= "" and spec.command or "opencode"
    local args = spec.args
    if #args == 0 then
        args = {"acp"}
    end

    local options = {
        command = command,
        args = args,
        env = spec.env,
        on_stdout = function(line)
            on_line(state, line)
        end,
    }
    if state.workdir ~= "" then
        options.dir = state.workdir
    end
    state.proc = opent.process.spawn(options)

    send_request(state, "initialize", {
        protocolVersion = PROTOCOL_VERSION,
        clientCapabilities = {},
        clientInfo = {name = "openteam", title = "OpenTeam Lua extension", version = "dev"},
    }, on_initialize(state))

    return state, {id = opent.time.uuid()}
end

function M.send(state, msg)
    if state.turn then
        error("opencode: a prompt is already active")
    end
    state.turn = {
        message_id = msg.id,
        text = "",
        tools = {},
        cancelled = false,
    }
    publish(state, "message.started", {message_id = msg.id, text = msg.text})
    state.pending_prompt = msg.text
    flush_prompt(state)
end

function M.stop(state)
    if state.stopped then
        return
    end
    state.stopped = true
    if state.turn then
        state.turn.cancelled = true
    end
    if state.acp_session then
        send_notification(state, "session/cancel", {sessionId = state.acp_session})
    end
    publish(state, "agent.stopped")
    if state.acp_session and has_session_capability(state, "close") then
        send_request(state, "session/close", {sessionId = state.acp_session}, function()
            close_process(state)
        end)
        return
    end
    close_process(state)
end

function M.close(state)
    if state.closed then
        return
    end
    state.closed = true
    if state.proc then
        state.proc:cancel()
    end
end

return M

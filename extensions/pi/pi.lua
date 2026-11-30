-- Pi RPC state machine for the shipped Lua harness. All JSONL framing and
-- Pi-to-core translation happens here; Go only supplies the process API and
-- universal harness interface.

local M = {}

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
    publish(state, "agent.error", {message = "pi: " .. message})
end

local function write_message(state, record)
    local ok, encoded = pcall(opent.json.encode, record)
    if not ok then
        fail(state, "encode command: " .. tostring(encoded))
        return false
    end
    local sent, err = pcall(function()
        return state.proc:write(encoded)
    end)
    if not sent or not err then
        fail(state, "write command: " .. tostring(err))
        return false
    end
    return true
end

local function call(state, command, fields, handler)
    state.seq = state.seq + 1
    local id = tostring(state.seq)
    state.pending[id] = handler
    local record = {id = id, type = command}
    if type(fields) == "table" then
        for key, value in pairs(fields) do
            record[key] = value
        end
    end
    write_message(state, record)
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

local function response_error(response, command)
    if type(response) ~= "table" then
        return "invalid response to " .. command
    end
    if response.success == false then
        if type(response.error) == "string" and response.error ~= "" then
            return response.error
        end
        return command .. " failed"
    end
    return nil
end

local function close_process(state)
    if state.proc then
        state.proc:close()
    end
end

local function finish_turn(state, text, stop_reason, failed)
    local turn = state.turn
    if not turn then
        return
    end
    state.turn = nil
    if failed then
        fail(state, failed)
        return
    end
    if text == "" then
        text = stop_reason
    end
    publish(state, "message.completed", {
        message_id = turn.message_id,
        text = text,
    })
end

local function flush_prompt(state)
    if not state.ready or not state.pending_prompt or state.in_flight then
        return
    end
    local text = state.pending_prompt
    state.pending_prompt = nil
    state.in_flight = true
    local turn = state.turn
    call(state, "prompt", {message = text}, function(response, err)
        state.in_flight = false
        if err then
            finish_turn(state, "", "", err)
            return
        end
        if response.success == false then
            finish_turn(state, "", "", response_error(response, "prompt"))
        end
        -- The prompt response only accepts the turn; agent_end completes it.
    end)
end

local function on_started(state)
    return function(response, err)
        if err then
            fail(state, "new_session: " .. err)
            close_process(state)
            return
        end
        local data = type(response) == "table" and response.data or nil
        if type(data) == "table" and data.cancelled then
            fail(state, "new_session was cancelled")
            close_process(state)
            return
        end

        local function get_state()
            call(state, "get_state", nil, function(current, state_err)
                if state_err then
                    fail(state, "get_state: " .. state_err)
                    close_process(state)
                    return
                end
                local session_data = type(current) == "table" and current.data or {}
                if type(session_data) == "table" then
                    if type(session_data.sessionId) == "string" and session_data.sessionId ~= "" then
                        state.ref.id = session_data.sessionId
                    elseif type(session_data.sessionFile) == "string" and session_data.sessionFile ~= "" then
                        state.ref.id = session_data.sessionFile
                    end
                end
                state.ready = true
                publish(state, "agent.started")
                flush_prompt(state)
            end)
        end

        if state.model == "" then
            get_state()
            return
        end

        local parts = {}
        for part in string.gmatch(state.model, "[^/]+") do
            table.insert(parts, part)
        end
        if #parts ~= 2 then
            fail(state, 'model must be provider/id, got "' .. state.model .. '"')
            close_process(state)
            return
        end
        call(state, "set_model", {provider = parts[1], modelId = parts[2]}, function(_, model_err)
            if model_err then
                fail(state, "set model: " .. model_err)
                close_process(state)
                return
            end
            get_state()
        end)
    end
end

local function handle_event(state, msg)
    if msg.type == "message_update" then
        if type(msg.assistantMessageEvent) ~= "table" or
            msg.assistantMessageEvent.type ~= "text_delta" or not state.turn then
            return
        end
        local delta = msg.assistantMessageEvent.delta or ""
        if delta == "" then
            return
        end
        state.turn.text = state.turn.text .. delta
        publish(state, "message.updated", {
            message_id = state.turn.message_id,
            text = state.turn.text,
        })
    elseif msg.type == "tool_execution_start" then
        publish(state, "tool.started", {
            name = msg.toolName or "",
            input = type(msg.args) == "table" and opent.json.encode(msg.args) or "",
        })
    elseif msg.type == "tool_execution_end" then
        local output = ""
        if type(msg.result) == "table" then
            output = text_from_content(msg.result.content)
        end
        publish(state, "tool.completed", {name = msg.toolName or "", output = output})
    elseif msg.type == "agent_end" then
        local text = ""
        local stop_reason = ""
        local failed = nil
        for _, item in ipairs(type(msg.messages) == "table" and msg.messages or {}) do
            if type(item) == "table" and item.role == "assistant" then
                text = text .. text_from_content(item.content)
                if type(item.stopReason) == "string" and item.stopReason ~= "" then
                    stop_reason = item.stopReason
                end
                if item.stopReason == "error" or item.stopReason == "aborted" then
                    failed = 'prompt stopped with "' .. item.stopReason .. '"'
                end
            end
        end
        if text == "" and type(state.turn) == "table" then
            text = state.turn.text
        end
        finish_turn(state, text, stop_reason, failed)
    elseif msg.type == "extension_error" then
        fail(state, "extension " .. tostring(msg.extensionPath or "") .. " event " ..
            tostring(msg.event or "") .. ": " .. tostring(msg.errorMessage or ""))
    elseif msg.type == "auto_retry_end" and msg.success == false then
        fail(state, "auto retry failed: " .. tostring(msg.errorMessage or ""))
    end
end

local function on_line(state, line)
    local ok, msg = pcall(opent.json.decode, line)
    if not ok or type(msg) ~= "table" then
        fail(state, "invalid record: " .. tostring(msg))
        return
    end
    if msg.type == "response" then
        local handler = state.pending[tostring(msg.id)]
        state.pending[tostring(msg.id)] = nil
        if handler then
            handler(msg, response_error(msg, tostring(msg.command or "command")))
        end
        return
    end
    handle_event(state, msg)
end

function M.start(spec, req)
    local state = {
        req = req,
        seq = 0,
        pending = {},
        model = spec.options.model or "",
        instructions = req.instructions or "",
        workdir = spec.options.cwd ~= "" and spec.options.cwd or spec.dir,
        ready = false,
        in_flight = false,
        stopped = false,
        closed = false,
        ref = {id = "pi-session"},
    }
    local command = spec.command ~= "" and spec.command or "pi"
    local args = spec.args
    if #args == 0 then
        args = {"--mode", "rpc"}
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

    call(state, "new_session", nil, on_started(state))
    return state, state.ref
end

function M.send(state, msg)
    if state.turn then
        error("pi: a prompt is already active")
    end
    local text = msg.text
    if state.instructions ~= "" then
        text = state.instructions .. "\n\n" .. text
    end
    state.turn = {message_id = msg.id, text = "", cancelled = false}
    publish(state, "message.started", {message_id = msg.id, text = msg.text})
    state.pending_prompt = text
    flush_prompt(state)
end

function M.stop(state)
    if state.stopped then
        return
    end
    state.stopped = true
    if state.turn then
        local turn = state.turn
        state.turn = nil
        fail(state, "stopped while a prompt was active")
        _ = turn
    end
    if state.ready then
        call(state, "abort", nil, function() end)
    end
    publish(state, "agent.stopped")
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

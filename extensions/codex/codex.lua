-- OpenAI Codex harness for OpenTeam. Spawns the Codex CLI with
-- `exec --json <prompt>` to obtain machine-readable JSONL output, and
-- translates it into OpenTeam's typed event model.
--
-- All protocol framing and Codex-to-core translation happens here; Go only
-- supplies the process API and the universal harness interface.
--
-- Codex CLI `exec` is a single-shot command: the prompt is passed as an
-- argument and the process writes JSONL events to stdout before exiting.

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
    publish(state, "agent.error", {message = "codex: " .. message})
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

local function text_from_content(content)
    if type(content) ~= "table" then
        return ""
    end
    if content.type == "text" then
        return content.text or ""
    end
    if type(content) == "table" and content[1] ~= nil then
        local result = ""
        for _, block in ipairs(content) do
            if type(block) == "table" and block.type == "text" then
                result = result .. (block.text or "")
            end
        end
        return result
    end
    return ""
end

local function on_thread_started(state, msg)
    state.thread_id = msg.thread_id
    state.ready = true
    publish(state, "agent.started")
end

local function on_turn_started(state, msg)
    -- A new turn has begun; reset turn state.
    state.turn = {message_id = state.req.task_id, text = "", cancelled = false}
    publish(state, "message.started", {message_id = state.req.task_id, text = state.prompt_text or ""})
end

local function on_message_event(state, msg)
    -- Handle message-related events (message.created, message.completed,
    -- message.delta, etc.) that contain assistant text content.
    if not state.turn then
        return
    end
    local message = type(msg.message) == "table" and msg.message or nil
    if message then
        local text = text_from_content(message.content)
        if text ~= "" then
            state.turn.text = state.turn.text .. text
            publish(state, "message.updated", {
                message_id = state.turn.message_id,
                text = state.turn.text,
            })
        end
    end
    -- Also handle direct content field.
    local content = type(msg.content) == "table" and msg.content or nil
    if content and not message then
        local text = text_from_content(content)
        if text ~= "" then
            state.turn.text = state.turn.text .. text
            publish(state, "message.updated", {
                message_id = state.turn.message_id,
                text = state.turn.text,
            })
        end
    end
end

local function on_item_completed(state, msg)
    local item = type(msg.item) == "table" and msg.item or nil
    if not item then
        return
    end
    local item_type = item.type or ""
    if item_type == "error" then
        fail(state, tostring(item.message or "item error"))
        return
    end
    -- If this item carries the final result text, use it to complete the turn.
    if item.type == "message" or item.type == "reasoning_item" or item.type == "tool_called" then
        local text = text_from_content(item.content or item.text or "")
        if text ~= "" and state.turn then
            state.turn.text = text
        end
    end
end

local function on_turn_completed(state, msg)
    -- A turn has completed. Finalize the current message.
    if state.turn then
        local text = state.turn.text
        if text == "" and type(msg.result) == "string" then
            text = msg.result
        end
        finish_turn(state, text, msg.stop_reason or "", nil)
    end
end

local function on_error(state, msg)
    fail(state, tostring(msg.message or msg.error or "unknown error"))
end

local function on_line(state, line)
    local ok, msg = pcall(opent.json.decode, line)
    if not ok or type(msg) ~= "table" then
        -- Not a JSON line (e.g., plain text log output); skip silently.
        return
    end
    local typ = msg.type
    if typ == "thread.started" then
        on_thread_started(state, msg)
    elseif typ == "turn.started" then
        on_turn_started(state, msg)
    elseif typ == "turn.completed" then
        on_turn_completed(state, msg)
    elseif typ == "message.created" or typ == "message.completed" or
           typ == "message.delta" or typ == "message" then
        on_message_event(state, msg)
    elseif typ == "item.completed" then
        on_item_completed(state, msg)
    elseif typ == "error" then
        on_error(state, msg)
    end
    -- Unknown event types are silently ignored.
end

-- Build the CLI argument list for a Codex exec run.
local function build_args(state, prompt_text)
    local args = {"exec", "--json"}
    if state.model ~= "" then
        table.insert(args, "-m")
        table.insert(args, state.model)
    end
    if state.sandbox ~= "" then
        table.insert(args, "-s")
        table.insert(args, state.sandbox)
    end
    table.insert(args, prompt_text)
    return args
end

-- Spawn the Codex process with the given prompt.
local function spawn_process(state, prompt_text)
    local command = state.spec.command ~= "" and state.spec.command or "codex"
    local args = build_args(state, prompt_text)

    local options = {
        command = command,
        args = args,
        env = state.spec.env,
        on_stdout = function(line)
            on_line(state, line)
        end,
    }
    if state.workdir ~= "" then
        options.dir = state.workdir
    end
    state.proc = opent.process.spawn(options)
    return state
end

function M.start(spec, req)
    local state = {
        spec = spec,
        req = req,
        model = spec.options.model or "",
        sandbox = spec.options.sandbox or "",
        instructions = req.instructions or "",
        workdir = spec.options.cwd ~= "" and spec.options.cwd or spec.dir,
        ready = false,
        in_flight = false,
        stopped = false,
        closed = false,
        proc = nil,
        turn = nil,
        thread_id = nil,
        prompt_text = nil,
    }
    return state, {id = "codex-session"}
end

-- Spawn the Codex process with the full prompt (instructions + user
-- message). Called from init.lua's send() handler.
function M.send(state, prompt_text)
    if state.turn then
        error("codex: a prompt is already active")
    end
    state.prompt_text = prompt_text
    state.turn = {message_id = state.req.task_id, text = "", cancelled = false}
    publish(state, "message.started", {message_id = state.req.task_id, text = prompt_text})
    spawn_process(state, prompt_text)
    return state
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

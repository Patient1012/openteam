-- Claude Code harness for OpenTeam. Spawns the Claude Code CLI with
-- `-p --output-format=stream-json --verbose` to obtain machine-readable
-- JSONL output, and translates it into OpenTeam's typed event model.
--
-- All protocol framing and Claude-to-core translation happens here; Go only
-- supplies the process API and the universal harness interface.
--
-- Claude Code is a single-shot CLI: the prompt is passed as a command-line
-- argument at spawn time. The harness stores the start request in `start()`
-- and spawns the process with the full prompt in `send()`.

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
    publish(state, "agent.error", {message = "claude: " .. message})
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
    -- A single text block.
    if content.type == "text" then
        return content.text or ""
    end
    -- An array of content blocks.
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

local function on_assistant(state, msg)
    if not state.turn then
        return
    end
    local message = type(msg.message) == "table" and msg.message or nil
    if not message then
        return
    end
    local text = text_from_content(message.content)
    if text == "" then
        return
    end
    state.turn.text = state.turn.text .. text
    publish(state, "message.updated", {
        message_id = state.turn.message_id,
        text = state.turn.text,
    })
end

local function on_result(state, msg)
    if not state.turn then
        return
    end
    local text = msg.result or ""
    local is_error = msg.is_error == true
    local terminal_reason = msg.terminal_reason or ""
    if is_error then
        finish_turn(state, "", "", "claude: " ..
            (text ~= "" and text or terminal_reason ~= "" and terminal_reason or "turn failed"))
        return
    end
    finish_turn(state, text, terminal_reason, nil)
end

local function on_system_init(state, msg)
    -- Claude Code reports authentication problems in the init message.
    if msg.error then
        fail(state, tostring(msg.error))
        close_process(state)
        return
    end
    state.ready = true
    publish(state, "agent.started")
end

local function on_line(state, line)
    local ok, msg = pcall(opent.json.decode, line)
    if not ok or type(msg) ~= "table" then
        fail(state, "invalid record: " .. tostring(msg))
        return
    end
    local typ = msg.type
    if typ == "system" then
        if msg.subtype == "init" then
            on_system_init(state, msg)
        end
        return
    end
    if typ == "assistant" then
        on_assistant(state, msg)
        return
    end
    if typ == "result" then
        on_result(state, msg)
        return
    end
    if typ == "error" then
        fail(state, tostring(msg.message or msg.error or "unknown error"))
        return
    end
end

-- Build the CLI argument list for a Claude Code run.
local function build_args(state, prompt_text)
    local args = {"-p", "--output-format=stream-json", "--verbose"}
    if state.model ~= "" then
        table.insert(args, "--model")
        table.insert(args, state.model)
    end
    if state.permission_mode ~= "" and state.permission_mode ~= "default" then
        table.insert(args, "--permission-mode")
        table.insert(args, state.permission_mode)
    end
    if state.max_budget_usd ~= "" then
        table.insert(args, "--max-budget-usd")
        table.insert(args, state.max_budget_usd)
    end
    table.insert(args, prompt_text)
    return args
end

-- Spawn the Claude Code process with the given prompt. The process writes
-- JSONL events to stdout; each line is translated to a core event.
local function spawn_process(state, prompt_text)
    local command = state.spec.command ~= "" and state.spec.command or "claude"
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
        permission_mode = spec.options.permission_mode or "default",
        max_budget_usd = spec.options.max_budget_usd or "",
        instructions = req.instructions or "",
        workdir = spec.options.cwd ~= "" and spec.options.cwd or spec.dir,
        ready = false,
        in_flight = false,
        stopped = false,
        closed = false,
        proc = nil,
        turn = nil,
    }
    return state, {id = "claude-session"}
end

-- Spawn the Claude Code process with the full prompt (instructions + user
-- message). Called from init.lua's send() handler.
function M.send(state, prompt_text)
    if state.turn then
        error("claude: a prompt is already active")
    end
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

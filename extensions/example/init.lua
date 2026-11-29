local helper = opent.require("helper")

opent.register.harness("example", function(spec)
    local state
    local prefix = helper.prefix(spec)
    return {
        name = function()
            return "example"
        end,
        capabilities = function()
            return {tools = true, sessions = false}
        end,
        start = function(req)
            state = req
            return {id = "example-session"}
        end,
        send = function(ref, msg)
            opent.event.publish({
                type = "message.completed",
                task_id = state.task_id,
                agent_id = state.agent_id,
                session_id = state.session_id,
                payload = {message_id = msg.id, text = prefix .. msg.text},
            })
        end,
        stop = function(ref)
        end,
        close = function()
        end,
    }
end)

opent.register.tool("upper", {
    description = "Return the input in upper case.",
    invoke = function(text)
        return string.upper(text)
    end,
})

opent.register.workflow("echo_input", function(input)
    return input
end)

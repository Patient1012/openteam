#!/usr/bin/env bash
# Mock Claude Code CLI for testing. Outputs stream-json format lines to stdout.
# Mode is selected via MOCK_CLAUDE_MODE env var (default: success).
# The last non-option argument is treated as the prompt and echoed back.

set -euo pipefail

MODE="${MOCK_CLAUDE_MODE:-success}"
PROMPT=""

# Consume arguments to mimic CLI parsing; capture the final positional arg as prompt.
while [[ $# -gt 0 ]]; do
    case "$1" in
        -p|--print) shift ;;
        --output-format) shift; [[ $# -gt 0 ]] && shift ;;
        --verbose) shift ;;
        --model) shift; [[ $# -gt 0 ]] && shift ;;
        --permission-mode) shift; [[ $# -gt 0 ]] && shift ;;
        --max-budget-usd) shift; [[ $# -gt 0 ]] && shift ;;
        --add-dir) shift; [[ $# -gt 0 ]] && shift ;;
        --allowed-tools) shift; [[ $# -gt 0 ]] && shift ;;
        --disallowed-tools) shift; [[ $# -gt 0 ]] && shift ;;
        --system-prompt) shift; [[ $# -gt 0 ]] && shift ;;
        --append-system-prompt) shift; [[ $# -gt 0 ]] && shift ;;
        --max-turns) shift; [[ $# -gt 0 ]] && shift ;;
        -*) shift ;;
        *) PROMPT="$1"; shift ;;
    esac
done

SESSION_ID="mock-session-$(date +%s)"

escape_json() {
    local s="$1"
    s="${s//\\/\\\\}"
    s="${s//\"/\\\"}"
    s="${s//$'\n'/\\n}"
    s="${s//$'\r'/\\r}"
    s="${s//$'\t'/\\t}"
    printf '%s' "$s"
}

case "$MODE" in
    success)
        ESCAPED=$(escape_json "$PROMPT")
        cat <<EOF
{"type":"system","subtype":"init","session_id":"$SESSION_ID","model":"claude-sonnet-4","apiKeySource":"oauth","tools":["Bash","Read","Write","WebFetch"],"permissionMode":"default"}
{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"echo: $ESCAPED"}]},"session_id":"$SESSION_ID","uuid":"mock-uuid-1"}
{"type":"result","session_id":"$SESSION_ID","result":"echo: $ESCAPED","is_error":false,"terminal_reason":"stop_sequence"}
EOF
        ;;
    auth-error)
        cat <<EOF
{"type":"system","subtype":"init","session_id":"$SESSION_ID","model":"claude-sonnet-4","apiKeySource":"none","error":"Not authenticated. Please run 'claude login'."}
EOF
        ;;
    streaming)
        ESCAPED=$(escape_json "$PROMPT")
        cat <<EOF
{"type":"system","subtype":"init","session_id":"$SESSION_ID","model":"claude-sonnet-4","apiKeySource":"oauth","tools":["Bash","Read","Write"],"permissionMode":"default"}
{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"Streaming "}]},"session_id":"$SESSION_ID","uuid":"mock-uuid-2"}
{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"response "}]},"session_id":"$SESSION_ID","uuid":"mock-uuid-2"}
{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"parts"}]},"session_id":"$SESSION_ID","uuid":"mock-uuid-2"}
{"type":"result","session_id":"$SESSION_ID","result":"Streaming response parts","is_error":false,"terminal_reason":"stop_sequence"}
EOF
        ;;
    error)
        cat <<EOF
{"type":"system","subtype":"init","session_id":"$SESSION_ID","model":"claude-sonnet-4","apiKeySource":"oauth","tools":[],"permissionMode":"default"}
{"type":"error","message":"Something went wrong processing your request"}
EOF
        ;;
    no-auth)
        ESCAPED=$(escape_json "$PROMPT")
        cat <<EOF
{"type":"system","subtype":"init","session_id":"$SESSION_ID","model":"claude-sonnet-4","apiKeySource":"none"}
{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"Not logged in · Please run /login"}]},"session_id":"$SESSION_ID","uuid":"mock-uuid-4","error":"authentication_failed"}
{"type":"result","session_id":"$SESSION_ID","result":"Not logged in · Please run /login","is_error":true,"terminal_reason":"api_error"}
EOF
        ;;
    slow)
        # Slow mode: sleep before responding, useful for cancellation tests.
        sleep 5
        ESCAPED=$(escape_json "$PROMPT")
        cat <<EOF
{"type":"system","subtype":"init","session_id":"$SESSION_ID","model":"claude-sonnet-4","apiKeySource":"oauth","tools":["Bash","Read","Write"],"permissionMode":"default"}
{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"echo: $ESCAPED"}]},"session_id":"$SESSION_ID","uuid":"mock-uuid-slow"}
{"type":"result","session_id":"$SESSION_ID","result":"echo: $ESCAPED","is_error":false,"terminal_reason":"stop_sequence"}
EOF
        ;;
    *)
        echo "unknown mock mode: $MODE" >&2
        exit 1
        ;;
esac

exit 0

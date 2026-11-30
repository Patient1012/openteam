#!/usr/bin/env bash
# Mock OpenAI Codex CLI for testing. Outputs JSONL event lines to stdout.
# Mode is selected via MOCK_CODEX_MODE env var (default: success).
# The prompt argument is captured and echoed back.

set -euo pipefail

MODE="${MOCK_CODEX_MODE:-success}"
PROMPT=""

# Consume arguments; capture the final positional arg as prompt.
while [[ $# -gt 0 ]]; do
    case "$1" in
        exec) shift ;;
        --json) shift ;;
        -m|--model) shift; [[ $# -gt 0 ]] && shift ;;
        -s|--sandbox) shift; [[ $# -gt 0 ]] && shift ;;
        -C|--cd) shift; [[ $# -gt 0 ]] && shift ;;
        --approve-for-me) shift ;;
        --dangerously-bypass-approvals-and-sandbox) shift ;;
        --ephemeral) shift ;;
        --ignore-user-config) shift ;;
        --ignore-rules) shift ;;
        --no-daemon) shift ;;
        --skip-git-repo-check) shift ;;
        -*) shift ;;
        *) PROMPT="$1"; shift ;;
    esac
done

THREAD_ID="mock-thread-$(date +%s)"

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
{"type":"thread.started","thread_id":"$THREAD_ID"}
{"type":"turn.started"}
{"type":"message.created","message":{"role":"assistant","content":[{"type":"text","text":"echo: $ESCAPED"}]}}
{"type":"turn.completed","result":"echo: $ESCAPED","stop_reason":"stop_sequence"}
EOF
        ;;
    auth-error)
        cat <<EOF
{"type":"thread.started","thread_id":"$THREAD_ID"}
{"type":"error","message":"401 Unauthorized: Missing bearer or basic authentication in header"}
{"type":"error","message":"Authentication failed. Please run 'codex login'."}
EOF
        ;;
    streaming)
        ESCAPED=$(escape_json "$PROMPT")
        cat <<EOF
{"type":"thread.started","thread_id":"$THREAD_ID"}
{"type":"turn.started"}
{"type":"message.created","message":{"role":"assistant","content":[{"type":"text","text":"Streaming "}]}}
{"type":"message.delta","message":{"role":"assistant","content":[{"type":"text","text":"response "}]}}
{"type":"message.delta","message":{"role":"assistant","content":[{"type":"text","text":"parts"}]}}
{"type":"turn.completed","result":"Streaming response parts","stop_reason":"stop_sequence"}
EOF
        ;;
    error)
        cat <<EOF
{"type":"thread.started","thread_id":"$THREAD_ID"}
{"type":"turn.started"}
{"type":"error","message":"Something went wrong processing your request"}
EOF
        ;;
    slow)
        # Slow mode: sleep before responding, useful for cancellation tests.
        sleep 5
        ESCAPED=$(escape_json "$PROMPT")
        cat <<EOF
{"type":"thread.started","thread_id":"$THREAD_ID"}
{"type":"turn.started"}
{"type":"message.created","message":{"role":"assistant","content":[{"type":"text","text":"echo: $ESCAPED"}]}}
{"type":"turn.completed","result":"echo: $ESCAPED","stop_reason":"stop_sequence"}
EOF
        ;;
    *)
        echo "unknown mock mode: $MODE" >&2
        exit 1
        ;;
esac

exit 0

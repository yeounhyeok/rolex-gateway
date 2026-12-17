#!/bin/bash
set -u
umask 077
rc=0
for name in Claude-1-new Claude-2-new; do
    account="$HOME/.rolex/accounts/$name"
    (
        flock -n 9 || exit 0
        cd "$account/work" || exit 1
        env -i HOME="$account" CLAUDE_CONFIG_DIR="$account/.claude" PATH=/usr/local/bin:/usr/bin:/bin LANG=C.UTF-8 CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1 DISABLE_AUTOUPDATER=1 CLAUDE_CODE_DISABLE_AUTO_MEMORY=1 \
            timeout 85 "$HOME/.local/bin/claude" -p --restricted --strict-mcp-config --disable-slash-commands --tools '' --max-turns 1 --model haiku --no-session-persistence 'Reply OK only' >/dev/null 2>&1
    ) 9>"$account/worker.lease" || { echo "keepalive $name failed" >&2; rc=1; }
done
exit "$rc"

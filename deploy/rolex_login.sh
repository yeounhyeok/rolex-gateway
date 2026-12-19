#!/bin/bash
# Human sign-in only. Never forward browser links or codes to Telegram.
set -eu
umask 077
export PATH="$HOME/.nvm/versions/node/v22.22.0/bin:$HOME/.local/bin:/usr/local/bin:/usr/bin:/bin"
unset CLAUDE_CONFIG_DIR CLAUDE_CODE_OAUTH_TOKEN ANTHROPIC_API_KEY ANTHROPIC_AUTH_TOKEN CODEX_HOME OPENAI_API_KEY CODEX_API_KEY
direct="$HOME/.rolex/direct"
codex="$HOME/.nvm/versions/node/v22.22.0/bin/codex"
agy="$HOME/.local/bin/agy"

usage() {
    echo '사용법  ~/rolex_login.sh [status | 1 | 2 | both | codex | agy]'
}
status() {
    local n failed=0
    for n in 1 2; do
        printf 'Claude %s  ' "$n"
        "$direct" accounts status "Claude-$n-new" || failed=1
    done
    if timeout 15 "$codex" login status >/dev/null 2>&1; then echo 'Codex     CLI 로그인됨'
    else echo 'Codex     로그인 확인 필요'; failed=1; fi
    if [[ -e "$HOME/.rolex/agy-suspended" ]]; then echo 'agy       접근 중지 상태'; failed=1
    elif timeout 15 "$agy" login --status >/dev/null 2>&1; then echo 'agy       CLI 로그인됨'
    else echo 'agy       로그인 확인 필요'; failed=1; fi
    if [[ -s "$HOME/.rolex/anthropic.key" ]]; then echo 'API       Anthropic 키 파일 있음 · 수동 교체'
    else echo 'API       Anthropic 키 파일 없음'; fi
    return "$failed"
}
relogin_claude() {
    echo "Claude $1 · 이 번호에 등록한 계정으로 브라우저에서 승인하세요."
    "$direct" accounts relogin "Claude-$1-new"
}
if (( $# > 1 )); then usage >&2; exit 2; fi
action=${1-}
case "$action" in
    -h|--help|help) usage; exit 0 ;;
    status|--status|check) status; exit ;;
esac
if [[ ! -t 0 || ! -t 1 || ! -t 2 ]]; then
    echo '로그인은 본인 터미널에서 직접 실행하세요.' >&2
    usage >&2
    exit 2
fi
if [[ -z "$action" ]]; then
    status || true
    printf '\n1  Claude 1    2  Claude 2    3  Claude 둘 다\n4  Codex       5  agy         0  종료\n'
    read -r -p '로그인할 번호 선택 > ' action
fi
echo '승인 코드와 링크는 본인 브라우저와 이 터미널에서만 사용하세요.'
case "$action" in
    1|Claude-1|Claude-1-new) relogin_claude 1 ;;
    2|Claude-2|Claude-2-new) relogin_claude 2 ;;
    3|both) relogin_claude 1; relogin_claude 2 ;;
    4|codex)
        echo 'ROLEX에 등록한 기존 ChatGPT 계정으로 로그인하세요.'
        "$codex" login --device-auth
        "$codex" login status ;;
    5|agy)
        if [[ -e "$HOME/.rolex/agy-suspended" ]]; then echo 'agy 접근 중지 상태를 먼저 확인하세요.' >&2; exit 1; fi
        "$agy" login --no-browser
        "$agy" login --status >/dev/null ;;
    0|q|'') exit 0 ;;
    *) usage >&2; exit 2 ;;
esac
echo '로그인 완료 · 다음 상태 점검 후 반영됩니다.'

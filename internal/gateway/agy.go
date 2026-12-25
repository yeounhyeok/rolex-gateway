package gateway

import (
	"errors"
	"rolex/internal/backend"
)

// agyFailure turns a local failure category into a user-facing line. It never
// repeats CLI or model text.
func agyFailure(err error, code *string) string {
	var f *backend.Failure
	if errors.As(err, &f) {
		*code = f.Code
		switch f.Code {
		case "auth":
			return "agy 인증을 갱신할 수 없습니다. 서버 터미널에서 ~/rolex_login.sh agy 로 다시 로그인해 주세요."
		case "capacity":
			return "Antigravity 서버가 일시적으로 혼잡합니다(503)."
		case "access_denied":
			return "Antigravity가 접근을 거부했습니다. 반복 호출을 막기 위해 agy 사용을 중단했습니다. 확인 후 ~/.rolex/agy-suspended 파일을 지우면 다시 켤 수 있습니다."
		case "invalid_model":
			return "선택한 Antigravity 모델을 사용할 수 없습니다. /model 에서 변경해 주세요."
		case "unsupported_media":
			return "현재 Antigravity에서 녹음 입력을 지원하지 않습니다. /model 에서 모델을 바꾸고 원본 녹음에 답장해 주세요."
		}
	}
	return "Antigravity에서 정상적인 완료 응답을 받지 못했습니다."
}

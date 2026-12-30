package errs

var (
	// ErrInternal 系统内部错误
	ErrInternal = NewNoStack("INTERNAL_ERROR")
	// ErrInvalidBody 请求体格式不合法
	ErrInvalidBody = NewNoStack("INVALID_BODY")
	// ErrInvalidInput 请求参数不合法
	ErrInvalidInput = NewNoStack("INVALID_INPUT")
	// ErrRequestTimeout 请求处理超时
	ErrRequestTimeout = NewNoStack("REQUEST_TIMEOUT")
	// ErrRequestBodyTooLarge 请求体过大
	ErrRequestBodyTooLarge = NewNoStack("REQUEST_BODY_TOO_LARGE")
)

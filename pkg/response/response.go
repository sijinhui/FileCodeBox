package response

// APIResponse 统一 API 响应格式，强制使用 detail 作为数据承载字段
type APIResponse struct {
	Code      int         `json:"code"`
	Message   string      `json:"message"`
	Detail    interface{} `json:"detail"`
	ErrorCode string      `json:"error,omitempty"`
}

// Envelope 类型别名，保持全项目兼容
type Envelope = APIResponse

// Success 构造成功响应
func Success(detail interface{}) APIResponse {
	return APIResponse{
		Code:    200,
		Message: "ok",
		Detail:  detail,
	}
}

// Error 构造错误响应
func Error(code int, detail interface{}) APIResponse {
	msg := "error"
	switch code {
	case 400:
		msg = "Bad Request"
	case 401:
		msg = "Unauthorized"
	case 403:
		msg = "Forbidden"
	case 404:
		msg = "Not Found"
	case 422:
		msg = "Unprocessable Entity"
	case 423:
		msg = "Locked"
	case 428:
		msg = "Precondition Required"
	case 500:
		msg = "Internal Server Error"
	case 507:
		msg = "Insufficient Storage"
	}
	return APIResponse{
		Code:    code,
		Message: msg,
		Detail:  detail,
	}
}

package errors

import stderrors "errors"

// Error codes shared across the platform.
const (
	ERR_INTERNAL              = "ERR_INTERNAL"
	ERR_INVALID_REQUEST       = "ERR_INVALID_REQUEST"
	ERR_UNAUTHORIZED          = "ERR_UNAUTHORIZED"
	ERR_FORBIDDEN             = "ERR_FORBIDDEN"
	ERR_NOT_FOUND             = "ERR_NOT_FOUND"
	ERR_GAME_RUNNING          = "ERR_GAME_RUNNING"
	ERR_LEASE_BUSY            = "ERR_LEASE_BUSY"
	ERR_LUAJIT_UNSUPPORTED    = "ERR_LUAJIT_UNSUPPORTED"
	ERR_INVALID_PACKAGE       = "ERR_INVALID_PACKAGE"
	ERR_PLAYER_NOT_FOUND      = "ERR_PLAYER_NOT_FOUND"
	ERR_PLAYER_OFFLINE        = "ERR_PLAYER_OFFLINE"
	ERR_WORLD_NOT_RUNNING     = "ERR_WORLD_NOT_RUNNING"
	ERR_INVALID_ACTION        = "ERR_INVALID_ACTION"
	ERR_INVALID_PARAMS        = "ERR_INVALID_PARAMS"
	ERR_CONFIRM_REQUIRED      = "ERR_CONFIRM_REQUIRED"
	ERR_RATE_LIMITED          = "ERR_RATE_LIMITED"
	ERR_SNAPSHOT_TIMEOUT      = "ERR_SNAPSHOT_TIMEOUT"
	ERR_ACTION_TIMEOUT        = "ERR_ACTION_TIMEOUT"
	ERR_ACCESS_LIST_WRITE     = "ERR_ACCESS_LIST_WRITE"
	ERR_OPERATION_UNCONFIRMED = "ERR_OPERATION_UNCONFIRMED"
	ERR_VERSION_CONFLICT      = "ERR_VERSION_CONFLICT"
	ERR_PRECONDITION_REQUIRED = "ERR_PRECONDITION_REQUIRED"
	ERR_IDEMPOTENCY_CONFLICT  = "ERR_IDEMPOTENCY_CONFLICT"
)

// AppError is a structured application error carrying HTTP and domain codes.
type AppError struct {
	HTTPStatus int
	Code       int
	ErrorCode  string
	Message    string
	Details    any
	Cause      error
}

func (e *AppError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return e.Message
	}
	return e.ErrorCode
}

func (e *AppError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// As extracts an *AppError from err's chain.
func As(err error) (*AppError, bool) {
	if err == nil {
		return nil, false
	}
	var appErr *AppError
	if stderrors.As(err, &appErr) && appErr != nil {
		return appErr, true
	}
	return nil, false
}

// New creates an AppError with Code equal to httpStatus.
func New(httpStatus int, errorCode, message string) *AppError {
	return &AppError{
		HTTPStatus: httpStatus,
		Code:       httpStatus,
		ErrorCode:  errorCode,
		Message:    message,
	}
}

// WithDetails attaches details to err and returns it.
func WithDetails(err *AppError, details any) *AppError {
	if err == nil {
		return nil
	}
	err.Details = details
	return err
}

func BadRequest(errorCode, message string) *AppError {
	return New(400, errorCode, message)
}

func Unauthorized(message string) *AppError {
	return New(401, ERR_UNAUTHORIZED, message)
}

func Forbidden(message string) *AppError {
	return New(403, ERR_FORBIDDEN, message)
}

func NotFound(errorCode, message string) *AppError {
	return New(404, errorCode, message)
}

func Conflict(errorCode, message string) *AppError {
	return New(409, errorCode, message)
}

func PreconditionFailed(errorCode, message string) *AppError {
	return New(412, errorCode, message)
}

func Unprocessable(errorCode, message string) *AppError {
	return New(422, errorCode, message)
}

func TooManyRequests(message string) *AppError {
	return New(429, ERR_RATE_LIMITED, message)
}

func Internal(message string, cause error) *AppError {
	e := New(500, ERR_INTERNAL, message)
	e.Cause = cause
	return e
}

package errors

import (
	"errors"
	"fmt"
	"testing"
)

func TestConstructors(t *testing.T) {
	cause := errors.New("boom")
	tests := []struct {
		name       string
		err        *AppError
		wantStatus int
		wantCode   string
		wantMsg    string
	}{
		{"BadRequest", BadRequest(ERR_INVALID_REQUEST, "bad"), 400, ERR_INVALID_REQUEST, "bad"},
		{"Unauthorized", Unauthorized("no auth"), 401, ERR_UNAUTHORIZED, "no auth"},
		{"Forbidden", Forbidden("nope"), 403, ERR_FORBIDDEN, "nope"},
		{"NotFound", NotFound(ERR_PLAYER_NOT_FOUND, "missing"), 404, ERR_PLAYER_NOT_FOUND, "missing"},
		{"Conflict", Conflict(ERR_VERSION_CONFLICT, "stale"), 409, ERR_VERSION_CONFLICT, "stale"},
		{"PreconditionFailed", PreconditionFailed(ERR_PRECONDITION_REQUIRED, "need if-match"), 412, ERR_PRECONDITION_REQUIRED, "need if-match"},
		{"Unprocessable", Unprocessable(ERR_INVALID_PACKAGE, "bad pkg"), 422, ERR_INVALID_PACKAGE, "bad pkg"},
		{"TooManyRequests", TooManyRequests("slow down"), 429, ERR_RATE_LIMITED, "slow down"},
		{"Internal", Internal("oops", cause), 500, ERR_INTERNAL, "oops"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.err.HTTPStatus != tt.wantStatus {
				t.Errorf("HTTPStatus = %d, want %d", tt.err.HTTPStatus, tt.wantStatus)
			}
			if tt.err.Code != tt.wantStatus {
				t.Errorf("Code = %d, want %d", tt.err.Code, tt.wantStatus)
			}
			if tt.err.ErrorCode != tt.wantCode {
				t.Errorf("ErrorCode = %q, want %q", tt.err.ErrorCode, tt.wantCode)
			}
			if tt.err.Message != tt.wantMsg {
				t.Errorf("Message = %q, want %q", tt.err.Message, tt.wantMsg)
			}
		})
	}
}

func TestErrorAndUnwrap(t *testing.T) {
	cause := errors.New("root")
	err := Internal("failed", cause)
	if err.Error() != "failed" {
		t.Errorf("Error() = %q, want failed", err.Error())
	}
	if !errors.Is(err, cause) {
		t.Error("errors.Is should find cause")
	}
	if err.Unwrap() != cause {
		t.Errorf("Unwrap() = %v, want cause", err.Unwrap())
	}
}

func TestWithDetails(t *testing.T) {
	base := BadRequest(ERR_INVALID_PARAMS, "bad")
	got := WithDetails(base, map[string]string{"field": "x"})
	if got != base {
		t.Fatal("WithDetails should mutate and return same pointer")
	}
	details, ok := got.Details.(map[string]string)
	if !ok || details["field"] != "x" {
		t.Errorf("Details = %#v", got.Details)
	}
	if WithDetails(nil, 1) != nil {
		t.Error("WithDetails(nil) should return nil")
	}
}

func TestAs(t *testing.T) {
	appErr := NotFound(ERR_NOT_FOUND, "missing")
	wrapped := fmt.Errorf("wrap: %w", appErr)

	got, ok := As(wrapped)
	if !ok || got != appErr {
		t.Errorf("As(wrapped) = %v, %v", got, ok)
	}
	if got, ok := As(errors.New("plain")); ok || got != nil {
		t.Errorf("As(plain) = %v, %v; want nil, false", got, ok)
	}
	if got, ok := As(nil); ok || got != nil {
		t.Errorf("As(nil) = %v, %v; want nil, false", got, ok)
	}
}

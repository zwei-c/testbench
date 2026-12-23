package desktop

import (
	"encoding/json"
	"errors"
	"net/http"

	"testbench/internal/store"
)

// Error carries the HTTP-era status and structured error metadata through the
// Wails v3 binding layer. The frontend facade converts it back into ApiError.
type Error struct {
	Status   int    `json:"status"`
	Code     string `json:"code,omitempty"`
	AuthMode string `json:"authMode,omitempty"`
	Message  string `json:"message"`
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

// NewError creates a service error with a status and message.
func NewError(status int, message string) error {
	return &Error{Status: status, Message: message}
}

// NewCodedError creates a service error with an optional machine code.
func NewCodedError(status int, code, message string) error {
	return &Error{Status: status, Code: code, Message: message}
}

// StoreError maps store sentinel errors onto the service error contract.
func StoreError(err error) error {
	if err == nil {
		return nil
	}
	var serviceErr *Error
	if errors.As(err, &serviceErr) {
		return err
	}
	switch {
	case errors.Is(err, store.ErrNotFound):
		return &Error{Status: http.StatusNotFound, Message: err.Error()}
	case errors.Is(err, store.ErrConflict):
		return &Error{Status: http.StatusConflict, Message: err.Error()}
	case errors.Is(err, store.ErrInvalid):
		return &Error{Status: http.StatusBadRequest, Message: err.Error()}
	default:
		return &Error{Status: http.StatusInternalServerError, Message: err.Error()}
	}
}

// MarshalError serializes service errors so the Wails frontend receives
// status/code/authMode in the rejected call's cause.
func MarshalError(err error) []byte {
	var serviceErr *Error
	if !errors.As(err, &serviceErr) {
		return nil
	}
	data, marshalErr := json.Marshal(serviceErr)
	if marshalErr != nil {
		return nil
	}
	return data
}

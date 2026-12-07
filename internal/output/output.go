// Package output defines the versioned command result and failure contract.
package output

import (
	"encoding/json"
	"errors"
	"io"
)

const SchemaVersion = "1"

type Error struct {
	Category   string `json:"category"`
	Message    string `json:"message"`
	Hint       string `json:"hint,omitempty"`
	Status     int    `json:"http_status,omitempty"`
	RequestID  string `json:"request_id,omitempty"`
	Details    any    `json:"details,omitempty"`
	RetryAfter string `json:"retry_after,omitempty"`
	Meta       any    `json:"meta,omitempty"`
	Code       int    `json:"-"`
}

func (e *Error) Error() string { return e.Message }
func Fail(code int, category, message, hint string) *Error {
	return &Error{Code: code, Category: category, Message: message, Hint: hint}
}
func AsError(err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	// Cobra errors can contain arbitrary user-provided arguments. Do not echo them.
	return Fail(1, "usage", "Invalid command, arguments, or flags.", "Run the command with --help --agent for supported inputs.")
}
func Write(w io.Writer, value any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(value)
}
func Failure(w io.Writer, err error) int {
	e := AsError(err)
	_ = Write(w, map[string]any{"ok": false, "error": e, "meta": map[string]any{"schema_version": SchemaVersion}})
	return e.Code
}

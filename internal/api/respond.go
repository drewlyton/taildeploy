package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/drewlyton/taildeploy/internal/git"
	"github.com/drewlyton/taildeploy/internal/ports"
	"github.com/drewlyton/taildeploy/internal/reconcile"
	"github.com/drewlyton/taildeploy/internal/store"
)

// errInternalMessage is the fixed body of every 500. It must never mention a
// path, a key, or an underlying error: those are logged, not shipped.
const errInternalMessage = "internal error"

// errConflict is the sentinel used by the in-fn guards and state checks that
// answer 409. It is deliberately a bare errors.New so a store.Update fn can
// return it without carrying an HTTP status, and so errors.Is finds it.
var errConflict = errors.New("api: conflict")

// apiError carries the HTTP status, wire code, and a safe message for a
// handler failure. It can wrap a sentinel so errors.Is still reaches it.
type apiError struct {
	status  int
	code    string
	message string
	cause   error
}

func (e *apiError) Error() string { return e.message }
func (e *apiError) Unwrap() error { return e.cause }

func newAPIError(status int, code, message string, cause error) *apiError {
	return &apiError{status: status, code: code, message: message, cause: cause}
}

func errBadRequestf(format string, a ...any) *apiError {
	return newAPIError(http.StatusBadRequest, "bad_request", fmt.Sprintf(format, a...), nil)
}

func errNotFoundf(format string, a ...any) *apiError {
	return newAPIError(http.StatusNotFound, "not_found", fmt.Sprintf(format, a...), nil)
}

func errConflictf(format string, a ...any) *apiError {
	return newAPIError(http.StatusConflict, "conflict", fmt.Sprintf(format, a...), errConflict)
}

func errInvalidf(format string, a ...any) *apiError {
	return newAPIError(http.StatusUnprocessableEntity, "invalid", fmt.Sprintf(format, a...), nil)
}

// errorBody is the wire shape of every error response:
//
//	{"error": {"code": "...", "message": "..."}}
type errorBody struct {
	Error errorDetail `json:"error"`
}

type errorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// writeJSON writes v as the JSON response body with the given status.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// writeError writes an error body with an explicit status, code, and message.
func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, errorBody{
		Error: errorDetail{Code: code, Message: message},
	})
}

// classify maps an error to its HTTP status and wire code. Typed apiErrors
// carry their own; bare sentinels (from store, ports, git, reconcile, and the
// 409 guard) are mapped here so handlers can return a wrapped error and still
// get the right code.
func classify(err error) (int, string) {
	var ae *apiError
	if errors.As(err, &ae) {
		return ae.status, ae.code
	}
	switch {
	case errors.Is(err, errConflict):
		return http.StatusConflict, "conflict"
	case errors.Is(err, store.ErrNotFound):
		return http.StatusNotFound, "not_found"
	case errors.Is(err, ports.ErrNoPorts):
		return http.StatusServiceUnavailable, "no_ports"
	case errors.Is(err, git.ErrNoRef):
		return http.StatusUnprocessableEntity, "invalid"
	case errors.Is(err, reconcile.ErrNotImplemented):
		return http.StatusUnprocessableEntity, "invalid"
	default:
		return http.StatusInternalServerError, "internal"
	}
}

// defaultMessage is the fallback text for a bare sentinel that reached
// classify without a typed message of its own.
func defaultMessage(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "bad request"
	case http.StatusNotFound:
		return "not found"
	case http.StatusConflict:
		return "conflict"
	case http.StatusUnprocessableEntity:
		return "invalid"
	case http.StatusServiceUnavailable:
		return "no ports available"
	default:
		return errInternalMessage
	}
}

// serveError writes err as the error response, choosing the status/code
// according to the error-mapping table. A 500 always uses the fixed message;
// the real error is logged, never shipped.
func (a *API) serveError(w http.ResponseWriter, err error) {
	status, code := classify(err)

	message := errInternalMessage
	if status != http.StatusInternalServerError {
		var ae *apiError
		if errors.As(err, &ae) && ae.message != "" {
			message = ae.message
		} else {
			message = defaultMessage(status)
		}
	} else {
		a.logf("api: internal error: %v", err)
	}

	writeError(w, status, code, message)
}

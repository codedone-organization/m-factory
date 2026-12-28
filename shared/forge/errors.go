package forge

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"
)

type ErrorKind string

const (
	ErrorRequest   ErrorKind = "request"
	ErrorTimeout   ErrorKind = "timeout"
	ErrorAuth      ErrorKind = "authentication"
	ErrorRateLimit ErrorKind = "rate_limit"
	ErrorMalformed ErrorKind = "malformed_response"
)

// Account says whose token a host signs in with, so an error about a
// rejected token can say which token to fix and where.
type Account string

const (
	// MergingAccount is the control plane's token: the account branch
	// protection lets merge.
	MergingAccount Account = "merging"
	// RunnerAccount is a runner's token, which every step can read.
	RunnerAccount Account = "runner"
)

// Error is a failed request, with the token removed from its detail.
type Error struct {
	// Forge is the kind of code host that failed; empty reads as Gitea.
	Forge Kind
	// Host is the code host's host, such as gitea.example.com, and Account
	// whose token the request was signed with, when the client knows.
	Host      string
	Account   Account
	Kind      ErrorKind
	Operation string
	// Status is the HTTP status the code host answered with, or 0 when there
	// was no answer.
	Status int
	Detail string
	// RetryAfter is how long a rate-limited request should wait, when the
	// code host said.
	RetryAfter time.Duration
	Err        error
}

func (e *Error) Error() string {
	message := e.Forge.Name() + " " + e.Operation + " failed (" + string(e.Kind)
	if e.Status != 0 {
		message += ", HTTP " + strconv.Itoa(e.Status)
	}
	message += ")"
	if e.Detail != "" {
		message += ": " + e.Detail
	}
	if e.Kind == ErrorAuth {
		message += ". " + e.authHint()
	}
	return message
}

// authHint says which token the code host rejected and how to fix it.
func (e *Error) authHint() string {
	env := e.Forge.TokenEnv()
	host := e.Host
	if host == "" {
		host = "the " + e.Forge.Name() + " host"
	}
	switch e.Account {
	case MergingAccount:
		return "The control plane's " + env + " for " + host + " (the merging account's token) was rejected: it is wrong, expired or revoked. " +
			"Create a new token for the merging account, set " + env + " in the control plane's environment and restart it"
	case RunnerAccount:
		return "This runner's " + env + " for " + host + " (the runner account's token) was rejected: it is wrong, expired or revoked. " +
			"Create a new token for the runner account, set " + env + " in the runner's environment, restart the runner and check it with " +
			"m-runner check --repo <owner/name>"
	}
	return "The " + env + " for " + host + " was rejected: it is wrong, expired or revoked. Create a new token and set " + env
}

func (e *Error) Unwrap() error { return e.Err }

// HTTPStatus is the HTTP status a code host error carries, or 0.
func HTTPStatus(err error) int {
	var failure *Error
	if errors.As(err, &failure) {
		return failure.Status
	}
	return 0
}

// IsNotFound reports whether the code host said the thing does not exist.
func IsNotFound(err error) bool { return HTTPStatus(err) == http.StatusNotFound }

// IsRateLimit reports whether err is a code host rate limit.
func IsRateLimit(err error) bool {
	var failure *Error
	return errors.As(err, &failure) && failure.Kind == ErrorRateLimit
}

// IsAuth reports whether the code host rejected the token (HTTP 401). It is
// neither transient nor a refusal of one request: nothing works until an
// operator replaces the token, so callers back off for long and keep the work.
func IsAuth(err error) bool {
	var failure *Error
	return errors.As(err, &failure) && failure.Kind == ErrorAuth
}

// IsPermanentClientError reports whether err is a 4xx answer that will not
// succeed on retry. Rate limits and timeouts (408) are retryable, and a
// rejected token (401, see IsAuth) is neither: the work waits for a new token.
func IsPermanentClientError(err error) bool {
	if err == nil || IsRateLimit(err) {
		return false
	}
	var failure *Error
	if !errors.As(err, &failure) || failure.Kind != ErrorRequest {
		return false
	}
	status := failure.Status
	return status >= 400 && status < 500 &&
		status != http.StatusUnauthorized &&
		status != http.StatusRequestTimeout &&
		status != http.StatusTooManyRequests
}

// IsTransient reports whether err is a temporary failure (timeout, rate limit,
// 5xx, or a failed connection) that may succeed on retry, rather than a
// refusal from the code host. A rejected token (IsAuth) is not transient:
// retrying soon cannot help until an operator replaces it.
func IsTransient(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return true
	}
	var failure *Error
	if !errors.As(err, &failure) {
		return false
	}
	switch failure.Kind {
	case ErrorTimeout, ErrorRateLimit:
		return true
	case ErrorAuth:
		return false
	}
	if failure.Status == 0 {
		// No answer at all: the connection failed.
		return failure.Kind == ErrorRequest
	}
	return failure.Status >= 500 || failure.Status == http.StatusRequestTimeout || failure.Status == http.StatusTooManyRequests
}

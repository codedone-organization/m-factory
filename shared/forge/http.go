package forge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/codedone-organization/m-factory/shared/metrics"
)

const (
	requestTimeout        = 30 * time.Second
	maxConcurrentRequests = 6
	maxErrorBytes         = 512
	maxResponseBytes      = 8 << 20
	pageSize              = 50
)

// api is one code host's REST API, signed in with one token: what every
// request sends, and how it fails. Each Host embeds one.
type api struct {
	kind    Kind
	account Account
	// base is the host's web address, and root its REST API's root.
	base *url.URL
	root *url.URL
	// headers go with every request. authScheme prefixes the token in
	// Authorization, and perPage names a page's size in a query.
	headers    map[string]string
	authScheme string
	perPage    string
	token      string
	http       *http.Client
	sem        chan struct{}
}

// newAPI finishes a, as a host's constructor describes it, with the default
// HTTP client and the options.
func newAPI(a api, options []Option) *api {
	a.root.RawPath = ""
	a.http = &http.Client{Timeout: requestTimeout}
	a.sem = make(chan struct{}, maxConcurrentRequests)
	for _, option := range options {
		option(&a)
	}
	return &a
}

// Kind is the kind of code host the API belongs to.
func (a *api) Kind() Kind { return a.kind }

// baseURL is the code host's web URL without a trailing slash.
func (a *api) baseURL() string { return a.base.String() }

// paged sets query to read page, of pageSize items.
func (a *api) paged(query url.Values, page int) url.Values {
	query.Set("page", strconv.Itoa(page))
	query.Set(a.perPage, strconv.Itoa(pageSize))
	return query
}

func (a *api) do(ctx context.Context, operation, method, path string, query url.Values, body, target any) (http.Header, error) {
	// path is already escaped, segment by segment, so a branch such as
	// feature/x travels as feature%2Fx and is not escaped twice.
	endpoint := *a.root
	endpoint.RawPath = a.root.EscapedPath() + path
	decoded, err := url.PathUnescape(endpoint.RawPath)
	if err != nil {
		return nil, a.failure(ErrorRequest, operation, 0, a.sanitize(err.Error()), err)
	}
	endpoint.Path = decoded
	if query != nil {
		endpoint.RawQuery = query.Encode()
	}
	return a.send(ctx, operation, method, endpoint.String(), body, target)
}

// send makes one request and counts it, and its failure by kind, in the
// control plane's metrics.
func (a *api) send(ctx context.Context, operation, method, endpoint string, body, target any) (http.Header, error) {
	header, err := a.exchange(ctx, operation, method, endpoint, body, target)
	metrics.ForgeRequests.Inc(string(a.kind))
	if err != nil {
		metrics.ForgeErrors.Inc(string(a.kind), metricKind(err))
	}
	return header, err
}

// metricKind is the kind label m_factory_forge_errors_total counts err under.
func metricKind(err error) string {
	var failure *Error
	if !errors.As(err, &failure) {
		return metrics.ForgeErrorOther
	}
	switch failure.Kind {
	case ErrorRateLimit:
		return metrics.ForgeErrorRateLimit
	case ErrorAuth:
		return metrics.ForgeErrorAuth
	case ErrorTimeout:
		return metrics.ForgeErrorTimeout
	}
	return metrics.ForgeErrorOther
}

func (a *api) exchange(ctx context.Context, operation, method, endpoint string, body, target any) (http.Header, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	select {
	case a.sem <- struct{}{}:
		defer func() { <-a.sem }()
	case <-ctx.Done():
		return nil, a.failure(ErrorTimeout, operation, 0, ctx.Err().Error(), ctx.Err())
	}
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, method, endpoint, reader)
	if err != nil {
		return nil, a.failure(ErrorRequest, operation, 0, a.sanitize(err.Error()), err)
	}
	for key, value := range a.headers {
		request.Header.Set(key, value)
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if a.token != "" {
		request.Header.Set("Authorization", a.authScheme+" "+a.token)
	}
	response, err := a.http.Do(request)
	if err != nil {
		kind := ErrorRequest
		if errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
			kind = ErrorTimeout
		}
		return nil, a.failure(kind, operation, 0, a.sanitize(err.Error()), err)
	}
	defer response.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil {
		return nil, a.failure(ErrorRequest, operation, response.StatusCode, a.sanitize(err.Error()), err)
	}
	if len(payload) > maxResponseBytes {
		return nil, a.failure(ErrorMalformed, operation, response.StatusCode, "response exceeds 8 MiB", nil)
	}
	if response.StatusCode < 200 || response.StatusCode > 299 {
		failure := a.failure(classify(response.StatusCode, response.Header, payload), operation, response.StatusCode, a.sanitize(errorMessage(payload)), nil)
		if failure.Kind == ErrorRateLimit {
			failure.RetryAfter = retryAfter(response.Header, time.Now())
		}
		return nil, failure
	}
	if target != nil && len(bytes.TrimSpace(payload)) > 0 {
		if err := json.Unmarshal(payload, target); err != nil {
			return nil, a.failure(ErrorMalformed, operation, response.StatusCode, err.Error(), err)
		}
	}
	return response.Header, nil
}

func (a *api) failure(kind ErrorKind, operation string, status int, detail string, err error) *Error {
	return &Error{Forge: a.kind, Host: a.base.Host, Account: a.account, Kind: kind, Operation: operation, Status: status, Detail: detail, Err: err}
}

// classify sorts a refusal. GitHub answers a spent rate limit with 403 or 429
// and X-RateLimit-Remaining: 0, and a secondary rate limit with Retry-After.
func classify(status int, header http.Header, payload []byte) ErrorKind {
	switch {
	case status == http.StatusUnauthorized:
		return ErrorAuth
	case status == http.StatusTooManyRequests:
		return ErrorRateLimit
	case status == http.StatusForbidden && (header.Get("X-RateLimit-Remaining") == "0" || header.Get("Retry-After") != ""):
		return ErrorRateLimit
	case status == http.StatusForbidden && strings.Contains(strings.ToLower(string(payload)), "rate limit"):
		return ErrorRateLimit
	}
	return ErrorRequest
}

// retryAfter is how long a rate-limited request should wait: Retry-After in
// seconds, or else until X-RateLimit-Reset, or zero when neither is set.
func retryAfter(header http.Header, now time.Time) time.Duration {
	if seconds, err := strconv.Atoi(strings.TrimSpace(header.Get("Retry-After"))); err == nil && seconds > 0 {
		return time.Duration(seconds) * time.Second
	}
	if reset, err := strconv.ParseInt(strings.TrimSpace(header.Get("X-RateLimit-Reset")), 10, 64); err == nil {
		if wait := time.Unix(reset, 0).Sub(now); wait > 0 {
			return wait
		}
	}
	return 0
}

// errorMessage is the code host's message field when the body is its JSON error, or
// else the body itself.
func errorMessage(payload []byte) string {
	var answer struct {
		Message string   `json:"message"`
		Errors  []string `json:"errors"`
	}
	if json.Unmarshal(payload, &answer) == nil && answer.Message != "" {
		if len(answer.Errors) > 0 {
			return answer.Message + ": " + strings.Join(answer.Errors, "; ")
		}
		return answer.Message
	}
	return string(payload)
}

func (a *api) sanitize(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	if a.token != "" {
		text = strings.ReplaceAll(text, a.token, "[REDACTED]")
	}
	if len(text) > maxErrorBytes {
		text = strings.ToValidUTF8(text[:maxErrorBytes], "") + "..."
	}
	return text
}

// hasNextPage reports whether the Link header names a next page. Gitea caps a
// page at its own MAX_RESPONSE_ITEMS, so a short page does not mean the last
// one; GitHub pages the same way.
func hasNextPage(header http.Header) bool {
	for _, link := range header.Values("Link") {
		for _, part := range strings.Split(link, ",") {
			if strings.Contains(part, `rel="next"`) {
				return true
			}
		}
	}
	return false
}

func validRepository(repository string) error {
	if !ValidRepositoryName(repository) {
		return fmt.Errorf("invalid repository %q (expected owner/name)", repository)
	}
	return nil
}

func repoPath(repository string) string {
	owner, name, _ := strings.Cut(repository, "/")
	return "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(name)
}

func mapsKeys[V any](m map[string]V) func(func(string) bool) {
	return func(yield func(string) bool) {
		for key := range m {
			if !yield(key) {
				return
			}
		}
	}
}

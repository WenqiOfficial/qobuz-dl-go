package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/imroc/req/v3"
)

var (
	ErrInvalidSecret    = errors.New("invalid app secret")
	ErrAppIDRejected    = errors.New("app id rejected")
	ErrTokenInvalid     = errors.New("user token is invalid or expired")
	ErrBadCredentials   = errors.New("invalid email or password")
	ErrForbidden        = errors.New("qobuz forbidden the request")
	ErrNotFound         = errors.New("qobuz resource not found")
	ErrRateLimited      = errors.New("qobuz rate limited the request")
	ErrTransient        = errors.New("temporary qobuz api failure")
	ErrInvalidResponse  = errors.New("invalid qobuz api response")
	ErrTrackUnavailable = errors.New("track unavailable under the current playback rights")
)

type ErrorKind string

const (
	ErrorKindUnknown         ErrorKind = ""
	ErrorKindInvalidSecret   ErrorKind = "invalid_secret"
	ErrorKindAppIDRejected   ErrorKind = "app_id_rejected"
	ErrorKindTokenInvalid    ErrorKind = "token_invalid"
	ErrorKindBadCredentials  ErrorKind = "bad_credentials"
	ErrorKindForbidden       ErrorKind = "forbidden"
	ErrorKindNotFound        ErrorKind = "not_found"
	ErrorKindRateLimited     ErrorKind = "rate_limited"
	ErrorKindTransient       ErrorKind = "transient"
	ErrorKindInvalidResponse ErrorKind = "invalid_response"
)

type StatusError struct {
	Code       int
	Message    string
	Endpoint   string
	Kind       ErrorKind
	RetryAfter *time.Duration
}

func (e *StatusError) Error() string {
	message := e.Message
	if message == "" {
		message = http.StatusText(e.Code)
	}
	if e.Code == http.StatusTooManyRequests && e.RetryAfter != nil {
		if *e.RetryAfter == math.MaxInt64 {
			message += " (server retry delay exceeds the supported range)"
		} else {
			seconds := int64(*e.RetryAfter / time.Second)
			if *e.RetryAfter%time.Second != 0 {
				seconds++
			}
			message += fmt.Sprintf(" (retry after %ds)", seconds)
		}
	}
	if e.Endpoint == "" {
		return fmt.Sprintf("qobuz api returned %d: %s", e.Code, message)
	}
	return fmt.Sprintf("qobuz api %s returned %d: %s", e.Endpoint, e.Code, message)
}

func (e *StatusError) Unwrap() error {
	switch e.Kind {
	case ErrorKindInvalidSecret:
		return ErrInvalidSecret
	case ErrorKindAppIDRejected:
		return ErrAppIDRejected
	case ErrorKindTokenInvalid:
		return ErrTokenInvalid
	case ErrorKindBadCredentials:
		return ErrBadCredentials
	case ErrorKindForbidden:
		return ErrForbidden
	case ErrorKindNotFound:
		return ErrNotFound
	case ErrorKindRateLimited:
		return ErrRateLimited
	case ErrorKindTransient:
		return ErrTransient
	case ErrorKindInvalidResponse:
		return ErrInvalidResponse
	default:
		return nil
	}
}

func checkResponse(resp *req.Response, err error, endpoint string) error {
	if resp != nil && resp.IsErrorState() {
		return responseError(resp, endpoint)
	}
	var requestErr *url.Error
	if errors.As(err, &requestErr) {
		// Even the inner error can quote a malformed Location header.
		return &url.Error{Op: requestErr.Op, URL: endpoint, Err: safeTransportError(resp, requestErr.Err)}
	}
	return safeTransportError(resp, err)
}

func safeTransportError(resp *req.Response, err error) error {
	if err != nil && echoesCredentials(resp, err.Error()) {
		return ErrTransient
	}
	return err
}

func echoesCredentials(resp *req.Response, message string) bool {
	if resp == nil || resp.Request == nil {
		return false
	}
	r := resp.Request
	// req merges common headers into Headers and common query parameters into URL.
	query := r.QueryParams
	if r.URL != nil {
		query = r.URL.Query()
	}
	decoded, _ := url.QueryUnescape(message)
	for _, fields := range []map[string][]string{r.Headers, query, r.FormData} {
		for key, values := range fields {
			switch strings.ToLower(key) {
			case "x-user-auth-token", "x-app-id", "email", "password", "user_auth_token", "token",
				"app_id", "app_secret", "request_sig", "code", "code_verifier", "private_key", "access_token":
			default:
				continue
			}
			for _, value := range values {
				value = strings.TrimSpace(value)
				if value != "" && (strings.Contains(message, value) || strings.Contains(decoded, value) ||
					strings.Contains(message, url.QueryEscape(value)) || strings.Contains(message, url.PathEscape(value))) {
					return true
				}
			}
		}
	}
	return false
}

func responseError(resp *req.Response, endpoint string) error {
	message := responseMessage(resp)
	statusErr := &StatusError{
		Code:     resp.StatusCode,
		Message:  message,
		Endpoint: endpoint,
		Kind:     classifyStatus(resp.StatusCode, message, endpoint),
	}
	if echoesCredentials(resp, message) {
		statusErr.Message = http.StatusText(resp.StatusCode)
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		statusErr.RetryAfter = RetryAfter(resp.Header)
	}
	return statusErr
}

// RetryAfter returns the delay requested by a single valid Retry-After header.
func RetryAfter(header http.Header) *time.Duration {
	if values := header.Values("Retry-After"); len(values) == 1 {
		return parseRetryAfter(values[0], time.Now())
	}
	return nil
}

func parseRetryAfter(value string, now time.Time) *time.Duration {
	value = strings.Trim(value, " \t")
	if value == "" {
		return nil
	}
	if strings.TrimLeft(value, "0123456789") == "" {
		seconds, err := strconv.ParseUint(value, 10, 64)
		delay := time.Duration(math.MaxInt64)
		if err == nil && seconds <= math.MaxInt64/uint64(time.Second) {
			delay = time.Duration(seconds) * time.Second
		}
		return &delay
	}
	deadline, err := http.ParseTime(value)
	if err != nil {
		return nil
	}
	delay := max(0, deadline.Sub(now))
	return &delay
}

func responseMessage(resp *req.Response) string {
	var payload struct {
		Message string `json:"message"`
		Error   string `json:"error"`
	}
	if err := json.Unmarshal([]byte(resp.String()), &payload); err == nil {
		if message := strings.TrimSpace(payload.Message); message != "" {
			return message
		}
		if message := strings.TrimSpace(payload.Error); message != "" {
			return message
		}
	}
	return http.StatusText(resp.StatusCode)
}

func classifyStatus(code int, message, endpoint string) ErrorKind {
	normalized := strings.ToLower(message)
	mentionsAppID := strings.Contains(normalized, "app id") ||
		strings.Contains(normalized, "app_id") ||
		strings.Contains(normalized, "application id")

	switch {
	case code == http.StatusBadRequest && strings.Contains(normalized, "invalid") && strings.Contains(normalized, "signature"):
		return ErrorKindInvalidSecret
	case (code == http.StatusBadRequest || code == http.StatusUnauthorized) && mentionsAppID:
		return ErrorKindAppIDRejected
	case code == http.StatusUnauthorized && endpoint == "user/login":
		if strings.Contains(normalized, "token") ||
			strings.Contains(normalized, "authentication is required") ||
			strings.Contains(normalized, "invalid app") {
			return ErrorKindTokenInvalid
		}
		return ErrorKindBadCredentials
	case code == http.StatusUnauthorized:
		return ErrorKindTokenInvalid
	case code == http.StatusForbidden:
		return ErrorKindForbidden
	case code == http.StatusNotFound:
		return ErrorKindNotFound
	case code == http.StatusTooManyRequests:
		return ErrorKindRateLimited
	case code >= http.StatusInternalServerError:
		return ErrorKindTransient
	default:
		return ErrorKindUnknown
	}
}

func invalidResponseError(code int, endpoint, message string) error {
	return &StatusError{
		Code:     code,
		Message:  message,
		Endpoint: endpoint,
		Kind:     ErrorKindInvalidResponse,
	}
}

func isTransportOrServerError(err error) bool {
	var statusErr *StatusError
	if !errors.As(err, &statusErr) {
		return true
	}
	return statusErr.Code >= http.StatusInternalServerError
}

func preventsQualityFallback(err error) bool {
	var statusErr *StatusError
	if !errors.As(err, &statusErr) {
		return true
	}
	if statusErr.Kind == ErrorKindInvalidSecret || statusErr.Kind == ErrorKindAppIDRejected ||
		statusErr.Kind == ErrorKindInvalidResponse || statusErr.Kind == ErrorKindTransient {
		return true
	}
	return statusErr.Code == http.StatusUnauthorized ||
		statusErr.Code == http.StatusForbidden ||
		statusErr.Code == http.StatusTooManyRequests
}

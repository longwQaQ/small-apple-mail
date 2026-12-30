package protocol

import (
	"strings"
	"time"
)

// codedError 为 Apple/iCloud/IMAP 协议层保留稳定的错误分类。
type codedError struct {
	code       string
	message    string
	retryable  bool
	status     int
	retryAfter time.Duration
}

func (e codedError) Error() string { return e.message }

func errCode(code, message string, retryable bool) error {
	return codedError{code: code, message: message, retryable: retryable}
}

func firstNonZeroTime(values ...time.Time) time.Time {
	for _, value := range values {
		if !value.IsZero() {
			return value
		}
	}
	return time.Time{}
}

func normalizeICloudIMAPEmail(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

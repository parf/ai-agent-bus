package protocol

import (
	"errors"
	"time"
)

var (
	ErrTTL      = errors.New("a ttl is a duration, like 30s")
	ErrOverflow = errors.New("overflow is strict or ring")
)

// ValidateQueueTTL accepts a positive retention duration or an empty
// value for no expiry.
func ValidateQueueTTL(value string) error {
	if value == "" {
		return nil
	}
	if duration, err := time.ParseDuration(value); err != nil || duration <= 0 {
		return ErrTTL
	}
	return nil
}

// ValidateQueueOverflow checks a stated overflow policy.
func ValidateQueueOverflow(value string) error {
	if value != OverflowStrict && value != OverflowRing {
		return ErrOverflow
	}
	return nil
}

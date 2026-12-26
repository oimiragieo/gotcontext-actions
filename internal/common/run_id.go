package common

import (
	"errors"
	"strconv"
)

// ParseRunID keeps the decimal directory name and the numeric runtime ID identical.
func ParseRunID(value string) (int64, error) {
	id, err := strconv.ParseInt(value, 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != value {
		return 0, errors.New("GITHUB_RUN_ID must be a positive decimal int64 without leading zeros")
	}
	return id, nil
}

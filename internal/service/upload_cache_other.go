//go:build windows

package service

import "math"

func diskAvailableBytes(_ string) (int64, error) {
	return math.MaxInt64, nil
}

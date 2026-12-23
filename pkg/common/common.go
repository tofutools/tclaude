package common

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/GiGurra/boa/pkg/boa"
)

func DefaultParamEnricher() boa.ParamEnricher {
	return boa.ParamEnricherCombine(
		boa.ParamEnricherBool,
		boa.ParamEnricherName,
		boa.ParamEnricherShort,
		paramEnricherNoShort,
	)
}

// paramEnricherNoShort makes the tag short:"-" mean "no shorthand". The tag is
// what stops ParamEnricherShort deriving a letter, but left in place pflag
// registers "-" itself and help prints "--, --flag".
func paramEnricherNoShort(_ []boa.Param, param boa.Param, _ string) error {
	if param.GetShort() == "-" {
		param.SetShort("")
	}
	return nil
}

// Size unit multipliers
const (
	KB int64 = 1024
	MB int64 = 1024 * KB
	GB int64 = 1024 * MB
	TB int64 = 1024 * GB
)

var sizePattern = regexp.MustCompile(`(?i)^(\d+(?:\.\d+)?)\s*([kmgt]?i?b?)?$`)

// ParseSize parses a human-readable size string into bytes.
// Supports formats like: "100", "10k", "10kb", "10K", "10KB", "1.5m", "1mb",
// "1g", "1gb", "1t", "1tb", and the IEC "i" infix forms "10KiB", "10MiB",
// "1.5GiB", "1TiB". Case-insensitive. The "b" suffix is optional.
//
// Note tclaude's units are binary throughout (KB = 1024 bytes), so "10m"
// and "10MiB" parse to the same value — the "i" is accepted for the
// convenience of writing the conventional spelling, not a separate scale.
func ParseSize(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, fmt.Errorf("empty size string")
	}

	matches := sizePattern.FindStringSubmatch(s)
	if matches == nil {
		return 0, fmt.Errorf("invalid size format: %q", s)
	}

	numStr := matches[1]
	unit := strings.ToLower(matches[2])

	// Parse the numeric part
	num, err := strconv.ParseFloat(numStr, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid number: %q", numStr)
	}

	// Determine multiplier based on unit
	var multiplier int64
	switch {
	case unit == "" || unit == "b":
		multiplier = 1
	case strings.HasPrefix(unit, "k"):
		multiplier = KB
	case strings.HasPrefix(unit, "m"):
		multiplier = MB
	case strings.HasPrefix(unit, "g"):
		multiplier = GB
	case strings.HasPrefix(unit, "t"):
		multiplier = TB
	default:
		return 0, fmt.Errorf("unknown unit: %q", unit)
	}

	// Converting a float above the int64 range gives a different wrong number
	// on each CPU architecture, so check before the conversion.
	size := num * float64(multiplier)
	if size >= math.MaxInt64 {
		return 0, fmt.Errorf("size too large: %q", s)
	}
	return int64(size), nil
}

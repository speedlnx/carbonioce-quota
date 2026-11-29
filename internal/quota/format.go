package quota

import (
	"fmt"
	"strconv"
	"strings"
)

// ParseSize parses a byte size string such as "1073741824", "500MB", "10GiB", or "2TB".
// Supports SI (KB, MB, GB, TB) and IEC (KiB, MiB, GiB, TiB) suffixes, case-insensitive.
func ParseSize(raw string) (int64, error) {
	s := strings.TrimSpace(strings.ToUpper(raw))
	if s == "" {
		return 0, fmt.Errorf("empty size")
	}

	units := []struct {
		suffix string
		mult   int64
	}{
		{"TIB", 1024 * 1024 * 1024 * 1024},
		{"GIB", 1024 * 1024 * 1024},
		{"MIB", 1024 * 1024},
		{"KIB", 1024},
		{"TB", 1000 * 1000 * 1000 * 1000},
		{"GB", 1000 * 1000 * 1000},
		{"MB", 1000 * 1000},
		{"KB", 1000},
		{"B", 1},
	}

	for _, u := range units {
		if strings.HasSuffix(s, u.suffix) {
			numPart := strings.TrimSpace(strings.TrimSuffix(s, u.suffix))
			val, err := strconv.ParseFloat(numPart, 64)
			if err != nil || val < 0 {
				return 0, fmt.Errorf("invalid size %q", raw)
			}
			return int64(val * float64(u.mult)), nil
		}
	}

	val, err := strconv.ParseInt(s, 10, 64)
	if err != nil || val < 0 {
		return 0, fmt.Errorf("invalid size %q", raw)
	}
	return val, nil
}

// ParseLimitArg parses "unlimited" or a byte size into a SetLimitField.
func ParseLimitArg(raw string) (SetLimitField, error) {
	if strings.EqualFold(strings.TrimSpace(raw), "unlimited") {
		return SetLimitField{Type: LimitTypeUnlimited}, nil
	}
	b, err := ParseSize(raw)
	if err != nil {
		return SetLimitField{}, err
	}
	return SetLimitField{
		Type:  LimitTypeLimited,
		Value: &b,
	}, nil
}

// FormatBytes formats a byte count in human-readable IEC units.
func FormatBytes(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.2f %ciB", float64(b)/float64(div), "KMGTPE"[exp])
}

// FormatComputedLimit formats an AdminComputedTotalLimit for display.
func FormatComputedLimit(l AdminComputedTotalLimit) string {
	if strings.EqualFold(string(l.Type), string(LimitTypeUnlimited)) {
		if l.Source != "" {
			return fmt.Sprintf("UNLIMITED (%s)", strings.ToUpper(l.Source))
		}
		return "UNLIMITED"
	}
	val := int64(0)
	if l.Value != nil {
		val = *l.Value
	}
	if l.Source != "" {
		return fmt.Sprintf("%s (%s)", FormatBytes(val), strings.ToUpper(l.Source))
	}
	return FormatBytes(val)
}

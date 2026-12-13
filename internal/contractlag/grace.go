package contractlag

import "fmt"

// GraceKey is the contract descriptor's frontmatter key a provider writes to
// declare how long a consumer may stay pinned below the latest major. It rides
// the open `^x_` slot of envelope/v2 (contract.schema.json) and the open
// additionalProperties of v1, so no published schema changes (anti-pattern 21).
const GraceKey = "x_lag_grace_days"

// MaxGraceDays bounds a declared grace: ten years is longer than any contract
// outlives, and a bound keeps `date + grace` away from time overflow.
const MaxGraceDays = 3650

// nullGrace stands for a key that is present with a null value. It is not
// "absent": a provider who wrote `x_lag_grace_days:` and nothing after it made a
// declaration that cannot be judged, never a declaration of no grace.
type nullGrace struct{}

// GraceValue reads the grace declaration off a decoded frontmatter mapping.
// It returns nil when the key is absent and a value ParseGrace refuses when it
// is present but null, so the two readers of the key (the validator and the
// cache) cannot disagree on what absence is.
func GraceValue(frontmatter map[string]any) any {
	value, present := frontmatter[GraceKey]
	if !present {
		return nil
	}
	if value == nil {
		return nullGrace{}
	}
	return value
}

// ParseGrace is the one grammar of x_lag_grace_days: a whole, non-negative
// number of days, at most MaxGraceDays. A nil raw is an absent key
// (declared=false). Any other value that is not such a number is an error,
// never "none": an unreadable declaration is not a declaration of no grace
// (anti-pattern 22).
func ParseGrace(raw any) (days int, declared bool, err error) {
	if raw == nil {
		return 0, false, nil
	}
	var wide int64
	switch value := raw.(type) {
	case int:
		wide = int64(value)
	case int32:
		wide = int64(value)
	case int64:
		wide = value
	case uint64:
		if value > MaxGraceDays {
			return 0, true, graceRangeError(value)
		}
		wide = int64(value)
	default:
		return 0, true, fmt.Errorf("%s must be a whole number of days from 0 to %d, got %v (%T)", GraceKey, MaxGraceDays, raw, raw)
	}
	if wide < 0 || wide > MaxGraceDays {
		return 0, true, graceRangeError(wide)
	}
	return int(wide), true, nil
}

func graceRangeError[N int64 | uint64](value N) error {
	return fmt.Errorf("%s must be a whole number of days from 0 to %d, got %d", GraceKey, MaxGraceDays, value)
}

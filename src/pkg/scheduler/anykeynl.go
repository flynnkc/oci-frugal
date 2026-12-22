package scheduler

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/flynnkc/oci-frugal/src/pkg/action"
	"github.com/flynnkc/oci-frugal/src/pkg/configuration"
)

var (
	_WEEKDAYS map[string]bool = map[string]bool{
		"Monday":    true,
		"Tuesday":   true,
		"Wednesday": true,
		"Thursday":  true,
		"Friday":    true,
	}
	_WEEKENDS map[string]bool = map[string]bool{
		"Saturday": true,
		"Sunday":   true,
	}
)

const (
	_ANYDAY  string = "AnyDay"
	_WEEKDAY string = "WeekDay"
	_WEEKEND string = "Weekend"
	_DAYOFMO string = "DayOfMonth"
)

// AnykeyNL Scheduler inspired by https://github.com/AnykeyNL/OCI-AutoScale and
// aims to have similar ruleset. Intended to run once an hour.
type AnykeyNLScheduler struct {
	loc  *time.Location
	hour int
	dow  string // day of week
	dom  int    // day of month
	dnr  int    // nth day within the month (1..5)
}

// NewAnykeyNLScheduler creates a scheduler using the local system timezone.
func NewAnykeyNLScheduler() Scheduler {
	return NewAnykeyNLSchedulerWithLocation(time.Local)
}

// NewAnykeyNLSchedulerWithLocation creates a scheduler with the provided
// timezone. If loc is nil, time.Local is used.
func NewAnykeyNLSchedulerWithLocation(loc *time.Location) *AnykeyNLScheduler {
	if loc == nil {
		loc = time.Local
	}

	// Determine current time components based on configured scheduler timezone
	return NewAnykeyNLSchedulerAt(time.Now(), loc)
}

// NewAnykeyNLSchedulerAt freezes the evaluation time for a single run.
func NewAnykeyNLSchedulerAt(at time.Time, loc *time.Location) *AnykeyNLScheduler {
	if loc == nil {
		loc = time.Local
	}
	now := at.In(loc)

	return &AnykeyNLScheduler{
		loc:  loc,
		hour: now.Hour(),
		dow:  now.Weekday().String(),
		dom:  now.Day(),
		dnr:  nthInMonth(now),
	}
}

// Evaluate determines an action to take on the resource.
// Input may be either:
//   - string (or []byte / fmt.Stringer): a 24-token schedule, parsed directly
//   - map[string]string or map[string]interface{}: tags to resolve via ActiveSchedule
func (ts AnykeyNLScheduler) Evaluate(input any) (action.Action, error) {
	switch v := input.(type) {
	case string:
		// Direct evaluation of schedule string
		return ts.parseSchedule(v, ts.hour)
	case []byte:
		return ts.parseSchedule(string(v), ts.hour)
	case fmt.Stringer:
		return ts.parseSchedule(v.String(), ts.hour)
	default:
		decision, _, err := ts.EvaluateTags(input)
		return decision, err
	}
}

// EvaluateTags returns the action and the schedule key used to make the decision.
func (ts AnykeyNLScheduler) EvaluateTags(tags any) (action.Action, string, error) {
	active, key, err := ts.activeSchedule(tags)
	if err != nil {
		return action.NULL_ACTION, key, err
	}
	decision, err := ts.parseSchedule(active, ts.hour)
	return decision, key, err
}

// ActiveSchedule determines the active schedule per AnykeyNL priority
// (least -> most specific), with later matches overriding earlier ones:
// AnyDay -> WeekDay/Weekend -> Day-of-week -> Nth day-of-week in month -> DayOfMonth
func (ts AnykeyNLScheduler) ActiveSchedule(tags any) (string, error) {
	active, _, err := ts.activeSchedule(tags)
	return active, err
}

func (ts AnykeyNLScheduler) activeSchedule(tags any) (string, string, error) {
	// Normalize tags into map[string]string
	t, err := toStringMap(tags)
	if err != nil {
		return "", "", err
	}

	active, key := "", ""

	if v, ok := t[_ANYDAY]; ok && strings.TrimSpace(v) != "" {
		active, key = v, _ANYDAY
	}
	if _, ok := _WEEKDAYS[ts.dow]; ok {
		if v, ok := t[_WEEKDAY]; ok && strings.TrimSpace(v) != "" {
			active, key = v, _WEEKDAY
		}
	} else if _, ok := _WEEKENDS[ts.dow]; ok {
		if v, ok := t[_WEEKEND]; ok && strings.TrimSpace(v) != "" {
			active, key = v, _WEEKEND
		}
	}
	if v, ok := t[ts.dow]; ok && strings.TrimSpace(v) != "" { // exact day name
		active, key = v, ts.dow
	}
	nthKey := fmt.Sprintf("%s%d", ts.dow, ts.dnr) // e.g., Monday2
	if v, ok := t[nthKey]; ok && strings.TrimSpace(v) != "" {
		active, key = v, nthKey
	}
	if v, ok := t[_DAYOFMO]; ok && strings.TrimSpace(v) != "" {
		if rep, ok, err := dayOfMonthOverride(v, ts.dom); err != nil {
			return "", _DAYOFMO, err
		} else if ok {
			active, key = rep, _DAYOFMO
		}
	}

	return active, key, nil
}

// SetLocation changes the timezone of the scheduler
func (ts *AnykeyNLScheduler) SetLocation(loc *time.Location) (Scheduler, error) {
	if loc == nil {
		return ts, ErrInvalidTimezone
	}

	return NewAnykeyNLSchedulerWithLocation(loc), nil
}

// Type returns the scheduler type
func (ts *AnykeyNLScheduler) Type() string {
	return configuration.ANYKEYNL_SCHEDULER
}

func (ts AnykeyNLScheduler) parseSchedule(sch string, hour int) (action.Action,
	error) {
	// Default: null action
	act := action.NULL_ACTION

	// Remove inline comment support like "... # comment"
	if idx := strings.Index(sch, "#"); idx >= 0 {
		sch = sch[:idx]
	}

	// Empty or whitespace-only schedule
	sch = strings.TrimSpace(sch)
	if sch == "" {
		return act, nil
	}

	tokens := strings.Split(sch, ",")
	// Enforce exactly 24 tokens
	if len(tokens) != 24 {
		return act, ErrInvalidTokenCount{Expected: 24, Got: len(tokens)}
	}

	// Validate the whole schedule before permitting any power action.
	for i, token := range tokens {
		decision, err := parsePowerToken(strings.TrimSpace(token))
		if err != nil {
			return action.NULL_ACTION, err
		}
		if i == hour {
			act = decision
		}
	}

	return act, nil
}

func parsePowerToken(token string) (action.Action, error) {
	switch token {
	case "0":
		return action.OFF, nil
	case "*":
		return action.NULL_ACTION, nil
	}

	// Only the sign matters, so positive values need not fit into a Go integer.
	digits := strings.TrimLeft(strings.TrimPrefix(token, "+"), "0")
	if digits != "" && strings.Trim(digits, "0123456789") == "" {
		return action.ON, nil
	}
	return action.NULL_ACTION, ErrUnsupportedToken{Token: token}
}

// toStringMap normalizes expected OCI defined tag maps into a map[string]string.
func toStringMap(tags any) (map[string]string, error) {
	switch tt := tags.(type) {
	case map[string]string:
		return tt, nil
	case map[string]interface{}:
		out := make(map[string]string, len(tt))
		for k, v := range tt {
			if v == nil {
				continue
			}
			out[k] = strings.TrimSpace(fmt.Sprint(v))
		}
		return out, nil
	default:
		return nil, ErrInvalidInput{Input: tags}
	}
}

// nthInMonth returns the 1-based occurrence of the weekday within the month for t.
func nthInMonth(t time.Time) int {
	return ((t.Day() - 1) / 7) + 1
}

// dayOfMonthOverride parses a DayOfMonth schedule value like "1:0,15:1" and
// if the current day matches, returns a repeated 24-hour schedule string
// like "1,1,1,..." and true. Otherwise returns "", false.
func dayOfMonthOverride(v string, today int) (string, bool, error) {
	v = strings.TrimSpace(strings.SplitN(v, "#", 2)[0])
	seen := make(map[int]bool)
	active := ""
	for _, pair := range strings.Split(v, ",") {
		kv := strings.Split(pair, ":")
		if len(kv) != 2 {
			return "", false, ErrInvalidToken{
				Token:  pair,
				Reason: "expected day:0, day:<positive integer>, or day:*",
			}
		}
		day, err := strconv.Atoi(strings.TrimSpace(kv[0]))
		value := strings.TrimSpace(kv[1])
		if err != nil || day < 1 || day > 31 || seen[day] {
			return "", false, ErrInvalidToken{
				Token:  pair,
				Reason: "day must be unique and between 1 and 31",
			}
		}
		seen[day] = true
		if _, err := parsePowerToken(value); err != nil {
			return "", false, err
		}
		if day == today {
			active = strings.TrimSuffix(strings.Repeat(value+",", 24), ",")
		}
	}
	return active, active != "", nil
}

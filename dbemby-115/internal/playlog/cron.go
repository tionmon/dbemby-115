package playlog

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// CronSchedule represents a validated standard 5-field cron expression:
// minute (0-59), hour (0-23), day-of-month (1-31), month (1-12), day-of-week (0-6, 0/7=Sun).
type CronSchedule struct {
	Expr      string
	Minute    [60]bool
	Hour      [24]bool
	DayOfMon  [32]bool // 1..31
	Month     [13]bool // 1..12
	DayOfWeek [7]bool  // 0..6
	DomStar   bool
	DowStar   bool
}

// ParseCron5 parses and validates a standard 5-field cron expression (supports *, */n, a-b, a-b/n, lists).
func ParseCron5(expr string) (*CronSchedule, error) {
	fields := strings.Fields(strings.TrimSpace(expr))
	if len(fields) != 5 {
		return nil, fmt.Errorf("Cron 表达式必须为标准 5 字段（分 时 日 月 周），当前为 %d 字段", len(fields))
	}
	s := &CronSchedule{
		Expr:    strings.Join(fields, " "),
		DomStar: fields[2] == "*",
		DowStar: fields[4] == "*",
	}
	if err := parseCronField(fields[0], 0, 59, false, s.Minute[:]); err != nil {
		return nil, fmt.Errorf("分钟字段无效: %w", err)
	}
	if err := parseCronField(fields[1], 0, 23, false, s.Hour[:]); err != nil {
		return nil, fmt.Errorf("小时字段无效: %w", err)
	}
	if err := parseCronField(fields[2], 1, 31, false, s.DayOfMon[:]); err != nil {
		return nil, fmt.Errorf("日期字段无效: %w", err)
	}
	if err := parseCronField(fields[3], 1, 12, false, s.Month[:]); err != nil {
		return nil, fmt.Errorf("月份字段无效: %w", err)
	}
	if err := parseCronField(fields[4], 0, 7, true, s.DayOfWeek[:]); err != nil {
		return nil, fmt.Errorf("星期字段无效: %w", err)
	}
	return s, nil
}

func parseCronField(raw string, minVal, maxVal int, wrapSevenToZero bool, dst []bool) error {
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			return fmt.Errorf("包含空项 %q", raw)
		}
		step := 1
		rangePart := part
		if strings.Contains(part, "/") {
			halves := strings.Split(part, "/")
			if len(halves) != 2 {
				return fmt.Errorf("步长语法错误 %q", part)
			}
			rangePart = halves[0]
			st, err := strconv.Atoi(halves[1])
			if err != nil || st <= 0 {
				return fmt.Errorf("步长必须为正整数 %q", part)
			}
			step = st
		}

		var start, end int
		switch {
		case rangePart == "*":
			start, end = minVal, maxVal
			if wrapSevenToZero && end == 7 {
				end = 6
			}
		case strings.Contains(rangePart, "-"):
			bounds := strings.Split(rangePart, "-")
			if len(bounds) != 2 {
				return fmt.Errorf("区间语法错误 %q", part)
			}
			a, err1 := strconv.Atoi(bounds[0])
			b, err2 := strconv.Atoi(bounds[1])
			if err1 != nil || err2 != nil || a < minVal || b > maxVal || a > b {
				return fmt.Errorf("区间超出范围 [%d,%d]: %q", minVal, maxVal, part)
			}
			start, end = a, b
		default:
			v, err := strconv.Atoi(rangePart)
			if err != nil || v < minVal || v > maxVal {
				return fmt.Errorf("数值超出范围 [%d,%d]: %q", minVal, maxVal, part)
			}
			if strings.Contains(part, "/") {
				start, end = v, maxVal
				if wrapSevenToZero {
					if start == 7 {
						start = 0
					}
					if end == 7 {
						end = 6
					}
				}
			} else {
				start, end = v, v
			}
		}

		for cur := start; cur <= end; cur += step {
			idx := cur
			if wrapSevenToZero && idx == 7 {
				idx = 0
			}
			if idx >= 0 && idx < len(dst) {
				dst[idx] = true
			}
		}
	}
	return nil
}

// Matches reports whether t (truncated to minute) satisfies the 5-field cron schedule.
func (s *CronSchedule) Matches(t time.Time) bool {
	if !s.Month[int(t.Month())] || !s.Hour[t.Hour()] || !s.Minute[t.Minute()] {
		return false
	}
	domOK := s.DayOfMon[t.Day()]
	dowOK := s.DayOfWeek[int(t.Weekday())]
	// Standard POSIX cron semantics: when both DOM and DOW are restricted, either matching triggers.
	if !s.DomStar && !s.DowStar {
		return domOK || dowOK
	}
	return domOK && dowOK
}

// Next returns the next matching minute strictly after after (searches up to 4 years ahead).
// Strictly advances monotonic time across DST spring-forward gaps in negative-offset timezones.
func (s *CronSchedule) Next(after time.Time) (time.Time, bool) {
	cur := after.Truncate(time.Minute).Add(time.Minute)
	limit := cur.AddDate(4, 0, 0)
	const maxSteps = 200000
	for step := 0; step < maxSteps && cur.Before(limit); step++ {
		if !s.Month[int(cur.Month())] {
			next := time.Date(cur.Year(), cur.Month()+1, 1, 0, 0, 0, 0, cur.Location())
			for !next.After(cur) {
				next = next.Add(time.Hour)
			}
			cur = next
			continue
		}
		domOK := s.DayOfMon[cur.Day()]
		dowOK := s.DayOfWeek[int(cur.Weekday())]
		dayMatch := domOK && dowOK
		if !s.DomStar && !s.DowStar {
			dayMatch = domOK || dowOK
		}
		if !dayMatch {
			next := time.Date(cur.Year(), cur.Month(), cur.Day()+1, 0, 0, 0, 0, cur.Location())
			for !next.After(cur) {
				next = next.Add(time.Hour)
			}
			cur = next
			continue
		}
		if !s.Hour[cur.Hour()] {
			next := time.Date(cur.Year(), cur.Month(), cur.Day(), cur.Hour()+1, 0, 0, 0, cur.Location())
			if !next.After(cur) {
				next = cur.Truncate(time.Hour).Add(time.Hour)
			}
			cur = next
			continue
		}
		if !s.Minute[cur.Minute()] {
			cur = cur.Add(time.Minute)
			continue
		}
		return cur, true
	}
	return time.Time{}, false
}

package plugins

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/CorrectRoadH/Files/plugins/sdk"
)

type cronField struct {
	bits uint64
	star bool
}

type Cron [5]cronField

func ParseCron(expression string) (Cron, error) {
	var cron Cron
	fields := strings.Fields(expression)
	if len(expression) > 128 || len(fields) != len(cron) {
		return cron, ErrInvalid
	}
	minimum := [...]int{0, 0, 1, 1, 0}
	maximum := [...]int{59, 23, 31, 12, 7}
	for i, field := range fields {
		names := []string(nil)
		switch i {
		case 3:
			names = []string{"", "JAN", "FEB", "MAR", "APR", "MAY", "JUN", "JUL", "AUG", "SEP", "OCT", "NOV", "DEC"}
		case 4:
			names = strings.Fields("SUN MON TUE WED THU FRI SAT")
		}
		parsed, err := parseCronField(field, minimum[i], maximum[i], names)
		if err != nil {
			return cron, err
		}
		cron[i] = parsed
	}
	return cron, nil
}

func parseCronField(field string, min, max int, names []string) (cronField, error) {
	var parsed cronField
	number := func(s string) (int, error) {
		if s != "" {
			if index := slices.Index(names, strings.ToUpper(s)); index >= 0 {
				return index, nil
			}
		}
		if s == "" || strings.IndexFunc(s, func(r rune) bool { return r < '0' || r > '9' }) >= 0 {
			return 0, ErrInvalid
		}
		return strconv.Atoi(s)
	}
	for _, part := range strings.Split(field, ",") {
		rule, divisor, hasStep := strings.Cut(part, "/")
		step := 1
		if hasStep {
			var err error
			step, err = strconv.Atoi(divisor)
			if err != nil || step < 1 || step > max-min+1 || strings.HasPrefix(divisor, "+") {
				return parsed, ErrInvalid
			}
		}
		start, end := min, max
		if rule == "*" {
			parsed.star = true
		} else {
			first, last, hasRange := strings.Cut(rule, "-")
			var err error
			start, err = number(first)
			if err != nil {
				return parsed, ErrInvalid
			}
			if hasRange {
				end, err = number(last)
				if err != nil {
					return parsed, ErrInvalid
				}
			} else if !hasStep {
				end = start
			}
			if start < min || end > max || end < start {
				return parsed, ErrInvalid
			}
		}
		for value := start; value <= end; value += step {
			parsed.bits |= uint64(1) << value
		}
	}
	return parsed, nil
}

func (c Cron) Matches(t time.Time) bool {
	t = t.UTC()
	has := func(index, value int) bool { return c[index].bits&(uint64(1)<<value) != 0 }
	day := has(2, t.Day())
	weekday := has(4, int(t.Weekday())) || t.Weekday() == time.Sunday && has(4, 7)
	daysMatch := day || weekday
	if c[2].star || c[4].star {
		daysMatch = day && weekday
	}
	return daysMatch && has(0, t.Minute()) && has(1, t.Hour()) && has(3, int(t.Month()))
}

func validSchedules(p Package) bool {
	if len(p.Schedules) > 32 || len(p.Schedules) != 0 && !slices.Contains(p.Permissions, "schedule") {
		return false
	}
	seen := make(map[string]bool)
	for _, schedule := range p.Schedules {
		if !idPattern.MatchString(schedule.ID) || seen[schedule.ID] ||
			!validText(schedule.Label, 128) || len(schedule.Description) > 1024 {
			return false
		}
		if _, err := ParseCron(schedule.DefaultCron); err != nil {
			return false
		}
		seen[schedule.ID] = true
	}
	return true
}

type ScheduleKey struct {
	User, Plugin, Revision, ID string
}

type ScheduleConfig struct {
	sdk.Schedule
	Enabled bool   `json:"enabled"`
	Cron    string `json:"cron"`
}

type ScheduledTask struct {
	ScheduleKey
	Cron string
}

func (m *Manager) ScheduleConfigs(ctx context.Context, key ScheduleKey, specs []sdk.Schedule) ([]ScheduleConfig, error) {
	rows, err := m.db.QueryContext(ctx, `SELECT schedule_id, cron, enabled FROM files_plugin_schedules
		WHERE username=$1 AND plugin=$2 AND revision=$3`, key.User, key.Plugin, key.Revision)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	configs := make(map[string]ScheduleConfig)
	for rows.Next() {
		var id string
		var cfg ScheduleConfig
		if err := rows.Scan(&id, &cfg.Cron, &cfg.Enabled); err != nil {
			return nil, err
		}
		configs[id] = cfg
	}
	result := make([]ScheduleConfig, 0, len(specs))
	for _, spec := range specs {
		cfg, ok := configs[spec.ID]
		if !ok {
			cfg.Cron = spec.DefaultCron
		}
		cfg.Schedule = spec
		result = append(result, cfg)
	}
	return result, rows.Err()
}

func (m *Manager) SetSchedule(ctx context.Context, key ScheduleKey, cron string, enabled bool) error {
	if _, err := ParseCron(cron); err != nil {
		return err
	}
	cron = strings.Join(strings.Fields(cron), " ")
	result, err := m.db.ExecContext(ctx, `INSERT INTO files_plugin_schedules(username,plugin,revision,schedule_id,cron,enabled)
		SELECT $1,$2,$3,$4,$5,CAST($6 AS BOOLEAN) WHERE EXISTS (SELECT 1 FROM files_extensions WHERE username=$1 AND id=$2 AND revision=$3 AND enabled=1)
		ON CONFLICT(username,plugin,schedule_id) DO UPDATE SET cron=excluded.cron,enabled=excluded.enabled,revision=excluded.revision`,
		key.User, key.Plugin, key.Revision, key.ID, cron, enabled)
	if err != nil {
		return err
	}
	if changed, err := result.RowsAffected(); err != nil || changed != 1 {
		return ErrStale
	}
	return nil
}

func (m *Manager) DueSchedules(ctx context.Context, now time.Time) ([]ScheduledTask, error) {
	rows, err := m.db.QueryContext(ctx, `SELECT t.username,t.plugin,t.revision,t.schedule_id,t.cron FROM files_plugin_schedules t
		JOIN files_extensions e ON e.username=t.username AND e.id=t.plugin AND e.revision=t.revision
		WHERE t.enabled AND e.enabled=1 AND t.last_minute < $1`, now.Unix()/60)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tasks []ScheduledTask
	for rows.Next() {
		var task ScheduledTask
		if err := rows.Scan(&task.User, &task.Plugin, &task.Revision, &task.ID, &task.Cron); err != nil {
			return nil, err
		}
		if cron, err := ParseCron(task.Cron); err == nil && cron.Matches(now) {
			tasks = append(tasks, task)
		}
	}
	return tasks, rows.Err()
}

var ErrScheduleBusy = errors.New("定时任务正在运行或调度状态已变化")

// ClaimSchedule shares a durable lease between timer ticks, manual runs and
// server instances. A token prevents an expired runner releasing a newer lease.
func (m *Manager) ClaimSchedule(ctx context.Context, task ScheduledTask, defaultCron string, tick, now time.Time, timeout time.Duration) (func(context.Context) error, error) {
	key := task.ScheduleKey
	manual := tick.IsZero()
	if manual {
		_, err := m.db.ExecContext(ctx, `INSERT INTO files_plugin_schedules(username,plugin,revision,schedule_id,cron,enabled)
			SELECT $1,$2,$3,$4,$5,FALSE WHERE EXISTS (SELECT 1 FROM files_extensions WHERE username=$1 AND id=$2 AND revision=$3 AND enabled=1)
			ON CONFLICT(username,plugin,schedule_id) DO UPDATE SET revision=excluded.revision,cron=excluded.cron,enabled=FALSE
			WHERE files_plugin_schedules.revision<>excluded.revision`, key.User, key.Plugin, key.Revision, key.ID, defaultCron)
		if err != nil {
			return nil, err
		}
	}
	token := newOpaqueToken()
	result, err := m.db.ExecContext(ctx, `UPDATE files_plugin_schedules SET lease=$1, lease_until=$2,
		last_minute=CASE WHEN $3 THEN last_minute ELSE $4 END
		WHERE username=$5 AND plugin=$6 AND revision=$7 AND schedule_id=$8 AND lease_until <= $9
		AND ($3 OR (enabled AND last_minute < $4 AND cron=$10))
		AND EXISTS (SELECT 1 FROM files_extensions WHERE username=$5 AND id=$6 AND revision=$7 AND enabled=1)`,
		token, now.Add(timeout+time.Minute).Unix(), manual, tick.Unix()/60, key.User, key.Plugin, key.Revision, key.ID, now.Unix(), task.Cron)
	if err != nil {
		return nil, err
	}
	if changed, err := result.RowsAffected(); err != nil || changed != 1 {
		return nil, ErrScheduleBusy
	}
	return func(ctx context.Context) error {
		_, err := m.db.ExecContext(ctx, `UPDATE files_plugin_schedules SET lease='',lease_until=0
			WHERE username=$1 AND plugin=$2 AND schedule_id=$3 AND lease=$4`, key.User, key.Plugin, key.ID, token)
		return err
	}, nil
}

func resetSchedules(ctx context.Context, tx *sql.Tx, user, plugin string) error {
	_, err := tx.ExecContext(ctx, `UPDATE files_plugin_schedules SET enabled=FALSE,revision='' WHERE username=$1 AND plugin=$2`, user, plugin)
	return err
}

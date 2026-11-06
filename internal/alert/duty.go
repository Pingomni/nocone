package alert

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Pingomni/nocone/internal/auth"
)

// Duty is when a channel is on call. Outside these windows it isn't sent new alerts, so that
// a team's channel is quiet at night while the on-call engineer's is not. Windows are read in
// the timezone given, so they follow summer time.
type Duty struct {
	TZ      string       `json:"tz"`
	Windows []DutyWindow `json:"windows"`
}

// DutyWindow is a span of time on some days of the week, 1 for Monday to 7 for Sunday. One whose
// end is before its start runs overnight; one that starts and ends at the same time lasts all day.
type DutyWindow struct {
	Days []int  `json:"days"`
	From string `json:"from"`
	To   string `json:"to"`
}

const maxDutyWindows = 14

func (d *Duty) check() error {
	if d == nil {
		return nil
	}
	if len(d.Windows) == 0 {
		return auth.FormError("Add at least one time the channel is on call, or choose Always.")
	}
	if len(d.Windows) > maxDutyWindows {
		return auth.FormError(fmt.Sprintf("A channel can have up to %d on-call times.", maxDutyWindows))
	}
	if d.TZ == "" {
		d.TZ = "UTC"
	}
	if _, err := time.LoadLocation(d.TZ); err != nil {
		return auth.FormError("Choose a timezone from the list.")
	}
	for i, w := range d.Windows {
		if len(w.Days) == 0 {
			return auth.FormError("Each on-call time needs at least one day.")
		}
		days := []int{}
		for _, day := range w.Days {
			if day < 1 || day > 7 {
				return auth.FormError("Days run from Monday to Sunday.")
			}
			if !slices.Contains(days, day) {
				days = append(days, day)
			}
		}
		slices.Sort(days)
		for _, t := range []string{w.From, w.To} {
			if _, err := time.Parse("15:04", t); err != nil {
				return auth.FormError("Times are written like 08:00 or 18:30.")
			}
		}
		d.Windows[i].Days = days
	}
	return nil
}

// checkZone makes sure the database knows the timezone too, as it decides who is on duty.
func (d *Duty) checkZone(ctx context.Context, tx pgx.Tx) error {
	if d == nil {
		return nil
	}
	var ok bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_timezone_names WHERE name = $1)`, d.TZ).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return auth.FormError("Choose a timezone from the list.")
	}
	return nil
}

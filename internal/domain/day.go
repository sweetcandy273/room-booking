package domain

import "time"

const dateLayout = "2006-01-02"

// DayRange returns the half-open UTC interval [from, to) covering the calendar
// day `date` (YYYY-MM-DD) in loc. The next midnight is computed with AddDate
// so days of 23 or 25 hours (DST) are handled.
func DayRange(date string, loc *time.Location) (from, to time.Time, err error) {
	if loc == nil {
		loc = time.UTC
	}
	d, perr := time.ParseInLocation(dateLayout, date, loc)
	if perr != nil {
		v := &ValidationError{}
		v.Add("date", "must be a valid date in YYYY-MM-DD format")
		return time.Time{}, time.Time{}, v
	}
	if d.UTC().Year() > MaxYear {
		// Same bound as booking instants: keeps the query range inside what the
		// databases store (MySQL DATETIME ends at year 9999).
		v := &ValidationError{}
		v.Add("date", "must be before the year 9999")
		return time.Time{}, time.Time{}, v
	}
	return d.UTC(), d.AddDate(0, 0, 1).UTC(), nil
}

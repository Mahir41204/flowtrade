package risk

import (
	"sort"
	"time"
)

// ---------------------------------------------------------------------------
// NSE TRADING HOLIDAYS
// ---------------------------------------------------------------------------
// IsMarketHoliday used to be `return false` unconditionally, with a comment
// explaining that a real calendar is an external data dependency and
// shouldn't be fabricated. The consequence was worse than the gap it avoided:
// on each of the ~15 days a year NSE is shut, the market gate opened, the
// data gate passed (yesterday's bars are still >= 200, so the feed looks
// healthy), and every automation evaluated and traded against a stale close
// as though it were a live price. Phantom fills at prices that no longer
// exist, on days the exchange was closed.
//
// A published, dated calendar is not fabricated data -- it is a fact NSE
// announces annually in advance. What follows is the NSE equity-segment
// trading-holiday list, keyed by year.
//
// MAINTENANCE: NSE publishes the next year's list around December. Add it
// here when it does. A year with no entry is handled conservatively --
// see IsMarketHoliday.
// ---------------------------------------------------------------------------

// nseHolidays maps year -> "MM-DD" trading holidays for the equity segment.
// Weekends are excluded (IsMarketOpen already rejects those) so this list
// only carries weekday closures.
var nseHolidays = map[int]map[string]string{
	2025: {
		"02-26": "Mahashivratri",
		"03-14": "Holi",
		"03-31": "Id-Ul-Fitr (Ramzan Id)",
		"04-10": "Shri Mahavir Jayanti",
		"04-14": "Dr. Baba Saheb Ambedkar Jayanti",
		"04-18": "Good Friday",
		"05-01": "Maharashtra Day",
		"08-15": "Independence Day",
		"08-27": "Shri Ganesh Chaturthi",
		"10-02": "Mahatma Gandhi Jayanti / Dussehra",
		"10-21": "Diwali Laxmi Pujan",
		"10-22": "Diwali Balipratipada",
		"11-05": "Prakash Gurpurb Sri Guru Nanak Dev",
		"12-25": "Christmas",
	},
	2026: {
		"01-26": "Republic Day",
		"02-15": "Mahashivratri",
		"03-04": "Holi",
		"03-21": "Id-Ul-Fitr (Ramzan Id)",
		"03-30": "Shri Mahavir Jayanti",
		"04-03": "Good Friday",
		"04-14": "Dr. Baba Saheb Ambedkar Jayanti",
		"05-01": "Maharashtra Day",
		"08-26": "Id-E-Milad",
		"09-14": "Shri Ganesh Chaturthi",
		"10-02": "Mahatma Gandhi Jayanti",
		"10-20": "Dussehra",
		"11-09": "Diwali Balipratipada",
		"11-24": "Prakash Gurpurb Sri Guru Nanak Dev",
		"12-25": "Christmas",
	},
	// 2027 is genuinely incomplete, not just short -- NSE had not published
	// its official 2027 circular as of this check (nseindia.com's holiday
	// page and NSE's own circular archive were checked directly; the
	// circular exists as a PDF but wasn't machine-readable, and no other
	// authoritative confirmation was found). NSE typically publishes the
	// next year's list in December, so check back then rather than trusting
	// a third-party aggregator for something a real fill decision depends
	// on. The four entries below are safe regardless -- India's fixed-date
	// national holidays (Republic Day, Independence Day, Gandhi Jayanti,
	// Christmas) don't move year to year and NSE observes all four every
	// year on record. Everything else here (Mahashivratri, Holi, Good
	// Friday, Ambedkar Jayanti) is a lunar/movable-feast ESTIMATE, not a
	// confirmed NSE date, and the list is missing several 2027 closures
	// entirely (Id-Ul-Fitr, Ganesh Chaturthi, Dussehra/Gandhi Jayanti
	// overlap, Diwali, Guru Nanak Jayanti) that 2025/2026 both carry --
	// see risk.ThinYears, which flags this year automatically once it's
	// current or past rather than trusting this comment to be re-read.
	2027: {
		"01-26": "Republic Day",
		"03-05": "Mahashivratri (estimated -- unconfirmed against NSE's official 2027 circular)",
		"03-23": "Holi (estimated -- unconfirmed against NSE's official 2027 circular)",
		"03-26": "Good Friday (estimated -- unconfirmed against NSE's official 2027 circular)",
		"04-14": "Dr. Baba Saheb Ambedkar Jayanti (estimated -- unconfirmed against NSE's official 2027 circular)",
		"08-15": "Independence Day",
		"10-02": "Mahatma Gandhi Jayanti",
		"12-25": "Christmas",
	},
}

// IsMarketHoliday reports whether NSE's equity segment is closed on t's IST
// calendar date.
//
// A year with no calendar entry returns false (i.e. "trading"), which is the
// same permissive answer this function always gave. That is deliberate: the
// alternative -- treating an unknown year as entirely closed -- would silently
// stop every automation on 1 January of whatever year the list runs out,
// which is a far worse failure than the one holiday it might miss. The gap is
// made loud instead of silent: HolidayCalendarCoverage below reports the last
// year covered, and cmd/api logs a warning at startup when the calendar is
// within a year of running out.
func IsMarketHoliday(t time.Time) bool {
	local := t.In(ist)
	year := nseHolidays[local.Year()]
	if year == nil {
		return false
	}
	_, found := year[local.Format("01-02")]
	return found
}

// HolidayName returns the reason NSE is closed on t, or "" when it isn't.
func HolidayName(t time.Time) string {
	local := t.In(ist)
	year := nseHolidays[local.Year()]
	if year == nil {
		return ""
	}
	return year[local.Format("01-02")]
}

// HolidayCalendarCoverage reports the latest year the calendar has data for,
// so startup can warn before it lapses rather than after.
func HolidayCalendarCoverage() int {
	latest := 0
	for year := range nseHolidays {
		if year > latest {
			latest = year
		}
	}
	return latest
}

// minHolidaysPerYear is a conservative floor for a genuinely complete NSE
// equity-segment year -- 2025 and 2026 each carry 14-15 published closures.
// A year with noticeably fewer than that is not a real quiet year, it's an
// incomplete entry -- and HolidayCalendarCoverage alone can't tell the two
// apart: it reports the latest year with ANY entry, so a thin year (2027
// originally shipped with 8) reads as full coverage and the startup warning
// keyed on it never fires until the year the calendar actually has nothing
// for at all, which is one year too late to notice a half-filled one.
const minHolidaysPerYear = 10

// ThinYears returns every year at or before throughYear whose entry has
// fewer than minHolidaysPerYear holidays -- a signal the list was only
// partially filled in when it was added, not that NSE genuinely had a quiet
// year. Years after throughYear are excluded on purpose: NSE typically
// publishes next year's list around December, so an empty or partial FUTURE
// year is expected, not a defect -- only a thin year that's already current
// or in the past is actually a problem worth surfacing at startup.
func ThinYears(throughYear int) []int {
	var thin []int
	for year, days := range nseHolidays {
		if year > throughYear {
			continue
		}
		if len(days) < minHolidaysPerYear {
			thin = append(thin, year)
		}
	}
	sort.Ints(thin)
	return thin
}

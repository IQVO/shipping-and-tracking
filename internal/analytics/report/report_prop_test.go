package report_test

import (
	"errors"
	"math"
	"slices"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/shipping-and-tracking/internal/analytics/report"
)

// Stateless properties (Hughes kinds) of the analytics report rules: a reference oracle and invariants for
// Percentile, postconditions for the rates, invariants and a metamorphic relation for DeliveryOutcomes,
// and the day-range rules of ParseRange restated from ADR 0012 (both bounds inclusive, 30-day default,
// at most 366 days).

// propNaivePercentile is a deliberately plain percentile_cont: insertion sort, then interpolate between the
// two closest ranks.
func propNaivePercentile(values []float64, p float64) float64 {
	if len(values) == 0 {
		return 0
	}
	s := append([]float64(nil), values...)
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
	rank := p * float64(len(s)-1)
	lo := int(rank)
	if lo == len(s)-1 {
		return s[lo]
	}
	return s[lo] + (s[lo+1]-s[lo])*(rank-float64(lo))
}

func propPercentileInput(t *rapid.T) ([]float64, float64) {
	ints := rapid.SliceOfN(rapid.IntRange(0, 12), 0, 12).Draw(t, "values")
	values := make([]float64, len(ints))
	for i, v := range ints {
		values[i] = float64(v)
	}
	p := rapid.OneOf(rapid.SampledFrom([]float64{0, 0.25, 0.5, 0.9, 1}), rapid.Float64Range(0, 1)).Draw(t, "p")
	return values, p
}

// TestPercentileAgreesWithANaiveOracleProp: Percentile equals the naive oracle, lies between the minimum and
// the maximum, is the minimum at 0 and the maximum at 1, does not depend on the input order, does not
// modify its input, and an empty input is 0.
func TestPercentileAgreesWithANaiveOracleProp(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		values, p := propPercentileInput(rt)
		before := append([]float64(nil), values...)
		got := report.Percentile(values, p)
		if want := propNaivePercentile(values, p); math.Abs(got-want) > 1e-9 {
			rt.Fatalf("Percentile(%v, %v) = %v, the naive oracle says %v", values, p, got, want)
		}
		if !slices.Equal(values, before) {
			rt.Fatalf("Percentile modified its input: %v -> %v", before, values)
		}
		if len(values) == 0 {
			if got != 0 {
				rt.Fatalf("Percentile of nothing = %v", got)
			}
			return
		}
		lo, hi := slices.Min(values), slices.Max(values)
		if got < lo || got > hi || report.Percentile(values, 0) != lo || report.Percentile(values, 1) != hi {
			rt.Fatalf("Percentile(%v, %v) = %v outside [%v, %v] or wrong at the ends", values, p, got, lo, hi)
		}
		rev := slices.Clone(values)
		slices.Reverse(rev)
		if report.Percentile(rev, p) != got {
			rt.Fatalf("Percentile depends on the input order: %v vs %v", values, rev)
		}
	})
}

// TestRateAndMeanAttemptsProp: Rate is 0 without a positive denominator and num/den otherwise; MeanAttempts
// is nil without a delivery and (delivered+failed)/delivered otherwise, so at least 1 for failed >= 0.
func TestRateAndMeanAttemptsProp(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		num := rapid.IntRange(-3, 50).Draw(rt, "num")
		den := rapid.IntRange(-3, 50).Draw(rt, "den")
		want := 0.0
		if den > 0 {
			want = float64(num) / float64(den)
		}
		if got := report.Rate(num, den); got != want {
			rt.Fatalf("Rate(%d, %d) = %v, want %v", num, den, got, want)
		}
		failed := rapid.IntRange(0, 50).Draw(rt, "failed")
		m := report.MeanAttempts(den, failed)
		switch {
		case den <= 0 && m != nil:
			rt.Fatalf("MeanAttempts(%d, %d) = %v, want nil", den, failed, *m)
		case den > 0 && (m == nil || *m != float64(den+failed)/float64(den) || *m < 1):
			rt.Fatalf("MeanAttempts(%d, %d) = %v", den, failed, m)
		}
	})
}

func propOutcomeDay(t *rapid.T, i int) report.OutcomeDay {
	delivered := rapid.IntRange(0, 20).Draw(t, "delivered")
	return report.OutcomeDay{
		Day: time.Date(2026, 11, 1+i, 0, 0, 0, 0, time.UTC), Delivered: delivered,
		FirstAttemptDelivered: rapid.IntRange(0, delivered).Draw(t, "first"), FailedAttempts: rapid.IntRange(0, 20).Draw(t, "failedAttempts"),
		Returned: rapid.IntRange(0, 20).Draw(t, "returned"), Lost: rapid.IntRange(0, 20).Draw(t, "lost"),
	}
}

// TestDeliveryOutcomesKPIsProp: one row per day in order, Resolved is delivered + returned + lost, each rate
// is its count over Resolved (0 with nothing resolved) and the three rates never sum above 1; scaling every
// count of a day by k leaves its rates unchanged (metamorphic).
func TestDeliveryOutcomesKPIsProp(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		days := make([]report.OutcomeDay, rapid.IntRange(0, 5).Draw(rt, "days"))
		for i := range days {
			days[i] = propOutcomeDay(rt, i)
		}
		rows := report.DeliveryOutcomes(days)
		if rows == nil || len(rows) != len(days) {
			rt.Fatalf("DeliveryOutcomes(%d days) = %d rows (nil %v)", len(days), len(rows), rows == nil)
		}
		k := rapid.IntRange(2, 5).Draw(rt, "k")
		for i, r := range rows {
			propCheckOutcomeRow(rt, i, r, days[i], k)
		}
	})
}

// propCheckOutcomeRow checks one derived row against its day and against the same day scaled by k.
func propCheckOutcomeRow(rt *rapid.T, i int, r report.OutcomeRow, d report.OutcomeDay, k int) {
	res := d.Delivered + d.Returned + d.Lost
	if r.OutcomeDay != d || r.Resolved != res || r.FirstAttemptSuccessRate != report.Rate(d.FirstAttemptDelivered, res) ||
		r.LostRate != report.Rate(d.Lost, res) || r.ReturnToSenderRate != report.Rate(d.Returned, res) {
		rt.Fatalf("row %d = %+v for %+v", i, r, d)
	}
	if (d.Delivered == 0) != (r.MeanAttempts == nil) || (r.MeanAttempts != nil && *r.MeanAttempts != float64(d.Delivered+d.FailedAttempts)/float64(d.Delivered)) {
		rt.Fatalf("row %d mean attempts %v for %+v", i, r.MeanAttempts, d)
	}
	if sum := r.FirstAttemptSuccessRate + r.LostRate + r.ReturnToSenderRate; sum > 1+1e-9 {
		rt.Fatalf("row %d rates sum to %v", i, sum)
	}
	scaled := report.DeliveryOutcomes([]report.OutcomeDay{{Delivered: k * d.Delivered, FirstAttemptDelivered: k * d.FirstAttemptDelivered,
		FailedAttempts: k * d.FailedAttempts, Returned: k * d.Returned, Lost: k * d.Lost}})[0]
	if math.Abs(scaled.LostRate-r.LostRate) > 1e-12 || math.Abs(scaled.ReturnToSenderRate-r.ReturnToSenderRate) > 1e-12 ||
		math.Abs(scaled.FirstAttemptSuccessRate-r.FirstAttemptSuccessRate) > 1e-12 {
		rt.Fatalf("scaling day %d by %d changed its rates: %+v vs %+v", i, k, scaled, r)
	}
}

// propRangeCase draws the two query values (a bound may be omitted) and the days the rules say they mean.
func propRangeCase(rt *rapid.T) (from, to string, first, last time.Time) {
	today := time.Date(2026, 11, 8, 0, 0, 0, 0, time.UTC)
	last = today.AddDate(0, 0, rapid.IntRange(-400, 400).Draw(rt, "lastOffset"))
	length := rapid.OneOf(rapid.SampledFrom([]int{-1, 0, 1, 30, 365, 366, 367}), rapid.IntRange(-5, 400)).Draw(rt, "days")
	first = last.AddDate(0, 0, 1-length)
	from, to = first.Format("2006-01-02"), last.Format("2006-01-02")
	omit := rapid.SampledFrom([]string{"none", "none", "from", "to", "both"}).Draw(rt, "omit")
	if omit == "from" || omit == "both" {
		from, first = "", last.AddDate(0, 0, -29)
	}
	if omit == "to" || omit == "both" {
		to, last = "", today
		if omit == "both" {
			first = today.AddDate(0, 0, -29)
		}
	}
	return from, to, first, last
}

// TestParseRangeDayRulesProp: for explicit days, a range of 1 to 366 days is [from 00:00, to+1 00:00) in UTC
// and names the same two days back; from after to is ErrInvertedRange; 367 days or more is
// ErrRangeTooLarge; an omitted bound defaults to the 30 days ending on to (or today) and to today.
func TestParseRangeDayRulesProp(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		from, to, first, last := propRangeCase(rt)
		r, err := report.ParseRange(from, to, now)
		days := int(last.Sub(first)/(24*time.Hour)) + 1
		switch {
		case first.After(last):
			if !errors.Is(err, report.ErrInvertedRange) || !report.IsParameterError(err) {
				rt.Fatalf("ParseRange(%q, %q) = %v, want ErrInvertedRange", from, to, err)
			}
		case days > 366:
			if !errors.Is(err, report.ErrRangeTooLarge) || !report.IsParameterError(err) {
				rt.Fatalf("ParseRange(%q, %q) over %d days = %v, want ErrRangeTooLarge", from, to, days, err)
			}
		case err != nil || !r.From.Equal(first) || !r.To.Equal(last.AddDate(0, 0, 1)) || r.FirstDay() != first.Format("2006-01-02") ||
			r.LastDay() != last.Format("2006-01-02"):
			rt.Fatalf("ParseRange(%q, %q) = %+v, %v; want %v..%v", from, to, r, err, first, last)
		}
	})
}

// FuzzParseRange: any two query values either yield a parameter error (a 400, never a server error) or a
// range of whole UTC days, From before To, at most 366 days long.
func FuzzParseRange(f *testing.F) {
	f.Add("2026-11-01", "2026-11-08")
	f.Add("", "")
	f.Add("2026-11-09", "2026-11-08")
	f.Add("2025-01-01", "2026-01-02")
	f.Add("2026-02-30", "x")
	f.Add("0000-01-01", "9999-12-31")
	f.Fuzz(func(t *testing.T, from, to string) {
		r, err := report.ParseRange(from, to, now)
		if err != nil {
			if !report.IsParameterError(err) {
				t.Fatalf("ParseRange(%q, %q) = %v, not a parameter error", from, to, err)
			}
			return
		}
		days := r.To.Sub(r.From) / (24 * time.Hour)
		if r.From.Location() != time.UTC || r.To.Location() != time.UTC || !r.From.Before(r.To) || days < 1 || days > 366 ||
			r.From.Truncate(24*time.Hour) != r.From || r.To.Sub(r.From)%(24*time.Hour) != 0 {
			t.Fatalf("ParseRange(%q, %q) = %+v (%d days)", from, to, r, days)
		}
	})
}

// TestComputeFreshnessLagProp: no event applied is no freshness; otherwise AsOf is the instant in UTC and the
// lag is now - asOf in seconds, never negative (clock skew reads as 0).
func TestComputeFreshnessLagProp(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		now := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
		if f := report.ComputeFreshness(nil, now); f.AsOf != nil || f.LagSeconds != nil {
			rt.Fatalf("ComputeFreshness(nil) = %+v", f)
		}
		asOf := now.Add(time.Duration(rapid.IntRange(-3600, 3600).Draw(rt, "offsetS")) * time.Second).In(time.FixedZone("z", -3*3600))
		f := report.ComputeFreshness(&asOf, now)
		want := math.Max(0, now.Sub(asOf).Seconds())
		if f.AsOf == nil || f.LagSeconds == nil || !f.AsOf.Equal(asOf) || f.AsOf.Location() != time.UTC || *f.LagSeconds != want {
			rt.Fatalf("ComputeFreshness(%v) = %+v, want lag %v", asOf, f, want)
		}
	})
}

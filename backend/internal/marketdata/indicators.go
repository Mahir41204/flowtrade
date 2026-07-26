package marketdata

import "math"

// This file contains pure, side-effect-free indicator math shared by every
// strategy in strategies.go. Every function operates on plain float64 slices
// or []Candle so it can be unit-tested independently of the database/engine.

// SMA returns the simple moving average of the last `period` values.
// If there isn't enough history yet, it degrades to an average of what's
// available rather than panicking or returning a misleading zero.
func SMA(values []float64, period int) float64 {
	if len(values) == 0 {
		return 0
	}
	if len(values) < period {
		period = len(values)
	}
	var sum float64
	for i := len(values) - period; i < len(values); i++ {
		sum += values[i]
	}
	return sum / float64(period)
}

// RSI computes the classic Wilder Relative Strength Index over `period`
// samples (period=2 for Connors RSI(2), period=14 for the conventional
// version). Returns 50 (neutral) when there isn't enough history.
func RSI(closes []float64, period int) float64 {
	if len(closes) < period+1 {
		return 50
	}
	var gains, losses float64
	for i := len(closes) - period; i < len(closes); i++ {
		d := closes[i] - closes[i-1]
		if d > 0 {
			gains += d
		} else {
			losses -= d
		}
	}
	if losses == 0 {
		if gains == 0 {
			return 50
		}
		return 100
	}
	rs := gains / losses
	return 100 - (100 / (1 + rs))
}

// TrailingReturn returns the percentage return between the close
// `daysAgo` trading samples back and the close `skipDays` samples back
// from the end of the series (skipDays=0 means "up to the most recent
// close"). This implements the "12-1" style skip-month convention used by
// Strategy 1 when skipDays > 0, and a plain trailing return when skipDays=0.
func TrailingReturn(closes []float64, daysAgo int, skipDays int) float64 {
	n := len(closes)
	if n == 0 {
		return 0
	}
	endIdx := n - 1 - skipDays
	startIdx := n - 1 - daysAgo
	if endIdx < 0 {
		endIdx = 0
	}
	if startIdx < 0 {
		startIdx = 0
	}
	if closes[startIdx] == 0 {
		return 0
	}
	return (closes[endIdx] - closes[startIdx]) / closes[startIdx] * 100
}

// AnnualizedVolatility computes the standard deviation of daily log returns
// over the trailing `period` samples, annualized by sqrt(252). This is the
// ranking signal for the Low-Volatility Factor strategy (Strategy 8).
func AnnualizedVolatility(closes []float64, period int) float64 {
	if len(closes) < 2 {
		return 0
	}
	if len(closes) < period+1 {
		period = len(closes) - 1
	}
	start := len(closes) - period - 1
	if start < 0 {
		start = 0
	}
	var rets []float64
	for i := start + 1; i < len(closes); i++ {
		if closes[i-1] == 0 {
			continue
		}
		rets = append(rets, math.Log(closes[i]/closes[i-1]))
	}
	if len(rets) < 2 {
		return 0
	}
	mean := 0.0
	for _, r := range rets {
		mean += r
	}
	mean /= float64(len(rets))
	var variance float64
	for _, r := range rets {
		variance += (r - mean) * (r - mean)
	}
	variance /= float64(len(rets) - 1)
	return math.Sqrt(variance) * math.Sqrt(252) * 100 // annualized, as a percentage
}

// ATR computes the Average True Range over `period` candles — the
// volatility unit driving Donchian/Turtle-style position sizing and stops.
func ATR(candles []Candle, period int) float64 {
	if len(candles) < 2 {
		return 0
	}
	if len(candles) < period+1 {
		period = len(candles) - 1
	}
	var trs []float64
	for i := len(candles) - period; i < len(candles); i++ {
		if i <= 0 {
			continue
		}
		prevClose := candles[i-1].Close
		tr := math.Max(candles[i].High-candles[i].Low,
			math.Max(math.Abs(candles[i].High-prevClose), math.Abs(candles[i].Low-prevClose)))
		trs = append(trs, tr)
	}
	if len(trs) == 0 {
		return 0
	}
	var sum float64
	for _, v := range trs {
		sum += v
	}
	return sum / float64(len(trs))
}

// DonchianHigh / DonchianLow return the highest high / lowest low over the
// trailing `period` candles, EXCLUDING the current (most recent) candle —
// this is the standard Turtle-system convention: today's close is compared
// against the channel formed by the preceding N days, not including today.
func DonchianHigh(candles []Candle, period int) float64 {
	n := len(candles)
	if n < 2 {
		if n == 1 {
			return candles[0].High
		}
		return 0
	}
	start := n - 1 - period
	if start < 0 {
		start = 0
	}
	high := candles[start].High
	for i := start; i < n-1; i++ {
		if candles[i].High > high {
			high = candles[i].High
		}
	}
	return high
}

func DonchianLow(candles []Candle, period int) float64 {
	n := len(candles)
	if n < 2 {
		if n == 1 {
			return candles[0].Low
		}
		return 0
	}
	start := n - 1 - period
	if start < 0 {
		start = 0
	}
	low := candles[start].Low
	for i := start; i < n-1; i++ {
		if candles[i].Low < low {
			low = candles[i].Low
		}
	}
	return low
}

// EMA returns the exponential moving average of the full series, seeded
// with a simple average of the first `period` values (the standard
// convention -- there's no data before index 0 to seed a true EMA with).
// Returns 0 for an empty series.
func EMA(values []float64, period int) float64 {
	if len(values) == 0 {
		return 0
	}
	if len(values) < period {
		period = len(values)
	}
	if period < 1 {
		return values[len(values)-1]
	}
	k := 2.0 / (float64(period) + 1.0)
	ema := SMA(values[:period], period)
	for i := period; i < len(values); i++ {
		ema = values[i]*k + ema*(1-k)
	}
	return ema
}

// emaSeries returns the EMA at every index from `period-1` onward (needed
// to compute MACD's signal line, itself an EMA of the MACD line -- a single
// trailing EMA() value isn't enough, MACDSignal needs the whole history).
func emaSeries(values []float64, period int) []float64 {
	if len(values) < period || period < 1 {
		return nil
	}
	k := 2.0 / (float64(period) + 1.0)
	out := make([]float64, 0, len(values)-period+1)
	ema := SMA(values[:period], period)
	out = append(out, ema)
	for i := period; i < len(values); i++ {
		ema = values[i]*k + ema*(1-k)
		out = append(out, ema)
	}
	return out
}

// MACD returns the classic Moving Average Convergence/Divergence line
// (fast EMA - slow EMA, conventionally 12/26) and its signal line (a
// `signalPeriod`-EMA of the MACD line itself, conventionally 9) at the most
// recent sample. Returns (0, 0) when there isn't enough history for the
// slow EMA yet.
func MACD(closes []float64, fastPeriod, slowPeriod, signalPeriod int) (macd, signal float64) {
	if len(closes) < slowPeriod+signalPeriod {
		return 0, 0
	}
	fastSeries := emaSeries(closes, fastPeriod)
	slowSeries := emaSeries(closes, slowPeriod)
	// fastSeries is longer than slowSeries (smaller period => starts
	// earlier) -- align both to slowSeries' start so index i in both
	// slices refers to the same trading day.
	offset := len(fastSeries) - len(slowSeries)
	if offset < 0 {
		return 0, 0
	}
	macdSeries := make([]float64, len(slowSeries))
	for i := range slowSeries {
		macdSeries[i] = fastSeries[i+offset] - slowSeries[i]
	}
	signal = EMA(macdSeries, signalPeriod)
	macd = macdSeries[len(macdSeries)-1]
	return macd, signal
}

// BollingerBands returns the middle (SMA), upper, and lower bands at
// `numStdDev` standard deviations over the trailing `period` closes.
func BollingerBands(closes []float64, period int, numStdDev float64) (middle, upper, lower float64) {
	if len(closes) == 0 {
		return 0, 0, 0
	}
	if len(closes) < period {
		period = len(closes)
	}
	window := closes[len(closes)-period:]
	middle = SMA(window, period)

	var variance float64
	for _, c := range window {
		variance += (c - middle) * (c - middle)
	}
	variance /= float64(period)
	stddev := math.Sqrt(variance)

	upper = middle + numStdDev*stddev
	lower = middle - numStdDev*stddev
	return middle, upper, lower
}

// VolumeSMA is SMA applied to a candle series' volumes -- the baseline
// "average volume" a breakout's volume is compared against for
// confirmation (see engine.VolumeConfirmedBreakout).
func VolumeSMA(candles []Candle, period int) float64 {
	if len(candles) == 0 {
		return 0
	}
	if len(candles) < period {
		period = len(candles)
	}
	var sum float64
	for i := len(candles) - period; i < len(candles); i++ {
		sum += float64(candles[i].Volume)
	}
	return sum / float64(period)
}

// UpDayStreak counts how many of the most recent consecutive daily closes
// were higher than the prior close -- the raw signal for
// engine.ConsecutiveUpStreak. Stops counting at the first down (or flat)
// day walking backward from the end of the series.
func UpDayStreak(closes []float64) int {
	streak := 0
	for i := len(closes) - 1; i > 0; i-- {
		if closes[i] > closes[i-1] {
			streak++
		} else {
			break
		}
	}
	return streak
}

// Closes is a small helper to pull a closes-only slice out of a candle
// series, since most indicators above operate on []float64.
func Closes(candles []Candle) []float64 {
	out := make([]float64, len(candles))
	for i, c := range candles {
		out[i] = c.Close
	}
	return out
}

// DailyReturns converts a close-price series into simple daily returns
// (not log returns) over the trailing `period` samples -- the shared input
// to PearsonCorrelation below, used by the risk engine's correlation
// exposure check (Section 7 of the risk research doc).
func DailyReturns(closes []float64, period int) []float64 {
	if len(closes) < 2 {
		return nil
	}
	if len(closes) < period+1 {
		period = len(closes) - 1
	}
	start := len(closes) - period - 1
	if start < 0 {
		start = 0
	}
	out := make([]float64, 0, period)
	for i := start + 1; i < len(closes); i++ {
		if closes[i-1] == 0 {
			continue
		}
		out = append(out, (closes[i]-closes[i-1])/closes[i-1])
	}
	return out
}

// PearsonCorrelation computes the Pearson correlation coefficient between
// two equal-length (or near-equal-length -- the shorter length is used)
// return series. Returns 0 if either series has fewer than 2 usable points,
// rather than NaN, so callers can treat "not enough data" and "genuinely
// uncorrelated" the same way (both fail open, never block a trade on a data
// gap alone).
func PearsonCorrelation(a, b []float64) float64 {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	if n < 2 {
		return 0
	}
	a, b = a[len(a)-n:], b[len(b)-n:]

	var meanA, meanB float64
	for i := 0; i < n; i++ {
		meanA += a[i]
		meanB += b[i]
	}
	meanA /= float64(n)
	meanB /= float64(n)

	var cov, varA, varB float64
	for i := 0; i < n; i++ {
		da, db := a[i]-meanA, b[i]-meanB
		cov += da * db
		varA += da * da
		varB += db * db
	}
	if varA <= 0 || varB <= 0 {
		return 0
	}
	return cov / math.Sqrt(varA*varB)
}

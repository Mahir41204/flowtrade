package marketdata

import (
	"math"
	"testing"
)

const epsilon = 1e-6

func almostEqual(a, b float64) bool {
	d := a - b
	if d < 0 {
		d = -d
	}
	return d < epsilon
}

func TestSMA(t *testing.T) {
	values := []float64{1, 2, 3, 4, 5}
	if got := SMA(values, 5); !almostEqual(got, 3) {
		t.Errorf("SMA(period=5) = %v, want 3", got)
	}
	if got := SMA(values, 2); !almostEqual(got, 4.5) {
		t.Errorf("SMA(period=2) = %v, want 4.5 (last two: 4,5)", got)
	}
	// Fewer values than the requested period degrades to an average of
	// what's available rather than panicking.
	if got := SMA(values, 100); !almostEqual(got, 3) {
		t.Errorf("SMA(period=100, only 5 values) = %v, want 3 (average of all 5)", got)
	}
	if got := SMA(nil, 5); got != 0 {
		t.Errorf("SMA(empty) = %v, want 0", got)
	}
}

func TestRSI(t *testing.T) {
	// Monotonically rising closes: every step is a gain, zero losses -- RSI
	// must saturate at 100, not divide by zero.
	rising := []float64{100, 101, 102, 103, 104, 105}
	if got := RSI(rising, 5); !almostEqual(got, 100) {
		t.Errorf("RSI(all gains) = %v, want 100", got)
	}

	// Monotonically falling closes: every step is a loss, zero gains -- RSI
	// must bottom at 0.
	falling := []float64{105, 104, 103, 102, 101, 100}
	if got := RSI(falling, 5); !almostEqual(got, 0) {
		t.Errorf("RSI(all losses) = %v, want 0", got)
	}

	// Flat series: no gains, no losses at all -- must return neutral 50,
	// not NaN from a 0/0 division.
	flat := []float64{100, 100, 100, 100, 100, 100}
	if got := RSI(flat, 5); !almostEqual(got, 50) {
		t.Errorf("RSI(flat) = %v, want 50 (neutral)", got)
	}

	// Not enough history yet -- neutral, not a misleadingly precise number.
	if got := RSI([]float64{100, 101}, 14); !almostEqual(got, 50) {
		t.Errorf("RSI(insufficient history) = %v, want 50 (neutral)", got)
	}
}

// trendingCandles builds a steady uptrend (each bar's range shifted up from
// the last, no overlap) -- exactly the shape ADX is supposed to read as a
// strong trend.
func trendingCandles(n int) []Candle {
	out := make([]Candle, n)
	for i := 0; i < n; i++ {
		base := 100 + float64(i)
		out[i] = Candle{Open: base, High: base + 1.5, Low: base - 0.5, Close: base + 1}
	}
	return out
}

// choppyCandles builds a range-bound series -- a fast, small-amplitude sine
// wave, so both High and Low genuinely oscillate up and down with no net
// direction (not just Close), giving comparable +DM and -DM in roughly
// equal measure. ADX should read low here, DI+ and DI- should stay close
// together, unlike trendingCandles' one-directional run.
func choppyCandles(n int) []Candle {
	out := make([]Candle, n)
	for i := 0; i < n; i++ {
		center := 100 + 2*math.Sin(float64(i)*0.9)
		out[i] = Candle{Open: center, High: center + 1, Low: center - 1, Close: center}
	}
	return out
}

func TestADX(t *testing.T) {
	trendADX, plusDI, minusDI := ADX(trendingCandles(60), 14)
	if trendADX <= 25 {
		t.Errorf("ADX(steady uptrend) = %v, want > 25 (a real trend)", trendADX)
	}
	if plusDI <= minusDI {
		t.Errorf("+DI (%v) should lead -DI (%v) in a steady uptrend", plusDI, minusDI)
	}

	choppyADX, _, _ := ADX(choppyCandles(60), 14)
	if choppyADX >= trendADX {
		t.Errorf("ADX(choppy range) = %v, want less than the trending series' %v", choppyADX, trendADX)
	}

	// Not enough history for two full Wilder-smoothing passes -- degrades to
	// zero rather than a misleading number or a panic.
	if adx, pDI, mDI := ADX(trendingCandles(10), 14); adx != 0 || pDI != 0 || mDI != 0 {
		t.Errorf("ADX(insufficient history) = (%v, %v, %v), want (0, 0, 0)", adx, pDI, mDI)
	}
}

func TestKeltnerChannels(t *testing.T) {
	middle, upper, lower := KeltnerChannels(trendingCandles(30), 20, 1.5)
	if !(lower < middle && middle < upper) {
		t.Errorf("KeltnerChannels bands out of order: lower=%v middle=%v upper=%v", lower, middle, upper)
	}

	// Empty input degrades to all-zero rather than panicking (EMA/ATR both
	// already degrade this way individually; this checks the combination).
	if middle, upper, lower := KeltnerChannels(nil, 20, 1.5); middle != 0 || upper != 0 || lower != 0 {
		t.Errorf("KeltnerChannels(empty) = (%v, %v, %v), want (0, 0, 0)", middle, upper, lower)
	}
}

func TestTrailingReturn(t *testing.T) {
	closes := []float64{100, 110, 121, 133.1}
	// From 3 days ago (100) to today (133.1): +33.1%.
	if got := TrailingReturn(closes, 3, 0); !almostEqual(got, 33.1) {
		t.Errorf("TrailingReturn(3,0) = %v, want 33.1", got)
	}
	// Zero start price must not divide by zero.
	if got := TrailingReturn([]float64{0, 10}, 1, 0); got != 0 {
		t.Errorf("TrailingReturn with a zero start price = %v, want 0", got)
	}
	if got := TrailingReturn(nil, 1, 0); got != 0 {
		t.Errorf("TrailingReturn(empty) = %v, want 0", got)
	}
}

func TestAnnualizedVolatility(t *testing.T) {
	// A perfectly flat series has zero realized volatility.
	flat := make([]float64, 40)
	for i := range flat {
		flat[i] = 100
	}
	if got := AnnualizedVolatility(flat, 30); !almostEqual(got, 0) {
		t.Errorf("AnnualizedVolatility(flat) = %v, want 0", got)
	}

	// A series that alternates up/down has strictly positive volatility.
	choppy := make([]float64, 40)
	for i := range choppy {
		if i%2 == 0 {
			choppy[i] = 100
		} else {
			choppy[i] = 105
		}
	}
	if got := AnnualizedVolatility(choppy, 30); got <= 0 {
		t.Errorf("AnnualizedVolatility(choppy) = %v, want > 0", got)
	}

	if got := AnnualizedVolatility([]float64{100}, 30); got != 0 {
		t.Errorf("AnnualizedVolatility(single point) = %v, want 0", got)
	}
}

func TestATR(t *testing.T) {
	candles := []Candle{
		{High: 110, Low: 90, Close: 100},
		{High: 115, Low: 95, Close: 105},
		{High: 120, Low: 100, Close: 110},
	}
	got := ATR(candles, 2)
	if got <= 0 {
		t.Errorf("ATR = %v, want > 0 for candles with real ranges", got)
	}
	if got := ATR([]Candle{{High: 1, Low: 1, Close: 1}}, 14); got != 0 {
		t.Errorf("ATR(single candle) = %v, want 0", got)
	}
}

func TestDonchianHighLowExcludesCurrentBar(t *testing.T) {
	candles := []Candle{
		{High: 100, Low: 90},
		{High: 150, Low: 50}, // widest bar, but it's the CURRENT (last) one
	}
	// The Turtle convention excludes today: the channel is formed by
	// everything BEFORE the current bar, so with only bar 0 preceding it,
	// the high/low must come from bar 0 (100/90), not the wider bar 1.
	if got := DonchianHigh(candles, 20); got != 100 {
		t.Errorf("DonchianHigh = %v, want 100 (must exclude the current bar)", got)
	}
	if got := DonchianLow(candles, 20); got != 90 {
		t.Errorf("DonchianLow = %v, want 90 (must exclude the current bar)", got)
	}
}

func TestEMALastValueEqualsSMAWhenSeriesIsFlat(t *testing.T) {
	values := make([]float64, 20)
	for i := range values {
		values[i] = 50
	}
	if got := EMA(values, 10); !almostEqual(got, 50) {
		t.Errorf("EMA(flat series) = %v, want 50", got)
	}
	if got := EMA(nil, 10); got != 0 {
		t.Errorf("EMA(empty) = %v, want 0", got)
	}
}

func TestMACDNeedsEnoughHistory(t *testing.T) {
	closes := []float64{100, 101, 102}
	macd, signal := MACD(closes, 12, 26, 9)
	if macd != 0 || signal != 0 {
		t.Errorf("MACD with insufficient history = (%v, %v), want (0, 0)", macd, signal)
	}
}

func TestMACDOnFlatSeriesIsZero(t *testing.T) {
	closes := make([]float64, 60)
	for i := range closes {
		closes[i] = 200
	}
	macd, signal := MACD(closes, 12, 26, 9)
	if !almostEqual(macd, 0) || !almostEqual(signal, 0) {
		t.Errorf("MACD(flat series) = (%v, %v), want (0, 0) -- fast and slow EMA converge to the same flat value", macd, signal)
	}
}

func TestBollingerBands(t *testing.T) {
	flat := make([]float64, 20)
	for i := range flat {
		flat[i] = 100
	}
	mid, upper, lower := BollingerBands(flat, 20, 2)
	if !almostEqual(mid, 100) || !almostEqual(upper, 100) || !almostEqual(lower, 100) {
		t.Errorf("BollingerBands(flat) = (%v, %v, %v), want (100, 100, 100) -- zero stddev collapses all three bands", mid, upper, lower)
	}

	varying := []float64{90, 100, 110, 100, 90, 100, 110, 100, 90, 100}
	mid2, upper2, lower2 := BollingerBands(varying, 10, 2)
	if !(upper2 > mid2 && mid2 > lower2) {
		t.Errorf("BollingerBands(varying) bands out of order: lower=%v mid=%v upper=%v", lower2, mid2, upper2)
	}
}

func TestUpDayStreak(t *testing.T) {
	if got := UpDayStreak([]float64{100, 101, 102, 103}); got != 3 {
		t.Errorf("UpDayStreak(3 up days) = %d, want 3", got)
	}
	if got := UpDayStreak([]float64{100, 101, 99, 102}); got != 1 {
		t.Errorf("UpDayStreak(streak broken by a down day) = %d, want 1 (only the most recent up day)", got)
	}
	if got := UpDayStreak([]float64{100, 99, 98}); got != 0 {
		t.Errorf("UpDayStreak(all down) = %d, want 0", got)
	}
}

func TestPearsonCorrelation(t *testing.T) {
	// Identical series must correlate perfectly.
	a := []float64{0.01, -0.02, 0.03, 0.015, -0.01}
	if got := PearsonCorrelation(a, a); !almostEqual(got, 1) {
		t.Errorf("PearsonCorrelation(a, a) = %v, want 1", got)
	}

	// Exact opposites must anti-correlate perfectly.
	b := make([]float64, len(a))
	for i, v := range a {
		b[i] = -v
	}
	if got := PearsonCorrelation(a, b); !almostEqual(got, -1) {
		t.Errorf("PearsonCorrelation(a, -a) = %v, want -1", got)
	}

	// Fewer than 2 usable points fails open (0), not NaN -- a correlation
	// gate reading NaN could compare as neither > nor < a threshold in
	// surprising ways depending on the check's direction.
	if got := PearsonCorrelation([]float64{1}, []float64{2}); got != 0 {
		t.Errorf("PearsonCorrelation(single point) = %v, want 0", got)
	}
	// Zero variance in one series must not divide by zero.
	flat := []float64{5, 5, 5, 5}
	if got := PearsonCorrelation(flat, a[:4]); got != 0 {
		t.Errorf("PearsonCorrelation(zero-variance series) = %v, want 0", got)
	}
}

func TestClosesExtractsCloseField(t *testing.T) {
	candles := []Candle{{Close: 10}, {Close: 20}, {Close: 30}}
	got := Closes(candles)
	want := []float64{10, 20, 30}
	if len(got) != len(want) {
		t.Fatalf("Closes returned %d values, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("Closes()[%d] = %v, want %v", i, got[i], want[i])
		}
	}
}

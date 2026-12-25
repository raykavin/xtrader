package indicator

// SuperTrend returns the Supertrend of an ATR of atrPeriod candles, 2 at least,
// and factor: the band below the price on an uptrend, above it on a downtrend, 0
// on the first atrPeriod candles, which have no ATR yet.
func SuperTrend(high, low, close []float64, atrPeriod int, factor float64) []float64 {
	out := make([]float64, len(close))
	trend := make([]int32, len(close))
	r, err := core.SUPERTREND(0, len(close)-1, high, low, close, atrPeriod, factor, out, trend)
	return align(out, r, err)
}

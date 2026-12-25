package indicator

import (
	"math"
	"testing"

	"github.com/stretchr/testify/require"
)

// Sample OHLCV series shared by every wrapper test. The series is long enough
// (100 bars) for the Hilbert Transform indicators, which need a large warmup.
var (
	sampleOpen   = sampleSeries(0.0)
	sampleHigh   = sampleSeries(1.0)
	sampleLow    = sampleSeries(-1.0)
	sampleClose  = sampleSeries(0.5)
	sampleVolume = sampleVolumes()
	samplePeriod = samplePeriods()
)

const sampleSize = 100

// sampleSeries builds a deterministic oscillating price series shifted by
// offset, so that high > close > open > low holds on every bar.
func sampleSeries(offset float64) []float64 {
	values := make([]float64, sampleSize)
	for i := range values {
		values[i] = 100 + 10*math.Sin(float64(i)/5) + float64(i)/4 + offset
	}
	return values
}

func sampleVolumes() []float64 {
	values := make([]float64, sampleSize)
	for i := range values {
		values[i] = 1000 + 300*math.Cos(float64(i)/3)
	}
	return values
}

// samplePeriods feeds MaVp, which takes a per-bar period.
func samplePeriods() []float64 {
	values := make([]float64, sampleSize)
	for i := range values {
		values[i] = float64(2 + i%4)
	}
	return values
}

// checkSeries asserts that got has a value per candle: 0 before the candle of
// index first, atFirst on it and last on the last one.
func checkSeries(t *testing.T, got []float64, first int, atFirst, last float64) {
	t.Helper()
	require.Len(t, got, sampleSize)
	for i, v := range got[:first] {
		require.Zerof(t, v, "candle %d, before the first value", i)
	}
	require.InDelta(t, atFirst, got[first], 1e-9*math.Max(1, math.Abs(atFirst)), "first value")
	require.InDelta(t, last, got[sampleSize-1], 1e-9*math.Max(1, math.Abs(last)), "last value")
}

func TestTalibWrappersSingleSeries(t *testing.T) {
	tests := []struct {
		name          string
		got           func() []float64
		first         int
		atFirst, last float64
	}{
		// Overlap studies
		{"DEMA", func() []float64 { return DEMA(sampleClose, 3) }, 4, 108.726215921, 133.518770753},
		{"EMA", func() []float64 { return EMA(sampleClose, 3) }, 2, 102.710292244, 131.616466929},
		{"HTTrendline", func() []float64 { return HTTrendline(sampleClose) }, 63, 110.283660736, 120.988178632},
		{"KAMA", func() []float64 { return KAMA(sampleClose, 3) }, 3, 105.78406845, 131.138131929},
		{"MA", func() []float64 { return MA(sampleClose, 3, TypeSMA) }, 2, 102.710292244, 131.729010409},
		{"MaVp", func() []float64 { return MaVp(sampleClose, samplePeriod, 2, 5, TypeWMA) }, 4, 108.081182184, 131.05128502},
		{"MidPoint", func() []float64 { return MidPoint(sampleClose, 3) }, 2, 102.697091712, 131.683697513},
		{"MidPrice", func() []float64 { return MidPrice(sampleHigh, sampleLow, 3) }, 2, 102.197091712, 131.183697513},
		{"SAR", func() []float64 { return SAR(sampleHigh, sampleLow, 0.02, 0.2) }, 1, 99, 122.606975093},
		{"SARExt", func() []float64 { return SARExt(sampleHigh, sampleLow, 0, 0.01, 0.02, 0.03, 0.2, 0.01, 0.04, 0.1) }, 1, 99, 122.076970313},
		{"SuperTrend", func() []float64 { return SuperTrend(sampleHigh, sampleLow, sampleClose, 5, 1.5) }, 5, 106.012641575, 129.284208769},
		{"SMA", func() []float64 { return SMA(sampleClose, 3) }, 2, 102.710292244, 131.729010409},
		{"T3", func() []float64 { return T3(sampleClose, 3, 0.7) }, 12, 111.584208067, 131.942943659},
		{"TEMA", func() []float64 { return TEMA(sampleClose, 3) }, 6, 111.459070061, 133.457495237},
		{"TRIMA", func() []float64 { return TRIMA(sampleClose, 3) }, 2, 102.71689251, 131.751666857},
		{"WMA", func() []float64 { return WMA(sampleClose, 3) }, 2, 103.442656148, 132.296690363},

		// Momentum indicators
		{"ADX", func() []float64 { return ADX(sampleHigh, sampleLow, sampleClose, 3) }, 5, 100, 97.7680134688},
		{"ADXR", func() []float64 { return ADXR(sampleHigh, sampleLow, sampleClose, 3) }, 7, 100, 96.6474662399},
		{"APO", func() []float64 { return APO(sampleClose, 3, 6, TypeSMA) }, 5, 2.93396979333, 3.00007770855},
		{"AroonOsc", func() []float64 { return AroonOsc(sampleHigh, sampleLow, 3) }, 3, 100, 100},
		{"BOP", func() []float64 { return BOP(sampleOpen, sampleHigh, sampleLow, sampleClose) }, 0, 0.25, 0.25},
		{"CMO", func() []float64 { return CMO(sampleClose, 3) }, 3, 100, 99.620857978},
		{"CCI", func() []float64 { return CCI(sampleHigh, sampleLow, sampleClose, 3) }, 2, 98.805539659, 94.8165042105},
		{"DX", func() []float64 { return DX(sampleHigh, sampleLow, sampleClose, 3) }, 3, 100, 99.620857978},
		{"MinusDI", func() []float64 { return MinusDI(sampleHigh, sampleLow, sampleClose, 3) }, 9, 0.120092052438, 0.148154106821},
		{"MinusDM", func() []float64 { return MinusDM(sampleHigh, sampleLow, 3) }, 9, 0.00725972163309, 0.0104836154426},
		{"MFI", func() []float64 { return MFI(sampleHigh, sampleLow, sampleClose, sampleVolume, 3) }, 3, 100, 100},
		{"Momentum", func() []float64 { return Momentum(sampleClose, 3) }, 3, 6.39642473395, 5.45358808687},
		{"PlusDI", func() []float64 { return PlusDI(sampleHigh, sampleLow, sampleClose, 3) }, 3, 80.8691848413, 78.00414674},
		{"PlusDM", func() []float64 { return PlusDM(sampleHigh, sampleLow, 3) }, 2, 4.39418342309, 5.51969496422},
		{"PPO", func() []float64 { return PPO(sampleClose, 3, 6, TypeSMA) }, 5, 2.77721642118, 2.33053878845},
		{"ROCP", func() []float64 { return ROCP(sampleClose, 3) }, 3, 0.0636460172532, 0.0426284205244},
		{"ROC", func() []float64 { return ROC(sampleClose, 3) }, 3, 6.36460172532, 4.26284205244},
		{"ROCR", func() []float64 { return ROCR(sampleClose, 3) }, 3, 1.06364601725, 1.04262842052},
		{"ROCR100", func() []float64 { return ROCR100(sampleClose, 3) }, 3, 106.364601725, 104.262842052},
		{"RSI", func() []float64 { return RSI(sampleClose, 3) }, 3, 100, 99.810428989},
		{"Trix", func() []float64 { return Trix(sampleClose, 3) }, 7, 1.44914457889, 1.56103513996},
		{"UltOsc", func() []float64 { return UltOsc(sampleHigh, sampleLow, sampleClose, 2, 3, 4) }, 4, 79.4726753578, 77.903126844},
		{"WilliamsR", func() []float64 { return WilliamsR(sampleHigh, sampleLow, sampleClose, 3) }, 2, -7.81960677254, -9.2488462171},

		// Volume indicators
		{"Ad", func() []float64 { return Ad(sampleHigh, sampleLow, sampleClose, sampleVolume) }, 0, 650, 50519.7905458},
		{"AdOsc", func() []float64 { return AdOsc(sampleHigh, sampleLow, sampleClose, sampleVolume, 3, 6) }, 5, 603.960167282, 864.846850384},
		{"OBV", func() []float64 { return OBV(sampleClose, sampleVolume) }, 0, 1300, 13591.8067084},

		// Volatility indicators
		{"ATR", func() []float64 { return ATR(sampleHigh, sampleLow, sampleClose, 3) }, 3, 2.63214157798, 2.35871860446},
		{"NATR", func() []float64 { return NATR(sampleHigh, sampleLow, sampleClose, 3) }, 3, 2.46232891749, 1.7683306833},
		{"TRANGE", func() []float64 { return TRANGE(sampleHigh, sampleLow, sampleClose) }, 1, 2.73669330795, 2.06710117439},

		// Price transforms
		{"AvgPrice", func() []float64 { return AvgPrice(sampleOpen, sampleHigh, sampleLow, sampleClose) }, 0, 100.125, 133.011737375},
		{"MedPrice", func() []float64 { return MedPrice(sampleHigh, sampleLow) }, 0, 100, 132.886737375},
		{"TypPrice", func() []float64 { return TypPrice(sampleHigh, sampleLow, sampleClose) }, 0, 100.166666667, 133.053404042},
		{"WCLPrice", func() []float64 { return WCLPrice(sampleHigh, sampleLow, sampleClose) }, 0, 100.25, 133.136737375},

		// Cycle indicators
		{"HTDcPeriod", func() []float64 { return HTDcPeriod(sampleClose) }, 32, 15.4410420782, 29.8005254097},
		{"HTDcPhase", func() []float64 { return HTDcPhase(sampleClose) }, 63, 57.3066378363, 75.128168633},
		{"HTTrendMode", func() []float64 { return HTTrendMode(sampleClose) }, 63, 1, 1},

		// Statistic functions
		{"Beta", func() []float64 { return Beta(sampleClose, sampleOpen, 3) }, 3, 1.00623799864, 1.00425495832},
		{"Correl", func() []float64 { return Correl(sampleClose, sampleOpen, 3) }, 2, 1, 1},
		{"LinearReg", func() []float64 { return LinearReg(sampleClose, 3) }, 2, 104.907383955, 133.432050271},
		{"LinearRegAngle", func() []float64 { return LinearRegAngle(sampleClose, 3) }, 2, 65.5274809385, 59.579169769},
		{"LinearRegIntercept", func() []float64 { return LinearRegIntercept(sampleClose, 3) }, 2, 100.513200532, 130.025970547},
		{"LinearRegSlope", func() []float64 { return LinearRegSlope(sampleClose, 3) }, 2, 2.19709171154, 1.70303986175},
		{"StdDev", func() []float64 { return StdDev(sampleClose, 3, 1) }, 2, 1.79401500385, 1.39200204652},
		{"TSF", func() []float64 { return TSF(sampleClose, 3) }, 2, 107.104475667, 135.135090133},
		{"Var", func() []float64 { return Var(sampleClose, 3) }, 2, 3.21848983405, 1.93766969752},

		// Math transforms
		{"Acos", func() []float64 { return Acos(sampleUnit()) }, 0, 1.56829632419, 1.40307743345},
		{"Asin", func() []float64 { return Asin(sampleUnit()) }, 0, 0.00250000260417, 0.16771889334},
		{"Atan", func() []float64 { return Atan(sampleClose) }, 0, 1.5608464064, 1.56329947002},
		{"Ceil", func() []float64 { return Ceil(sampleClose) }, 0, 101, 134},
		{"Cos", func() []float64 { return Cos(sampleClose) }, 0, 0.999520625328, 0.130576466829},
		{"Cosh", func() []float64 { return Cosh(sampleUnit()) }, 0, 1.000003125, 1.01396581471},
		{"Exp", func() []float64 { return Exp(sampleUnit()) }, 0, 1.00250312761, 1.18167590209},
		{"Floor", func() []float64 { return Floor(sampleClose) }, 0, 100, 133},
		{"Ln", func() []float64 { return Ln(sampleClose) }, 0, 4.6101577275, 4.89325270856},
		{"Log10", func() []float64 { return Log10(sampleClose) }, 0, 2.00216606176, 2.12511264989},
		{"Sin", func() []float64 { return Sin(sampleClose) }, 0, -0.0309599667833, 0.991438241299},
		{"Sinh", func() []float64 { return Sinh(sampleUnit()) }, 0, 0.00250000260417, 0.167710087375},
		{"Sqrt", func() []float64 { return Sqrt(sampleClose) }, 0, 10.0249688279, 11.5493176151},
		{"Tan", func() []float64 { return Tan(sampleClose) }, 0, -0.0309748153252, 7.5927788933},
		{"Tanh", func() []float64 { return Tanh(sampleClose) }, 0, 1, 1},

		// Math operators
		{"Add", func() []float64 { return Add(sampleHigh, sampleLow) }, 0, 200, 265.77347475},
		{"Div", func() []float64 { return Div(sampleHigh, sampleLow) }, 0, 1.0202020202, 1.01516452708},
		{"Max", func() []float64 { return Max(sampleClose, 3) }, 2, 104.894183423, 133.386737375},
		{"MaxIndex", func() []float64 { return MaxIndex(sampleClose, 3) }, 2, 2, 99},
		{"Min", func() []float64 { return Min(sampleClose, 3) }, 2, 100.5, 129.980657652},
		{"MinIndex", func() []float64 { return MinIndex(sampleClose, 3) }, 3, 1, 97},
		{"Mult", func() []float64 { return Mult(sampleHigh, sampleLow) }, 0, 9999, 17657.8849702},
		{"Sub", func() []float64 { return Sub(sampleHigh, sampleLow) }, 0, 2, 2},
		{"Sum", func() []float64 { return Sum(sampleClose, 3) }, 2, 308.130876731, 395.187031227},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			checkSeries(t, tt.got(), tt.first, tt.atFirst, tt.last)
		})
	}
}

func TestTalibWrappersMultiSeries(t *testing.T) {
	t.Run("BB returns upper, middle and lower bands", func(t *testing.T) {
		upper, middle, lower := BB(sampleClose, 5, 2, TypeSMA)

		checkSeries(t, upper, 4, 110.546216163, 135.204841764)
		checkSeries(t, middle, 4, 104.740172475, 129.773790522)
		checkSeries(t, lower, 4, 98.9341287864, 124.342739281)
	})

	t.Run("MAMA", func(t *testing.T) {
		mama, fama := MAMA(sampleClose, 0.5, 0.05)

		checkSeries(t, mama, 32, 102.459241919, 121.781429745)
		checkSeries(t, fama, 32, 91.8011966808, 115.705809072)
	})

	t.Run("Aroon", func(t *testing.T) {
		down, up := Aroon(sampleHigh, sampleLow, 3)

		checkSeries(t, down, 10, 100, 0)
		checkSeries(t, up, 3, 100, 100)
	})

	t.Run("MACD", func(t *testing.T) {
		macd, signal, hist := MACD(sampleClose, 3, 6, 3)

		checkSeries(t, macd, 7, 2.37846714448, 2.79899711973)
		checkSeries(t, signal, 7, 2.66524505121, 2.76269137506)
		checkSeries(t, hist, 7, -0.286777906727, 0.0363057446719)
	})

	t.Run("MACDExt", func(t *testing.T) {
		macd, signal, hist := MACDExt(sampleClose, 3, TypeWMA, 6, TypeSMA, 4, TypeTRIMA)

		checkSeries(t, macd, 8, 1.89354564495, 3.56775766246)
		checkSeries(t, signal, 8, 2.74778307599, 3.87411853754)
		checkSeries(t, hist, 8, -0.854237431038, -0.306360875073)
	})

	t.Run("MACDFix", func(t *testing.T) {
		macd, signal, hist := MACDFix(sampleClose, 3)

		checkSeries(t, macd, 27, -4.24357341922, 3.20089798999)
		checkSeries(t, signal, 27, -4.53416435376, 2.62857860641)
		checkSeries(t, hist, 27, 0.290590934536, 0.572319383572)
	})

	t.Run("Stoch", func(t *testing.T) {
		slowK, slowD := Stoch(sampleHigh, sampleLow, sampleClose, 5, 3, TypeWMA, 4, TypeSMA)

		checkSeries(t, slowK, 9, 90.1251555371, 95.0115329311)
		checkSeries(t, slowD, 9, 92.6615040432, 95.2131901843)
	})

	t.Run("StochF", func(t *testing.T) {
		fastK, fastD := StochF(sampleHigh, sampleLow, sampleClose, 5, 3, TypeWMA)

		checkSeries(t, fastK, 6, 94.0661323168, 94.8121830121)
		checkSeries(t, fastD, 6, 94.4461686837, 95.0115329311)
	})

	t.Run("StochRSI", func(t *testing.T) {
		fastK, fastD := StochRSI(sampleClose, 5, 5, 3, TypeWMA)

		checkSeries(t, fastK, 24, 100, 100)
		checkSeries(t, fastD, 24, 50, 100)
	})

	t.Run("HTPhasor", func(t *testing.T) {
		inPhase, quadrature := HTPhasor(sampleClose)

		checkSeries(t, inPhase, 32, 2.04759539807, 9.52609041606)
		checkSeries(t, quadrature, 32, 3.27527903383, 3.50499168974)
	})

	t.Run("HTSine", func(t *testing.T) {
		sine, leadSine := HTSine(sampleClose)

		checkSeries(t, sine, 63, 0.841573364273, 0.966502378109)
		checkSeries(t, leadSine, 63, 0.977020887861, 0.864904755596)
	})

	t.Run("MinMax", func(t *testing.T) {
		min, max := MinMax(sampleClose, 3)

		checkSeries(t, min, 2, 100.5, 129.980657652)
		checkSeries(t, max, 2, 104.894183423, 133.386737375)
	})

	t.Run("MinMaxIndex", func(t *testing.T) {
		minIdx, maxIdx := MinMaxIndex(sampleClose, 3)

		checkSeries(t, minIdx, 3, 1, 97)
		checkSeries(t, maxIdx, 2, 2, 99)
	})
}

// Fewer candles than the first value needs, and parameters out of the range of
// TA-Lib, give 0 rather than a panic.
func TestTalibWrappersWithoutValue(t *testing.T) {
	for n := range 28 {
		adx := ADX(sampleHigh[:n], sampleLow[:n], sampleClose[:n], 14)
		require.Equal(t, make([]float64, n), adx, "%d candles, the first value needs 28", n)
	}
	require.NotZero(t, ADX(sampleHigh[:28], sampleLow[:28], sampleClose[:28], 14)[27])

	require.Equal(t, make([]float64, sampleSize), SMA(sampleClose, 0))
	require.Equal(t, make([]float64, sampleSize), DX(sampleHigh, sampleLow, sampleClose, 1))
	require.Equal(t, make([]float64, sampleSize), MaxIndex(sampleClose, -1))
	require.Equal(t, make([]float64, sampleSize), ATR(sampleHigh, sampleLow, sampleClose[1:], 14))
}

// On a price rising by 1 per candle the MACD 12/26/9 is 7 on every candle, and
// so is its signal.
func TestMACDSignalStartsAtTheAverage(t *testing.T) {
	closes := make([]float64, 60)
	for i := range closes {
		closes[i] = 100 + float64(i)
	}
	macd, signal, hist := MACD(closes, 12, 26, 9)
	for i := 33; i < len(closes); i++ {
		require.InDelta(t, 7, macd[i], 1e-9)
		require.InDelta(t, 7, signal[i], 1e-9)
		require.InDelta(t, 0, hist[i], 1e-9)
	}
}

// The phase of a cycle of 20 candles moves 18 degrees per candle, to the last one.
func TestHTDcPhaseReachesTheLastCandle(t *testing.T) {
	closes := make([]float64, 300)
	for i := range closes {
		closes[i] = 100 + 5*math.Sin(2*math.Pi*float64(i)/20)
	}
	phase := HTDcPhase(closes)
	for i := 200; i < len(phase); i++ {
		require.InDelta(t, 18, math.Mod(phase[i]-phase[i-1]+360, 360), 1, "candle %d", i)
	}
}

// The value of a candle depends on the candles up to it, never on later ones.
func TestHTDcPhaseDoesNotLookAhead(t *testing.T) {
	const known = 200
	closes := make([]float64, 300)
	for i := range closes {
		closes[i] = 100 + 5*math.Sin(2*math.Pi*float64(i)/20)
	}
	want := HTDcPhase(closes)[:known]
	for i := known; i < len(closes); i++ {
		closes[i] = 90
	}
	require.Equal(t, want, HTDcPhase(closes)[:known])
}

// A price that has not moved is neither oversold nor overbought.
func TestRSIOfAnUnmovedPrice(t *testing.T) {
	closes := make([]float64, 50)
	for i := range closes {
		closes[i] = 100
	}
	for i, rsi := range RSI(closes, 14)[14:] {
		require.Equal(t, 50.0, rsi, "candle %d", 14+i)
	}
}

// The indicators keep their values on the moves of a pip or less of a quiet
// forex pair, and at the prices of the cheapest coins.
func TestSmallValues(t *testing.T) {
	scaled := func(values []float64, base, scale float64) []float64 {
		out := make([]float64, len(values))
		for i, v := range values {
			out[i] = base + v*scale
		}
		return out
	}
	last := sampleSize - 1

	want := Correl(sampleClose, sampleVolume, 14)[last]
	got := Correl(scaled(sampleClose, 1.08, 1e-6), scaled(sampleVolume, 1.25, 1e-7), 14)[last]
	require.InDelta(t, want, got, 1e-3, "Correl")

	const scale = 1e-8
	upper, _, lower := BB(sampleClose, 20, 2, TypeSMA)
	upperSmall, _, lowerSmall := BB(scaled(sampleClose, 0, scale), 20, 2, TypeSMA)
	require.InEpsilon(t, upper[last]-lower[last], (upperSmall[last]-lowerSmall[last])/scale, 1e-6, "BB")
}

// sampleUnit returns the close series normalized to [-1, 1], required by the
// inverse trigonometric wrappers.
func sampleUnit() []float64 {
	values := make([]float64, len(sampleClose))
	for i, v := range sampleClose {
		values[i] = v/200 - 0.5
	}
	return values
}

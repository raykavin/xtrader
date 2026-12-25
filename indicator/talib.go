package indicator

import talib "ta-lib.github.io/go"

type MaType = talib.MAType

// Kinds of moving averages
const (
	TypeSMA   = talib.MATypeSMA
	TypeEMA   = talib.MATypeEMA
	TypeWMA   = talib.MATypeWMA
	TypeDEMA  = talib.MATypeDEMA
	TypeTEMA  = talib.MATypeTEMA
	TypeTRIMA = talib.MATypeTRIMA
	TypeKAMA  = talib.MATypeKAMA
	TypeMAMA  = talib.MATypeMAMA
	TypeT3MA  = talib.MATypeT3
)

// core computes every indicator. Its settings stay at TA-Lib's defaults, so
// concurrent calls can share it.
var core = talib.NewCore()

// align moves the values TA-Lib wrote at the start of out to the candles they
// belong to, 0 on the ones of the warmup before them. A call TA-Lib refuses, a
// parameter out of its range or an input shorter than the first, gives 0 on
// every candle.
func align(out []float64, r talib.OutRange, err error) []float64 {
	if err != nil {
		clear(out)
		return out
	}
	copy(out[r.BegIdx:], out[:r.NBElement])
	clear(out[:r.BegIdx])
	return out
}

// alignInts is align for the functions whose TA-Lib output is an integer.
func alignInts(in []int32, r talib.OutRange, err error) []float64 {
	out := make([]float64, len(in))
	if err == nil {
		for i, v := range in[:r.NBElement] {
			out[r.BegIdx+i] = float64(v)
		}
	}
	return out
}

// BB - Bollinger Bands
func BB(input []float64, period int, deviation float64, maType MaType) ([]float64, []float64, []float64) {
	out0 := make([]float64, len(input))
	out1 := make([]float64, len(input))
	out2 := make([]float64, len(input))
	r, err := core.BBANDS(0, len(input)-1, input, period, deviation, deviation, maType, out0, out1, out2)
	return align(out0, r, err), align(out1, r, err), align(out2, r, err)
}

// DEMA - double exponential moving average
func DEMA(input []float64, period int) []float64 {
	out := make([]float64, len(input))
	r, err := core.DEMA(0, len(input)-1, input, period, out)
	return align(out, r, err)
}

// EMA - exponential moving average
func EMA(input []float64, period int) []float64 {
	out := make([]float64, len(input))
	r, err := core.EMA(0, len(input)-1, input, period, out)
	return align(out, r, err)
}

func HTTrendline(input []float64) []float64 {
	out := make([]float64, len(input))
	r, err := core.HT_TRENDLINE(0, len(input)-1, input, out)
	return align(out, r, err)
}

// KAMA - Kaufman Adaptive Moving Average
func KAMA(input []float64, period int) []float64 {
	out := make([]float64, len(input))
	r, err := core.KAMA(0, len(input)-1, input, period, out)
	return align(out, r, err)
}

// MA - moving average
func MA(input []float64, period int, maType MaType) []float64 {
	out := make([]float64, len(input))
	r, err := core.MA(0, len(input)-1, input, period, maType, out)
	return align(out, r, err)
}

// MAMA - moving average convergence/divergence
func MAMA(input []float64, fastLimit float64, slowLimit float64) ([]float64, []float64) {
	out0 := make([]float64, len(input))
	out1 := make([]float64, len(input))
	r, err := core.MAMA(0, len(input)-1, input, fastLimit, slowLimit, out0, out1)
	return align(out0, r, err), align(out1, r, err)
}

func MaVp(input []float64, periods []float64, minPeriod int, maxPeriod int, maType MaType) []float64 {
	out := make([]float64, len(input))
	r, err := core.MAVP(0, len(input)-1, input, periods, minPeriod, maxPeriod, maType, out)
	return align(out, r, err)
}

func MidPoint(input []float64, period int) []float64 {
	out := make([]float64, len(input))
	r, err := core.MIDPOINT(0, len(input)-1, input, period, out)
	return align(out, r, err)
}

func MidPrice(high []float64, low []float64, period int) []float64 {
	out := make([]float64, len(high))
	r, err := core.MIDPRICE(0, len(high)-1, high, low, period, out)
	return align(out, r, err)
}

// SAR - parabolic SAR
func SAR(high []float64, low []float64, inAcceleration float64, inMaximum float64) []float64 {
	out := make([]float64, len(high))
	r, err := core.SAR(0, len(high)-1, high, low, inAcceleration, inMaximum, out)
	return align(out, r, err)
}

func SARExt(high []float64, low []float64,
	startValue float64,
	offsetOnReverse float64,
	accelerationInitLong float64,
	accelerationLong float64,
	accelerationMaxLong float64,
	accelerationInitShort float64,
	accelerationShort float64,
	accelerationMaxShort float64) []float64 {
	out := make([]float64, len(high))
	r, err := core.SAREXT(0, len(high)-1, high, low, startValue, offsetOnReverse, accelerationInitLong, accelerationLong, accelerationMaxLong, accelerationInitShort, accelerationShort, accelerationMaxShort, out)
	return align(out, r, err)
}

// SMA - simple moving average
func SMA(input []float64, period int) []float64 {
	out := make([]float64, len(input))
	r, err := core.SMA(0, len(input)-1, input, period, out)
	return align(out, r, err)
}

// T3 - Triple Exponential Moving Average (T3)
func T3(input []float64, period int, inVFactor float64) []float64 {
	out := make([]float64, len(input))
	r, err := core.T3(0, len(input)-1, input, period, inVFactor, out)
	return align(out, r, err)
}

// TEMA - triple exponential moving average
func TEMA(input []float64, period int) []float64 {
	out := make([]float64, len(input))
	r, err := core.TEMA(0, len(input)-1, input, period, out)
	return align(out, r, err)
}

// TRIMA - Triangular Moving Average
func TRIMA(input []float64, period int) []float64 {
	out := make([]float64, len(input))
	r, err := core.TRIMA(0, len(input)-1, input, period, out)
	return align(out, r, err)
}

// WMA - weighted moving average
func WMA(input []float64, period int) []float64 {
	out := make([]float64, len(input))
	r, err := core.WMA(0, len(input)-1, input, period, out)
	return align(out, r, err)
}

// ADX - relative strength index
func ADX(high []float64, low []float64, close []float64, period int) []float64 {
	out := make([]float64, len(high))
	r, err := core.ADX(0, len(high)-1, high, low, close, period, out)
	return align(out, r, err)
}

// ADXR - Average Directional Movement Index Rating
func ADXR(high []float64, low []float64, close []float64, period int) []float64 {
	out := make([]float64, len(high))
	r, err := core.ADXR(0, len(high)-1, high, low, close, period, out)
	return align(out, r, err)
}

// APO - Absolute Price Oscillator
func APO(input []float64, fastPeriod int, slowPeriod int, maType MaType) []float64 {
	out := make([]float64, len(input))
	r, err := core.APO(0, len(input)-1, input, fastPeriod, slowPeriod, maType, out)
	return align(out, r, err)
}

func Aroon(high []float64, low []float64, period int) ([]float64, []float64) {
	out0 := make([]float64, len(high))
	out1 := make([]float64, len(high))
	r, err := core.AROON(0, len(high)-1, high, low, period, out0, out1)
	return align(out0, r, err), align(out1, r, err)
}

func AroonOsc(high []float64, low []float64, period int) []float64 {
	out := make([]float64, len(high))
	r, err := core.AROONOSC(0, len(high)-1, high, low, period, out)
	return align(out, r, err)
}

// BOP - Balance Of Power
func BOP(inOpen []float64, high []float64, low []float64, close []float64) []float64 {
	out := make([]float64, len(inOpen))
	r, err := core.BOP(0, len(inOpen)-1, inOpen, high, low, close, out)
	return align(out, r, err)
}

// CMO - Chande Momentum Oscillator
func CMO(input []float64, period int) []float64 {
	out := make([]float64, len(input))
	r, err := core.CMO(0, len(input)-1, input, period, out)
	return align(out, r, err)
}

// CCI - commodity channel index
func CCI(high []float64, low []float64, close []float64, period int) []float64 {
	out := make([]float64, len(high))
	r, err := core.CCI(0, len(high)-1, high, low, close, period, out)
	return align(out, r, err)
}

// DX - Directional Movement Index
func DX(high []float64, low []float64, close []float64, period int) []float64 {
	out := make([]float64, len(high))
	r, err := core.DX(0, len(high)-1, high, low, close, period, out)
	return align(out, r, err)
}

// MACD - moving average convergence/divergence
func MACD(input []float64, fastPeriod int, slowPeriod int, signalPeriod int) ([]float64, []float64, []float64) {
	out0 := make([]float64, len(input))
	out1 := make([]float64, len(input))
	out2 := make([]float64, len(input))
	r, err := core.MACD(0, len(input)-1, input, fastPeriod, slowPeriod, signalPeriod, out0, out1, out2)
	return align(out0, r, err), align(out1, r, err), align(out2, r, err)
}

func MACDExt(input []float64, fastPeriod int, fastMAType MaType, slowPeriod int, inSlowMAType MaType,
	signalPeriod int, signalMAType MaType) ([]float64, []float64, []float64) {
	out0 := make([]float64, len(input))
	out1 := make([]float64, len(input))
	out2 := make([]float64, len(input))
	r, err := core.MACDEXT(0, len(input)-1, input, fastPeriod, fastMAType, slowPeriod, inSlowMAType, signalPeriod, signalMAType, out0, out1, out2)
	return align(out0, r, err), align(out1, r, err), align(out2, r, err)
}

func MACDFix(input []float64, signalPeriod int) ([]float64, []float64, []float64) {
	out0 := make([]float64, len(input))
	out1 := make([]float64, len(input))
	out2 := make([]float64, len(input))
	r, err := core.MACDFIX(0, len(input)-1, input, signalPeriod, out0, out1, out2)
	return align(out0, r, err), align(out1, r, err), align(out2, r, err)
}

func MinusDI(high []float64, low []float64, close []float64, period int) []float64 {
	out := make([]float64, len(high))
	r, err := core.MINUS_DI(0, len(high)-1, high, low, close, period, out)
	return align(out, r, err)
}

func MinusDM(high []float64, low []float64, period int) []float64 {
	out := make([]float64, len(high))
	r, err := core.MINUS_DM(0, len(high)-1, high, low, period, out)
	return align(out, r, err)
}

// MFI - money flow index
func MFI(high []float64, low []float64, close []float64, volume []float64, period int) []float64 {
	out := make([]float64, len(high))
	r, err := core.MFI(0, len(high)-1, high, low, close, volume, period, out)
	return align(out, r, err)
}

func Momentum(input []float64, period int) []float64 {
	out := make([]float64, len(input))
	r, err := core.MOM(0, len(input)-1, input, period, out)
	return align(out, r, err)
}

func PlusDI(high []float64, low []float64, close []float64, period int) []float64 {
	out := make([]float64, len(high))
	r, err := core.PLUS_DI(0, len(high)-1, high, low, close, period, out)
	return align(out, r, err)
}

func PlusDM(high []float64, low []float64, period int) []float64 {
	out := make([]float64, len(high))
	r, err := core.PLUS_DM(0, len(high)-1, high, low, period, out)
	return align(out, r, err)
}

// PPO - Percentage Price Oscillator
func PPO(input []float64, fastPeriod int, slowPeriod int, maType MaType) []float64 {
	out := make([]float64, len(input))
	r, err := core.PPO(0, len(input)-1, input, fastPeriod, slowPeriod, maType, out)
	return align(out, r, err)
}

// ROCP - Rate of change Percentage: (price-prevPrice)/prevPrice
func ROCP(input []float64, period int) []float64 {
	out := make([]float64, len(input))
	r, err := core.ROCP(0, len(input)-1, input, period, out)
	return align(out, r, err)
}

// ROC - Rate of change : ((price/prevPrice)-1)*100
func ROC(input []float64, period int) []float64 {
	out := make([]float64, len(input))
	r, err := core.ROC(0, len(input)-1, input, period, out)
	return align(out, r, err)
}

// ROCR - Rate of change ratio: (price/prevPrice)
func ROCR(input []float64, period int) []float64 {
	out := make([]float64, len(input))
	r, err := core.ROCR(0, len(input)-1, input, period, out)
	return align(out, r, err)
}

// ROCR100 - Rate of change ratio 100 scale: (price/prevPrice)*100
func ROCR100(input []float64, period int) []float64 {
	out := make([]float64, len(input))
	r, err := core.ROCR100(0, len(input)-1, input, period, out)
	return align(out, r, err)
}

// RSI - relative strength index.
func RSI(input []float64, period int) []float64 {
	out := make([]float64, len(input))
	r, err := core.RSI(0, len(input)-1, input, period, out)
	return align(out, r, err)
}

// Stoch is slow stochastic indicator.
func Stoch(high []float64, low []float64, close []float64, fastKPeriod int, slowKPeriod int,
	slowKMAType MaType, slowDPeriod int, slowDMAType MaType) ([]float64, []float64) {
	out0 := make([]float64, len(high))
	out1 := make([]float64, len(high))
	r, err := core.STOCH(0, len(high)-1, high, low, close, fastKPeriod, slowKPeriod, slowKMAType, slowDPeriod, slowDMAType, out0, out1)
	return align(out0, r, err), align(out1, r, err)
}

// StochF is fast stochastic indicator.
func StochF(high []float64, low []float64, close []float64, fastKPeriod int, fastDPeriod int,
	fastDMAType MaType) ([]float64, []float64) {
	out0 := make([]float64, len(high))
	out1 := make([]float64, len(high))
	r, err := core.STOCHF(0, len(high)-1, high, low, close, fastKPeriod, fastDPeriod, fastDMAType, out0, out1)
	return align(out0, r, err), align(out1, r, err)
}

// StochRSI is stochastic RSI indicator.
func StochRSI(input []float64, period int, fastKPeriod int, fastDPeriod int, fastDMAType MaType) ([]float64,
	[]float64) {
	out0 := make([]float64, len(input))
	out1 := make([]float64, len(input))
	r, err := core.STOCHRSI(0, len(input)-1, input, period, fastKPeriod, fastDPeriod, fastDMAType, out0, out1)
	return align(out0, r, err), align(out1, r, err)
}

func Trix(input []float64, period int) []float64 {
	out := make([]float64, len(input))
	r, err := core.TRIX(0, len(input)-1, input, period, out)
	return align(out, r, err)
}

func UltOsc(high []float64, low []float64, close []float64, period1 int, period2 int, period3 int) []float64 {
	out := make([]float64, len(high))
	r, err := core.ULTOSC(0, len(high)-1, high, low, close, period1, period2, period3, out)
	return align(out, r, err)
}

// WilliamsR - Williams %R indicator.
func WilliamsR(high []float64, low []float64, close []float64, period int) []float64 {
	out := make([]float64, len(high))
	r, err := core.WILLR(0, len(high)-1, high, low, close, period, out)
	return align(out, r, err)
}

func Ad(high []float64, low []float64, close []float64, volume []float64) []float64 {
	out := make([]float64, len(high))
	r, err := core.AD(0, len(high)-1, high, low, close, volume, out)
	return align(out, r, err)
}

func AdOsc(high []float64, low []float64, close []float64, volume []float64, fastPeriod int,
	slowPeriod int) []float64 {
	out := make([]float64, len(high))
	r, err := core.ADOSC(0, len(high)-1, high, low, close, volume, fastPeriod, slowPeriod, out)
	return align(out, r, err)
}

// OBV is the On Balance Volume indicator.
func OBV(input []float64, volume []float64) []float64 {
	out := make([]float64, len(input))
	r, err := core.OBV(0, len(input)-1, input, volume, out)
	return align(out, r, err)
}

// ATR is the Average True Range indicator.
func ATR(high []float64, low []float64, close []float64, period int) []float64 {
	out := make([]float64, len(high))
	r, err := core.ATR(0, len(high)-1, high, low, close, period, out)
	return align(out, r, err)
}

// NATR is the normalized Average True Range indicator.
func NATR(high []float64, low []float64, close []float64, period int) []float64 {
	out := make([]float64, len(high))
	r, err := core.NATR(0, len(high)-1, high, low, close, period, out)
	return align(out, r, err)
}

// TRANGE is the True Range indicator.
func TRANGE(high []float64, low []float64, close []float64) []float64 {
	out := make([]float64, len(high))
	r, err := core.TRANGE(0, len(high)-1, high, low, close, out)
	return align(out, r, err)
}

func AvgPrice(inOpen []float64, high []float64, low []float64, close []float64) []float64 {
	out := make([]float64, len(inOpen))
	r, err := core.AVGPRICE(0, len(inOpen)-1, inOpen, high, low, close, out)
	return align(out, r, err)
}

func MedPrice(high []float64, low []float64) []float64 {
	out := make([]float64, len(high))
	r, err := core.MEDPRICE(0, len(high)-1, high, low, out)
	return align(out, r, err)
}

func TypPrice(high []float64, low []float64, close []float64) []float64 {
	out := make([]float64, len(high))
	r, err := core.TYPPRICE(0, len(high)-1, high, low, close, out)
	return align(out, r, err)
}

func WCLPrice(high []float64, low []float64, close []float64) []float64 {
	out := make([]float64, len(high))
	r, err := core.WCLPRICE(0, len(high)-1, high, low, close, out)
	return align(out, r, err)
}

func HTDcPeriod(input []float64) []float64 {
	out := make([]float64, len(input))
	r, err := core.HT_DCPERIOD(0, len(input)-1, input, out)
	return align(out, r, err)
}

func HTDcPhase(input []float64) []float64 {
	out := make([]float64, len(input))
	r, err := core.HT_DCPHASE(0, len(input)-1, input, out)
	return align(out, r, err)
}

func HTPhasor(input []float64) ([]float64, []float64) {
	out0 := make([]float64, len(input))
	out1 := make([]float64, len(input))
	r, err := core.HT_PHASOR(0, len(input)-1, input, out0, out1)
	return align(out0, r, err), align(out1, r, err)
}

func HTSine(input []float64) ([]float64, []float64) {
	out0 := make([]float64, len(input))
	out1 := make([]float64, len(input))
	r, err := core.HT_SINE(0, len(input)-1, input, out0, out1)
	return align(out0, r, err), align(out1, r, err)
}

func HTTrendMode(input []float64) []float64 {
	out := make([]int32, len(input))
	r, err := core.HT_TRENDMODE(0, len(input)-1, input, out)
	return alignInts(out, r, err)
}

func Beta(input0 []float64, input1 []float64, period int) []float64 {
	out := make([]float64, len(input0))
	r, err := core.BETA(0, len(input0)-1, input0, input1, period, out)
	return align(out, r, err)
}

func Correl(input0 []float64, input1 []float64, period int) []float64 {
	out := make([]float64, len(input0))
	r, err := core.CORREL(0, len(input0)-1, input0, input1, period, out)
	return align(out, r, err)
}

func LinearReg(input []float64, period int) []float64 {
	out := make([]float64, len(input))
	r, err := core.LINEARREG(0, len(input)-1, input, period, out)
	return align(out, r, err)
}

func LinearRegAngle(input []float64, period int) []float64 {
	out := make([]float64, len(input))
	r, err := core.LINEARREG_ANGLE(0, len(input)-1, input, period, out)
	return align(out, r, err)
}

func LinearRegIntercept(input []float64, period int) []float64 {
	out := make([]float64, len(input))
	r, err := core.LINEARREG_INTERCEPT(0, len(input)-1, input, period, out)
	return align(out, r, err)
}

func LinearRegSlope(input []float64, period int) []float64 {
	out := make([]float64, len(input))
	r, err := core.LINEARREG_SLOPE(0, len(input)-1, input, period, out)
	return align(out, r, err)
}

func StdDev(input []float64, period int, inNbDev float64) []float64 {
	out := make([]float64, len(input))
	r, err := core.STDDEV(0, len(input)-1, input, period, inNbDev, out)
	return align(out, r, err)
}

// TSF - Time Series Forecast
func TSF(input []float64, period int) []float64 {
	out := make([]float64, len(input))
	r, err := core.TSF(0, len(input)-1, input, period, out)
	return align(out, r, err)
}

func Var(input []float64, period int) []float64 {
	out := make([]float64, len(input))
	r, err := core.VAR(0, len(input)-1, input, period, 1, out)
	return align(out, r, err)
}

/* Math Transform Functions */

func Acos(input []float64) []float64 {
	out := make([]float64, len(input))
	r, err := core.ACOS(0, len(input)-1, input, out)
	return align(out, r, err)
}

func Asin(input []float64) []float64 {
	out := make([]float64, len(input))
	r, err := core.ASIN(0, len(input)-1, input, out)
	return align(out, r, err)
}

func Atan(input []float64) []float64 {
	out := make([]float64, len(input))
	r, err := core.ATAN(0, len(input)-1, input, out)
	return align(out, r, err)
}

func Ceil(input []float64) []float64 {
	out := make([]float64, len(input))
	r, err := core.CEIL(0, len(input)-1, input, out)
	return align(out, r, err)
}

func Cos(input []float64) []float64 {
	out := make([]float64, len(input))
	r, err := core.COS(0, len(input)-1, input, out)
	return align(out, r, err)
}

func Cosh(input []float64) []float64 {
	out := make([]float64, len(input))
	r, err := core.COSH(0, len(input)-1, input, out)
	return align(out, r, err)
}

func Exp(input []float64) []float64 {
	out := make([]float64, len(input))
	r, err := core.EXP(0, len(input)-1, input, out)
	return align(out, r, err)
}

func Floor(input []float64) []float64 {
	out := make([]float64, len(input))
	r, err := core.FLOOR(0, len(input)-1, input, out)
	return align(out, r, err)
}

func Ln(input []float64) []float64 {
	out := make([]float64, len(input))
	r, err := core.LN(0, len(input)-1, input, out)
	return align(out, r, err)
}

func Log10(input []float64) []float64 {
	out := make([]float64, len(input))
	r, err := core.LOG10(0, len(input)-1, input, out)
	return align(out, r, err)
}

func Sin(input []float64) []float64 {
	out := make([]float64, len(input))
	r, err := core.SIN(0, len(input)-1, input, out)
	return align(out, r, err)
}

func Sinh(input []float64) []float64 {
	out := make([]float64, len(input))
	r, err := core.SINH(0, len(input)-1, input, out)
	return align(out, r, err)
}

func Sqrt(input []float64) []float64 {
	out := make([]float64, len(input))
	r, err := core.SQRT(0, len(input)-1, input, out)
	return align(out, r, err)
}

func Tan(input []float64) []float64 {
	out := make([]float64, len(input))
	r, err := core.TAN(0, len(input)-1, input, out)
	return align(out, r, err)
}

func Tanh(input []float64) []float64 {
	out := make([]float64, len(input))
	r, err := core.TANH(0, len(input)-1, input, out)
	return align(out, r, err)
}

/* Math Operator Functions */

func Add(input0, input1 []float64) []float64 {
	out := make([]float64, len(input0))
	r, err := core.ADD(0, len(input0)-1, input0, input1, out)
	return align(out, r, err)
}

func Div(input0, input1 []float64) []float64 {
	out := make([]float64, len(input0))
	r, err := core.DIV(0, len(input0)-1, input0, input1, out)
	return align(out, r, err)
}

func Max(input []float64, period int) []float64 {
	out := make([]float64, len(input))
	r, err := core.MAX(0, len(input)-1, input, period, out)
	return align(out, r, err)
}

func MaxIndex(input []float64, period int) []float64 {
	out := make([]int32, len(input))
	r, err := core.MAXINDEX(0, len(input)-1, input, period, out)
	return alignInts(out, r, err)
}

func Min(input []float64, period int) []float64 {
	out := make([]float64, len(input))
	r, err := core.MIN(0, len(input)-1, input, period, out)
	return align(out, r, err)
}

func MinIndex(input []float64, period int) []float64 {
	out := make([]int32, len(input))
	r, err := core.MININDEX(0, len(input)-1, input, period, out)
	return alignInts(out, r, err)
}

func MinMax(input []float64, period int) ([]float64, []float64) {
	out0 := make([]float64, len(input))
	out1 := make([]float64, len(input))
	r, err := core.MINMAX(0, len(input)-1, input, period, out0, out1)
	return align(out0, r, err), align(out1, r, err)
}

func MinMaxIndex(input []float64, period int) ([]float64, []float64) {
	out0 := make([]int32, len(input))
	out1 := make([]int32, len(input))
	r, err := core.MINMAXINDEX(0, len(input)-1, input, period, out0, out1)
	return alignInts(out0, r, err), alignInts(out1, r, err)
}

func Mult(input0, input1 []float64) []float64 {
	out := make([]float64, len(input0))
	r, err := core.MULT(0, len(input0)-1, input0, input1, out)
	return align(out, r, err)
}

func Sub(input0, input1 []float64) []float64 {
	out := make([]float64, len(input0))
	r, err := core.SUB(0, len(input0)-1, input0, input1, out)
	return align(out, r, err)
}

func Sum(input []float64, period int) []float64 {
	out := make([]float64, len(input))
	r, err := core.SUM(0, len(input)-1, input, period, out)
	return align(out, r, err)
}

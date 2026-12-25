package indicator

import (
	"fmt"
	"time"

	"github.com/raykavin/xtrader/indicator"
	"github.com/raykavin/xtrader/model"
	"github.com/raykavin/xtrader/ui"
)

func Stoch(fastK, slowK, slowD int, colorK, colorD string) ui.CustomIndicator {
	return &stoch{
		FastK:  fastK,
		SlowK:  slowK,
		SlowD:  slowD,
		ColorK: colorK,
		ColorD: colorD,
	}
}

type stoch struct {
	FastK   int
	SlowK   int
	SlowD   int
	ColorK  string
	ColorD  string
	ValuesK model.Series[float64]
	ValuesD model.Series[float64]
	Time    []time.Time
}

func (e stoch) Warmup() int {
	return e.SlowD + e.SlowK
}

func (e stoch) Name() string {
	return fmt.Sprintf("STOCH(%d, %d, %d)", e.FastK, e.SlowK, e.SlowD)
}

func (e stoch) Overlay() bool {
	return false
}

func (e *stoch) Load(dataframe *model.Dataframe) {
	e.ValuesK, e.ValuesD = indicator.Stoch(
		dataframe.High, dataframe.Low, dataframe.Close, e.FastK, e.SlowK, indicator.TypeSMA, e.SlowD, indicator.TypeSMA,
	)
	e.Time = dataframe.Time
}

func (e stoch) Metrics() []ui.IndicatorMetric {
	return []ui.IndicatorMetric{
		{
			Color:  e.ColorK,
			Name:   "K",
			Style:  "line",
			Values: e.ValuesK,
			Time:   e.Time,
		},
		{
			Color:  e.ColorD,
			Name:   "D",
			Style:  "line",
			Values: e.ValuesD,
			Time:   e.Time,
		},
	}
}

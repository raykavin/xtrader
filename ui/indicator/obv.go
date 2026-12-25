package indicator

import (
	"time"

	"github.com/raykavin/xtrader/indicator"
	"github.com/raykavin/xtrader/model"
	"github.com/raykavin/xtrader/ui"
)

func OBV(color string) ui.CustomIndicator {
	return &obv{
		Color: color,
	}
}

type obv struct {
	Color  string
	Values model.Series[float64]
	Time   []time.Time
}

func (e obv) Warmup() int {
	return 0
}

func (e obv) Name() string {
	return "OBV"
}

func (e obv) Overlay() bool {
	return false
}

func (e *obv) Load(df *model.Dataframe) {
	e.Values = indicator.OBV(df.Close, df.Volume)
	e.Time = df.Time
}

func (e obv) Metrics() []ui.IndicatorMetric {
	return []ui.IndicatorMetric{
		{
			Color:  e.Color,
			Style:  "line",
			Values: e.Values,
			Time:   e.Time,
		},
	}
}

package indicator

import (
	"fmt"
	"time"

	"github.com/raykavin/xtrader/indicator"
	"github.com/raykavin/xtrader/model"
	"github.com/raykavin/xtrader/ui"
)

func CCI(period int, color string) ui.CustomIndicator {
	return &cci{
		Period: period,
		Color:  color,
	}
}

type cci struct {
	Period int
	Color  string
	Values model.Series[float64]
	Time   []time.Time
}

func (c cci) Warmup() int {
	return c.Period
}

func (c cci) Name() string {
	return fmt.Sprintf("CCI(%d)", c.Period)
}

func (c cci) Overlay() bool {
	return false
}

func (c *cci) Load(dataframe *model.Dataframe) {
	c.Values = indicator.CCI(dataframe.High, dataframe.Low, dataframe.Close, c.Period)[c.Period:]
	c.Time = dataframe.Time[c.Period:]
}

func (c cci) Metrics() []ui.IndicatorMetric {
	return []ui.IndicatorMetric{
		{
			Color:  c.Color,
			Style:  "line",
			Values: c.Values,
			Time:   c.Time,
		},
	}
}

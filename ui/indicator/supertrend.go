package indicator

import (
	"fmt"
	"time"

	"github.com/raykavin/xtrader/indicator"
	"github.com/raykavin/xtrader/model"
	"github.com/raykavin/xtrader/ui"
)

func Spertrend(period int, factor float64, color string) ui.CustomIndicator {
	return &supertrend{
		Period: period,
		Factor: factor,
		Color:  color,
	}
}

type supertrend struct {
	Period     int
	Factor     float64
	Color      string
	SuperTrend model.Series[float64]
	Time       []time.Time
}

func (s supertrend) Warmup() int {
	return s.Period
}

func (s supertrend) Name() string {
	return fmt.Sprintf("SuperTrend(%d,%.1f)", s.Period, s.Factor)
}

func (s supertrend) Overlay() bool {
	return true
}

func (s *supertrend) Load(df *model.Dataframe) {
	if len(df.Time) < s.Period {
		return
	}

	s.Time = df.Time[s.Period:]
	s.SuperTrend = indicator.SuperTrend(df.High, df.Low, df.Close, s.Period, s.Factor)[s.Period:]
}

func (s supertrend) Metrics() []ui.IndicatorMetric {
	return []ui.IndicatorMetric{
		{
			Style:  "scatter",
			Color:  s.Color,
			Values: s.SuperTrend,
			Time:   s.Time,
		},
	}
}

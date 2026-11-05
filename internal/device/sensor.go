package device

import "strings"

// SensorClass says what a reading measures, from its unit.
func SensorClass(unit string) string {
	switch strings.TrimSpace(unit) {
	case "°C", "C", "°F":
		return "temperature"
	case "V", "V AC", "V DC", "mV":
		return "voltage"
	case "A", "A AC", "mA":
		return "current"
	case "W", "kW", "mW", "VA":
		return "power"
	case "Hz", "kHz", "MHz":
		return "frequency"
	case "%RH":
		return "humidity"
	case "RPM", "rpm":
		return "fanspeed"
	case "dBm":
		return "dbm"
	case "%":
		return "percent"
	}
	return "other"
}

// SensorLimits are the limits that apply to a reading: alert outside Low and High, warn outside
// WarnLow and WarnHigh. A nil limit doesn't apply.
type SensorLimits struct {
	Low      *float64 `json:"low"`
	WarnLow  *float64 `json:"warn_low"`
	WarnHigh *float64 `json:"warn_high"`
	High     *float64 `json:"high"`
}

func scaled(base, factor float64) *float64 {
	v := base * factor
	return &v
}

func fixed(v float64) *float64 { return &v }

// calculatedLimits works out sensible limits from what a reading was when it was first seen, for
// the kinds of reading where that says something about what's normal. They're never worked out from
// the reading now, because then it could never go outside them.
func calculatedLimits(class string, baseline float64) SensorLimits {
	if class == "temperature" {
		return temperatureLimits(baseline)
	}
	if baseline == 0 {
		return SensorLimits{}
	}
	upper, lower := baseline, baseline
	if baseline < 0 {
		upper, lower = -baseline, -baseline
	}
	switch class {
	case "voltage":
		return SensorLimits{Low: fixed(baseline - 0.15*lower), WarnLow: fixed(baseline - 0.10*lower), WarnHigh: fixed(baseline + 0.10*upper), High: fixed(baseline + 0.15*upper)}
	case "humidity":
		return SensorLimits{Low: fixed(20), WarnLow: fixed(25), WarnHigh: fixed(65), High: fixed(70)}
	case "frequency":
		return SensorLimits{Low: scaled(baseline, 0.95), WarnLow: scaled(baseline, 0.97), WarnHigh: scaled(baseline, 1.03), High: scaled(baseline, 1.05)}
	case "current", "power":
		return SensorLimits{WarnHigh: scaled(baseline, 1.3), High: scaled(baseline, 1.5)}
	case "fanspeed":
		return SensorLimits{Low: scaled(baseline, 0.8), WarnLow: scaled(baseline, 0.85), WarnHigh: scaled(baseline, 1.5), High: scaled(baseline, 1.8)}
	}
	return SensorLimits{}
}

// Equipment is comfortable well above any room or outdoor air, so limits never fall below these. A
// module first read on a cold morning would otherwise alert as soon as the sun came up: scaling
// a reading of 2 °C by 1.6 gives a limit of 3.2 °C.
const (
	warmestNormalWarn  = 60.0
	warmestNormalAlert = 70.0
	coldestPlausible   = -40.0 // below this the sensor is broken; outdoor gear reads under zero all winter
	marginBelow        = -20.0 // well below any first reading outdoors, so it's a margin to a critical point
)

func temperatureLimits(baseline float64) SensorLimits {
	if baseline < marginBelow {
		return SensorLimits{High: fixed(0)} // reaching zero is reaching the critical point
	}
	return SensorLimits{
		Low:      fixed(coldestPlausible),
		WarnHigh: fixed(max(baseline*1.5, warmestNormalWarn)),
		High:     fixed(max(baseline*1.6, warmestNormalAlert)),
	}
}

func first(chosen, calculated *float64) *float64 {
	if chosen != nil {
		return chosen
	}
	return calculated
}

// EffectiveLimits combines the limits someone set with calculated ones, which fill any gaps.
func EffectiveLimits(class string, baseline *float64, auto bool, custom SensorLimits) SensorLimits {
	var calculated SensorLimits
	if auto && baseline != nil {
		calculated = calculatedLimits(class, *baseline)
	}
	return SensorLimits{
		Low:      first(custom.Low, calculated.Low),
		WarnLow:  first(custom.WarnLow, calculated.WarnLow),
		WarnHigh: first(custom.WarnHigh, calculated.WarnHigh),
		High:     first(custom.High, calculated.High),
	}
}

// ReadingEvent says how a reading stands: ok, warning, alert or ignore. A state the device itself reports
// counts as well as the limits.
func ReadingEvent(value *float64, limits SensorLimits, state string, ignored bool) string {
	if ignored {
		return "ignore"
	}
	if state == "critical" {
		return "alert"
	}
	warning := state == "warning"
	if value != nil {
		v := *value
		if (limits.High != nil && v > *limits.High) || (limits.Low != nil && v < *limits.Low) {
			return "alert"
		}
		if (limits.WarnHigh != nil && v > *limits.WarnHigh) || (limits.WarnLow != nil && v < *limits.WarnLow) {
			warning = true
		}
	}
	if warning {
		return "warning"
	}
	return "ok"
}

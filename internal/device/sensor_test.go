package device

import "testing"

func TestSensorClass(t *testing.T) {
	for unit, want := range map[string]string{"°C": "temperature", "V": "voltage", "mA": "current", "W": "power", "MHz": "frequency", "%RH": "humidity", "rpm": "fanspeed", "dBm": "dbm", "%": "percent", "": "other", "clients": "other"} {
		if got := SensorClass(unit); got != want {
			t.Errorf("%q: %s", unit, got)
		}
	}
}

func TestLimitsAndEvents(t *testing.T) {
	num := func(v float64) *float64 { return &v }
	base := num(40.0)
	limits := EffectiveLimits("temperature", base, true, SensorLimits{})
	if limits.High == nil || *limits.High != 64 || *limits.WarnHigh != 60 || *limits.Low != 0 {
		t.Fatalf("temperature: %+v", limits)
	}
	for value, want := range map[float64]string{40: "ok", 61: "warning", 65: "alert", -1: "alert"} {
		if got := ReadingEvent(num(value), limits, "", false); got != want {
			t.Errorf("%v: %s, want %s", value, got, want)
		}
	}
	// Someone's own limit wins, and calculated ones fill the gaps.
	mine := EffectiveLimits("temperature", base, true, SensorLimits{High: num(50)})
	if *mine.High != 50 || *mine.WarnHigh != 60 {
		t.Errorf("custom: %+v", mine)
	}
	// Calculation can be turned off.
	if off := EffectiveLimits("temperature", base, false, SensorLimits{}); off.High != nil {
		t.Errorf("auto off: %+v", off)
	}
	// Nothing can be worked out from no reading, or from zero, or for dBm.
	for _, c := range []struct {
		class string
		base  *float64
	}{{"temperature", nil}, {"fanspeed", num(0)}, {"dbm", num(-5)}, {"other", num(5)}} {
		if got := EffectiveLimits(c.class, c.base, true, SensorLimits{}); got != (SensorLimits{}) {
			t.Errorf("%s: %+v", c.class, got)
		}
	}
	// Negative voltage still gets low below high.
	v := EffectiveLimits("voltage", num(-12), true, SensorLimits{})
	if *v.Low >= *v.High || *v.Low != -13.8 || *v.High != -10.2 {
		t.Errorf("negative voltage: low %v high %v", *v.Low, *v.High)
	}
	// A negative temperature is a margin: reaching zero is the problem.
	m := EffectiveLimits("temperature", num(-20), true, SensorLimits{})
	if *m.High != 0 || m.Low != nil {
		t.Errorf("margin: %+v", m)
	}
	if got := ReadingEvent(num(5), m, "", false); got != "alert" {
		t.Errorf("margin passed: %s", got)
	}
	// The device's own state counts, and ignoring wins over everything.
	if got := ReadingEvent(num(1), SensorLimits{}, "critical", false); got != "alert" {
		t.Errorf("critical state: %s", got)
	}
	if got := ReadingEvent(nil, SensorLimits{}, "warning", false); got != "warning" {
		t.Errorf("warning state: %s", got)
	}
	if got := ReadingEvent(num(999), limits, "critical", true); got != "ignore" {
		t.Errorf("ignored: %s", got)
	}
}

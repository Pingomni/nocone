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
	if limits.High == nil || *limits.High != 70 || *limits.WarnHigh != 60 || *limits.Low != -40 {
		t.Fatalf("temperature: %+v", limits)
	}
	for value, want := range map[float64]string{40: "ok", -5: "ok", 61: "warning", 71: "alert", -41: "alert"} {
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
	m := EffectiveLimits("temperature", num(-30), true, SensorLimits{})
	if *m.High != 0 || m.Low != nil {
		t.Errorf("margin: %+v", m)
	}
	if got := ReadingEvent(num(5), m, "", false); got != "alert" {
		t.Errorf("margin passed: %s", got)
	}
	// A module first read on a cold morning doesn't alert when the day warms up, or in winter. These
	// are the readings a real outdoor SFP gave: first seen at 2 °C, then 5.
	for _, first := range []float64{2, 0, -3} {
		cold := EffectiveLimits("temperature", num(first), true, SensorLimits{})
		for _, value := range []float64{5, 35, 55, -15} {
			if got := ReadingEvent(num(value), cold, "", false); got != "ok" {
				t.Errorf("first seen at %v, reading %v: %s", first, value, got)
			}
		}
		if got := ReadingEvent(num(75), cold, "", false); got != "alert" {
			t.Errorf("first seen at %v, a really hot module passed: %s", first, got)
		}
	}
	// Something that normally runs hot still gets limits above where it runs.
	hot := EffectiveLimits("temperature", num(60), true, SensorLimits{})
	if *hot.WarnHigh != 90 || *hot.High != 96 {
		t.Errorf("hot: %+v", hot)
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

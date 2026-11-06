package alert

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"text/template"
	"time"
)

// Message templates use Go's text/template, with the details of Message and a few helpers. A
// template is tried on a sample alert when it's saved, so a mistake shows then rather than at
// 3 a.m.; one that still fails when sending falls back to the standard text.

const maxTemplate = 2000

var unknownField = regexp.MustCompile(`can't evaluate field (\w+)`)

var templateFuncs = template.FuncMap{
	"upper": strings.ToUpper,
	"lower": strings.ToLower,
	// join lists names, such as {{join .Affected ", "}}.
	"join": strings.Join,
	// time writes a time in the given timezone, such as {{time .StartedAt "Europe/Tirane"}}.
	"time": func(t time.Time, zone string) string {
		if loc, err := time.LoadLocation(zone); err == nil {
			t = t.In(loc)
		}
		return t.Format("2006-01-02 15:04 MST")
	},
	// since says how long ago, such as "12 min".
	"since": func(t time.Time) string {
		d := time.Since(t)
		switch {
		case d < time.Hour:
			return fmt.Sprintf("%d min", int(d.Minutes()))
		case d < 48*time.Hour:
			return fmt.Sprintf("%.1f h", d.Hours())
		}
		return fmt.Sprintf("%d days", int(d.Hours()/24))
	},
}

func parseTemplate(text string) (*template.Template, error) {
	return template.New("message").Option("missingkey=zero").Funcs(templateFuncs).Parse(text)
}

// SampleMessage is an alert to try templates on.
func SampleMessage() Message {
	fired := time.Now().Add(-12 * time.Minute)
	return Message{
		AlertID: "00000000-0000-0000-0000-000000000000", Event: "firing", Severity: "critical", Rule: "Device down",
		DeviceID: "00000000-0000-0000-0000-000000000000", Device: "core-router-1", Text: "core-router-1 is not responding",
		Host: "10.0.0.1", Location: "Tirana DC, rack 4", Fields: map[string]string{"Owner": "Network team", "Circuit": "ALB-4471"},
		Affected:  []string{"Acme Bank", "Hosting project 7"},
		StartedAt: fired.Add(-2 * time.Minute), FiredAt: &fired,
	}
}

// CheckTemplate parses a template and runs it on the sample alert.
func CheckTemplate(text string) error {
	if len(text) > maxTemplate {
		return errors.New("the message template must be at most 2000 characters")
	}
	_, err := RenderTemplate(text, SampleMessage())
	return err
}

// RenderTemplate writes a message with a template, for previews.
func RenderTemplate(text string, m Message) (string, error) {
	tmpl, err := parseTemplate(text)
	if err != nil {
		return "", errors.New("the message template isn't valid: " + strings.TrimPrefix(err.Error(), "template: message:"))
	}
	var b strings.Builder
	if err := tmpl.Execute(&b, m); err != nil {
		if found := unknownField.FindStringSubmatch(err.Error()); found != nil {
			return "", fmt.Errorf("there's no detail called .%s; use one from the list", found[1])
		}
		return "", errors.New("the message template can't be filled in: " + strings.TrimPrefix(err.Error(), "template: message:"))
	}
	return b.String(), nil
}

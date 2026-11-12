package alert

import (
	"context"
	"testing"
)

func TestAppNotificationChannelNeedsNoSettings(t *testing.T) {
	if err := (ChannelConfig{}).Validate("push"); err != nil {
		t.Fatalf("a channel with nothing to set was refused: %v", err)
	}
	if got := (ChannelConfig{}).Target("push"); got == "" {
		t.Fatal("no words for where it goes")
	}
	// Without the service, or without knowing whose alert it is, nothing is sent and it says so.
	if err := NewSender().Send(context.Background(), "push", ChannelConfig{}, Message{Severity: "critical", Text: "x"}); err == nil {
		t.Fatal("sending with no push service reported success")
	}
}

package gnmi

import (
	"context"
	"strings"
	"testing"
	"time"

	pb "github.com/openconfig/gnmi/proto/gnmi"
)

// A path longer than any real one is skipped rather than kept as a label.
func TestLongPathsAreSkipped(t *testing.T) {
	long := &pb.Path{Elem: []*pb.PathElem{{Name: "a", Key: map[string]string{"name": strings.Repeat("x", maxPathText)}}, {Name: "b"}}}
	address := startTarget(t, &fakeTarget{password: "pw", updates: []*pb.Notification{{Timestamp: time.Now().UnixNano(), Update: []*pb.Update{
		{Path: long, Val: &pb.TypedValue{Value: &pb.TypedValue_UintVal{UintVal: 1}}},
		update("/short", &pb.TypedValue{Value: &pb.TypedValue_UintVal{UintVal: 2}}),
	}}}})
	writer := &capture{}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = streamToEnd(ctx, testCollector(writer), Target{DeviceID: "d", Address: address, Paths: []string{DefaultPath}, Creds: Credentials{Password: "pw"}})
	writer.mu.Lock()
	defer writer.mu.Unlock()
	if len(writer.samples) != 1 || writer.samples[0].Labels["path"] != "/short" {
		t.Fatalf("samples %+v", writer.samples)
	}
}

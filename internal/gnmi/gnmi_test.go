package gnmi

import (
	"context"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	pb "github.com/openconfig/gnmi/proto/gnmi"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/Pingomni/nocone/internal/metrics"
)

// fakeTarget speaks real gRPC and the real gNMI service definition, as a device would.
type fakeTarget struct {
	pb.UnimplementedGNMIServer
	mu       sync.Mutex
	got      *pb.SubscriptionList
	updates  []*pb.Notification
	password string
}

func (f *fakeTarget) Subscribe(stream pb.GNMI_SubscribeServer) error {
	md, _ := metadata.FromIncomingContext(stream.Context())
	if len(md["password"]) == 0 || md["password"][0] != f.password {
		return status.Error(codes.Unauthenticated, "bad login")
	}
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	f.mu.Lock()
	f.got = first.GetSubscribe()
	updates := f.updates
	f.mu.Unlock()
	for _, n := range updates {
		if err := stream.Send(&pb.SubscribeResponse{Response: &pb.SubscribeResponse_Update{Update: n}}); err != nil {
			return err
		}
	}
	return stream.Send(&pb.SubscribeResponse{Response: &pb.SubscribeResponse_SyncResponse{SyncResponse: true}})
}

func startTarget(t *testing.T, f *fakeTarget) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer()
	pb.RegisterGNMIServer(server, f)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	return listener.Addr().String()
}

type capture struct {
	mu      sync.Mutex
	samples []metrics.Sample
}

func (c *capture) Write(_ context.Context, s []metrics.Sample) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.samples = append(c.samples, s...)
	return nil
}

func update(path string, value *pb.TypedValue) *pb.Update {
	parsed, err := ParsePath(path)
	if err != nil {
		panic(err)
	}
	return &pb.Update{Path: parsed, Val: value}
}

// streamToEnd runs a stream until the fake target has sent everything and hangs up.
func streamToEnd(ctx context.Context, c *Collector, target Target) error {
	return c.Stream(ctx, target)
}

func testCollector(writer Writer) *Collector {
	c := &Collector{writer: writer}
	c.usePlaintext()
	return c
}

func TestStreamStoresNumbers(t *testing.T) {
	prefix, err := ParsePath("/interfaces/interface[name=Eth1]/state/counters")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeTarget{password: "pw", updates: []*pb.Notification{{
		Timestamp: time.Now().UnixNano(), Prefix: prefix,
		Update: []*pb.Update{
			update("/in-octets", &pb.TypedValue{Value: &pb.TypedValue_UintVal{UintVal: 1234}}),
			update("/out-octets", &pb.TypedValue{Value: &pb.TypedValue_IntVal{IntVal: 77}}),
			update("/description", &pb.TypedValue{Value: &pb.TypedValue_StringVal{StringVal: "text is skipped"}}),
		},
	}}}
	address := startTarget(t, f)
	writer := &capture{}
	c := testCollector(writer)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	target := Target{DeviceID: "11111111-1111-4111-8111-111111111111", TenantID: "22222222-2222-4222-8222-222222222222", Address: address, Paths: []string{DefaultPath}, Creds: Credentials{Username: "u", Password: "pw"}}
	if err := streamToEnd(ctx, c, target); err == nil || !strings.Contains(err.Error(), "closed") {
		t.Fatalf("err %v", err)
	}
	writer.mu.Lock()
	defer writer.mu.Unlock()
	values := map[string]float64{}
	for _, s := range writer.samples {
		if s.Labels["tenant"] != target.TenantID || s.Labels["device"] != target.DeviceID {
			t.Errorf("labels %v", s.Labels)
		}
		values[s.Labels["path"]] = s.Value
	}
	if values["/interfaces/interface[name=Eth1]/state/counters/in-octets"] != 1234 || values["/interfaces/interface[name=Eth1]/state/counters/out-octets"] != 77 || len(values) != 2 {
		t.Fatalf("values %v", values)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.got.GetMode() != pb.SubscriptionList_STREAM || len(f.got.GetSubscription()) != 1 || f.got.GetSubscription()[0].GetMode() != pb.SubscriptionMode_SAMPLE {
		t.Fatalf("request %+v", f.got)
	}
}

func TestWrongPasswordIsReported(t *testing.T) {
	address := startTarget(t, &fakeTarget{password: "right"})
	c := testCollector(&capture{})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := streamToEnd(ctx, c, Target{DeviceID: "d", Address: address, Paths: []string{DefaultPath}, Creds: Credentials{Username: "u", Password: "wrong"}})
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("err %v", err)
	}
}

func TestSeriesAreBounded(t *testing.T) {
	var updates []*pb.Update
	for i := range maxSeries + 200 {
		updates = append(updates, update(fmt.Sprintf("/a[name=%d]/b", i), &pb.TypedValue{Value: &pb.TypedValue_UintVal{UintVal: 1}}))
	}
	address := startTarget(t, &fakeTarget{password: "pw", updates: []*pb.Notification{{Timestamp: time.Now().UnixNano(), Update: updates}}})
	writer := &capture{}
	c := testCollector(writer)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := streamToEnd(ctx, c, Target{DeviceID: "d", Address: address, Paths: []string{DefaultPath}, Creds: Credentials{Password: "pw"}}); err == nil {
		t.Fatal("no error")
	}
	writer.mu.Lock()
	defer writer.mu.Unlock()
	if len(writer.samples) != maxSeries {
		t.Fatalf("%d samples kept", len(writer.samples))
	}
}

func TestBadClockDoesntScatterPoints(t *testing.T) {
	address := startTarget(t, &fakeTarget{password: "pw", updates: []*pb.Notification{{Timestamp: 1000, Update: []*pb.Update{update("/a", &pb.TypedValue{Value: &pb.TypedValue_UintVal{UintVal: 1}})}}}})
	writer := &capture{}
	c := testCollector(writer)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := streamToEnd(ctx, c, Target{DeviceID: "d", Address: address, Paths: []string{DefaultPath}, Creds: Credentials{Password: "pw"}}); err == nil {
		t.Fatal("no error")
	}
	writer.mu.Lock()
	defer writer.mu.Unlock()
	if len(writer.samples) != 1 || time.Since(writer.samples[0].At) > time.Minute {
		t.Fatalf("%+v", writer.samples)
	}
}

func TestPaths(t *testing.T) {
	path, err := ParsePath("/a/b[name=x]/c")
	if err != nil || pathText(nil, path) != "/a/b[name=x]/c" {
		t.Fatalf("%v %v", path, err)
	}
	for _, bad := range []string{"no-slash", "/a[unfinished", "/a[novalue]", "/[x=1]", "/" + strings.Repeat("a", 600)} {
		if _, err := ParsePath(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	for address, ok := range map[string]bool{"router:9339": true, "10.0.0.1:57400": true, "router": false, ":9339": false} {
		if err := CheckAddress(address); (err == nil) != ok {
			t.Errorf("%s: %v", address, err)
		}
	}
}

func TestCollectorChecksCertificatesUnlessToldNot(t *testing.T) {
	file, err := os.CreateTemp(t.TempDir(), "ca")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString("not a certificate"); err != nil {
		t.Fatal(err)
	}
	file.Close()
	if _, err := NewCollector(nil, nil, &capture{}, file.Name(), false); err == nil {
		t.Fatal("a bad CA file was accepted")
	}
	if _, err := NewCollector(nil, nil, &capture{}, "/nonexistent", false); err == nil {
		t.Fatal("a missing CA file was accepted")
	}
}

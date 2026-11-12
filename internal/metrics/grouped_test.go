package metrics

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// A query that falls back from a newer metric to an older one returns both for the same device.
// Together they are one history, and neither may wipe out the other.
func TestQueryGroupedJoinsSeriesWithTheSameLabel(t *testing.T) {
	store := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"matrix","result":[
			{"metric":{"__name__":"new","device":"a"},"values":[[7200,"1"],[10800,"0.5"]]},
			{"metric":{"__name__":"old","device":"a"},"values":[[0,"1"],[3600,"1"],[7200,"0"]]},
			{"metric":{"__name__":"new","device":"b"},"values":[[3600,"1"]]}]}}`)
	}))
	defer store.Close()
	c := New(store.URL)
	c.http = store.Client()
	times, got, err := c.QueryGrouped(context.Background(), "x", "device", time.Unix(0, 0), time.Unix(10800, 0), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if len(times) != 4 || len(got) != 2 {
		t.Fatalf("times %v, %d groups", times, len(got))
	}
	a := got["a"]
	want := []float64{1, 1, 1, 0.5} // the old metric's two hours, then the new one's, which wins where both speak
	for i, w := range want {
		if a[i] == nil || *a[i] != w {
			t.Fatalf("hour %d = %v, want %v", i, a[i], w)
		}
	}
	if b := got["b"]; b[0] != nil || b[1] == nil || *b[1] != 1 {
		t.Fatalf("b = %v", b)
	}
}

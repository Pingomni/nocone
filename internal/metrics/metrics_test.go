package metrics

import (
	"bytes"
	"testing"
	"time"
)

func TestEncodeSampleEscapesLabels(t *testing.T) {
	var b bytes.Buffer
	encodeSample(&b, Sample{Name: "m", Labels: map[string]string{"b": `a"b\c`, "a": "x"}, Value: 1.5, At: time.UnixMilli(1000)})
	want := `m{a="x",b="a\"b\\c"} 1.5 1000` + "\n"
	if b.String() != want {
		t.Fatalf("got %q want %q", b.String(), want)
	}
}

func TestDecodeVectorSkipsBadValues(t *testing.T) {
	body := []byte(`{"data":{"result":[{"metric":{"device":"a"},"value":[1,"0.5"]},{"metric":{"device":"b"},"value":[1,"NaN"]},{"metric":{},"value":[1,"1"]}]}}`)
	got, err := decodeVector(body, "device")
	if err != nil || len(got) != 1 || got["a"] != 0.5 {
		t.Fatalf("%v %v", got, err)
	}
}

func TestTrimEmptyKeepsMiddleGaps(t *testing.T) {
	v := 1.0
	r := trimEmpty(RangeResult{
		Times:  []int64{1, 2, 3, 4, 5},
		Series: []Series{{Values: []*float64{nil, &v, nil, &v, nil}}},
	})
	if len(r.Times) != 3 || r.Times[0] != 2 || r.Series[0].Values[1] != nil {
		t.Fatalf("got %+v", r)
	}
	empty := trimEmpty(RangeResult{Times: []int64{1, 2}, Series: []Series{{Values: []*float64{nil, nil}}}})
	if len(empty.Times) != 0 || len(empty.Series[0].Values) != 0 {
		t.Fatalf("got %+v", empty)
	}
}

func TestDecodeMatrixAlignsAndKeepsGaps(t *testing.T) {
	body := []byte(`{"data":{"result":[{"values":[[100,"1.5"],[120,"2"],[140,"NaN"]]}]}}`)
	got, err := decodeMatrix(body, 100, 10, 5)
	if err != nil {
		t.Fatal(err)
	}
	if got[0] == nil || *got[0] != 1.5 || got[1] != nil || got[2] == nil || *got[2] != 2 || got[4] != nil {
		t.Fatalf("misaligned values: %v", got)
	}
}

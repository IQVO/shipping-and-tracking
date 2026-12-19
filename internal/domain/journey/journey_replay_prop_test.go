package journey

import (
	"errors"
	"reflect"
	"testing"

	"pgregory.net/rapid"
)

// TestApplyingTheSameScansTwiceAddsNothingProp: a replay of a scan sequence (same ids) is refused one by one
// with ErrDuplicateScan, and the journey is exactly as after the first delivery.
func TestApplyingTheSameScansTwiceAddsNothingProp(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		h := newJMHarness(rt, nil)
		for i := 0; i < rapid.IntRange(1, 12).Draw(rt, "scans"); i++ {
			h.scan(rt)
		}
		if h.j.State().Terminal() {
			return
		}
		after := h.j.Snapshot()
		for _, s := range h.j.Scans() {
			_, err := h.j.RecordScan(ScanInput{ID: s.ID, NodeID: s.NodeID, Type: s.Type, At: s.At}, h.clock)
			if !errors.Is(err, ErrDuplicateScan) {
				rt.Fatalf("replaying %s = %v, want ErrDuplicateScan", s.ID, err)
			}
		}
		if !reflect.DeepEqual(after, h.j.Snapshot()) {
			rt.Fatal("a replayed scan changed the journey")
		}
	})
}

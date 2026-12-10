package zones

import (
	"reflect"
	"testing"
	"time"
)

func TestSlot(t *testing.T) {
	if got := Slot(time.Unix(899, 0), 15*time.Minute); got != 0 {
		t.Errorf("Slot(899) = %d, want 0", got)
	}
	if got := Slot(time.Unix(1800, 0), 15*time.Minute); got != 2 {
		t.Errorf("Slot(1800) = %d, want 2", got)
	}
	if got := Slot(time.Unix(900, 0), 15*time.Minute); got != 1 {
		t.Errorf("Slot(900) = %d, want 1", got)
	}
}

func equalCands(n int) []candidate {
	c := make([]candidate, n)
	for i := range c {
		c[i] = candidate{ServerID: int64(i + 1), Weight: 1}
	}
	return c
}

func ids(cs []candidate) []int64 {
	r := make([]int64, len(cs))
	for i, c := range cs {
		r[i] = c.ServerID
	}
	return r
}

func TestRankDeterministic(t *testing.T) {
	a := rank("de", V4, 7, equalCands(8))
	b := rank("de", V4, 7, equalCands(8))
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("rank differs between calls: %v vs %v", ids(a), ids(b))
	}
	if len(a) != 8 {
		t.Fatalf("len = %d, want 8", len(a))
	}
	// The input slice is not reordered.
	in := equalCands(8)
	rank("de", V4, 7, in)
	if !reflect.DeepEqual(in, equalCands(8)) {
		t.Errorf("rank modified its input")
	}
	// The zone and the IP version take part in the hash.
	if reflect.DeepEqual(ids(a), ids(rank("fr", V4, 7, equalCands(8)))) &&
		reflect.DeepEqual(ids(a), ids(rank("de", V6, 7, equalCands(8)))) {
		t.Errorf("zone and IP version don't affect the order")
	}
}

func TestRankChangesWithSlot(t *testing.T) {
	first := map[int64]bool{}
	for slot := int64(0); slot <= 20; slot++ {
		first[rank("de", V4, slot, equalCands(5))[0].ServerID] = true
	}
	if len(first) < 2 {
		t.Errorf("first place never changed over 21 slots: %v", first)
	}
}

func TestRankFirstPlaceShare(t *testing.T) {
	cands := []candidate{{1, 1}, {2, 2}, {3, 3}}
	const slots = 6000
	counts := map[int64]int{}
	for slot := int64(0); slot < slots; slot++ {
		counts[rank("de", V4, slot, cands)[0].ServerID]++
	}
	for id, want := range map[int64]float64{1: 1.0 / 6, 2: 2.0 / 6, 3: 3.0 / 6} {
		got := float64(counts[id]) / slots
		if got < want-0.03 || got > want+0.03 {
			t.Errorf("server %d first %.3f of slots, want %.3f ± 0.03", id, got, want)
		}
	}
}

func TestRankDropsRemovedOnly(t *testing.T) {
	for slot := int64(0); slot < 50; slot++ {
		full := rank("de", V4, slot, equalCands(6))
		var rest []candidate
		for _, c := range equalCands(6) {
			if c.ServerID != 3 {
				rest = append(rest, c)
			}
		}
		less := rank("de", V4, slot, rest)
		var want []int64
		for _, c := range full {
			if c.ServerID != 3 {
				want = append(want, c.ServerID)
			}
		}
		if !reflect.DeepEqual(want, ids(less)) {
			t.Fatalf("slot %d: order after removal %v, want %v", slot, ids(less), want)
		}
	}
}

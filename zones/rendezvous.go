package zones

import (
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math"
	"slices"
	"time"
)

// Slot returns the number of the time slot containing t, floor(unix / length).
func Slot(t time.Time, length time.Duration) int64 {
	secs := int64(length / time.Second)
	u := t.Unix()
	s := u / secs
	if u%secs < 0 {
		s--
	}
	return s
}

// SlotStart returns the start of slot n, the inverse of Slot.
func SlotStart(n int64, length time.Duration) time.Time {
	return time.Unix(n*int64(length/time.Second), 0)
}

// candidate is a server that can be ranked for a zone. Weight must be
// positive.
type candidate struct {
	ServerID int64
	Weight   float64
}

type scored struct {
	candidate
	score float64
}

// rank orders cands by weighted rendezvous hashing: lowest score first,
// where the score is -ln(h)/Weight and h is a uniform value in (0,1) from
// a hash of the zone, IP version, slot and server ID. Ties are broken by
// server ID. The input is not modified.
func rank(zone string, v IPVersion, slot int64, cands []candidate) []candidate {
	s := make([]scored, len(cands))
	for i, c := range cands {
		sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%d|%d", zone, v, slot, c.ServerID)))
		u := binary.BigEndian.Uint64(sum[:8])
		h := (float64(u>>11) + 0.5) / (1 << 53)
		s[i] = scored{candidate: c, score: -math.Log(h) / c.Weight}
	}
	slices.SortFunc(s, func(a, b scored) int {
		return cmp.Or(cmp.Compare(a.score, b.score), cmp.Compare(a.ServerID, b.ServerID))
	})
	out := make([]candidate, len(s))
	for i := range s {
		out[i] = s[i].candidate
	}
	return out
}

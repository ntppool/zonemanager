package zones

import (
	"fmt"
	"math"
)

// eps is the relative tolerance for feasibility and limit checks.
const eps = 1e-9

// Member is a server's share of a zone.
type Member struct {
	ServerID int64
	IP       string
	Account  string
	Weight   float64
	Imported bool             // the server isn't native to the zone
	ByPass   map[Pass]float64 `json:",omitempty"` // imported weight by backfill pass
}

// offer is capacity a server offers to one zone.
type offer struct {
	ServerID int64
	Account  string
	Amount   float64
}

// cappedFill turns offers into weights for a zone with total weight total:
// each offer is capped at serverLimit x total, then each account's capped
// offers are scaled down proportionally to accountLimit x total, then, if the
// sum is still above total, everything is scaled by total/sum. The result is
// in offer order. A total of zero or less, or no offers, gives zeros.
func cappedFill(offers []offer, total, serverLimit, accountLimit float64) []float64 {
	w := make([]float64, len(offers))
	if total <= 0 || len(offers) == 0 {
		return w
	}
	serverCap := serverLimit * total
	accountCap := accountLimit * total

	perAccount := make(map[string]float64)
	for i, o := range offers {
		w[i] = math.Min(math.Max(o.Amount, 0), serverCap)
		perAccount[o.Account] += w[i]
	}
	var sum float64
	for i, o := range offers {
		if s := perAccount[o.Account]; s > accountCap {
			w[i] *= accountCap / s
		}
		sum += w[i]
	}
	if sum > total {
		scale := total / sum
		for i := range w {
			w[i] *= scale
		}
	}
	return w
}

// maxFeasible returns the largest total up to hi that achieved reports as
// reachable. achieved(F) is the total weight reachable when the zone's total
// is F. It returns hi when achieved(hi) >= hi x (1 - eps); otherwise it
// bisects 60 times between lo, which is assumed feasible, and hi, and
// returns the largest feasible value found.
func maxFeasible(lo, hi float64, achieved func(F float64) float64) float64 {
	feasible := func(f float64) bool { return achieved(f) >= f*(1-eps) }
	if feasible(hi) {
		return hi
	}
	for i := 0; i < 60; i++ {
		mid := (lo + hi) / 2
		if feasible(mid) {
			lo = mid
		} else {
			hi = mid
		}
	}
	return lo
}

// CheckLimits returns an error naming the server or account whose share of
// the members' total exceeds its limit by more than tol.
func CheckLimits(members []Member, serverLimit, accountLimit, tol float64) error {
	var total float64
	perAccount := make(map[string]float64)
	for _, m := range members {
		total += m.Weight
		perAccount[m.Account] += m.Weight
	}
	if total <= 0 {
		return nil
	}
	for _, m := range members {
		if s := m.Weight / total; s > serverLimit+tol {
			return fmt.Errorf("server %d has %.6f of the zone, above the limit %.6f", m.ServerID, s, serverLimit)
		}
	}
	for _, m := range members {
		if s := perAccount[m.Account] / total; s > accountLimit+tol {
			return fmt.Errorf("account %s has %.6f of the zone, above the limit %.6f", m.Account, s, accountLimit)
		}
	}
	return nil
}

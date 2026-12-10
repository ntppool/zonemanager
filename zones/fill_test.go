package zones

import (
	"fmt"
	"math"
	"strings"
	"testing"
)

func near(t *testing.T, what string, got, want, tol float64) {
	t.Helper()
	if math.Abs(got-want) > tol {
		t.Errorf("%s = %v, want %v ± %v", what, got, want, tol)
	}
}

// fillAchieved returns the achieved total of cappedFill at total F.
func fillAchieved(offers []offer, sl, al float64) func(float64) float64 {
	return func(f float64) float64 {
		return sumFloats(cappedFill(offers, f, sl, al))
	}
}

func TestCappedFillKeepsSelfSufficientZone(t *testing.T) {
	offers := []offer{{ServerID: 1, Account: "a1", Amount: 900}}
	for i := 2; i <= 10; i++ {
		offers = append(offers, offer{ServerID: int64(i), Account: fmt.Sprintf("a%d", i), Amount: 10})
	}
	w := cappedFill(offers, 100, 0.15, 0.20)
	near(t, "big", w[0], 100*15.0/105, 1e-6)
	for i := 1; i < len(w); i++ {
		near(t, "small", w[i], 100*10.0/105, 1e-6)
	}
	near(t, "sum", sumFloats(w), 100, 1e-6)
	near(t, "maxFeasible", maxFeasible(0, 100, fillAchieved(offers, 0.15, 0.20)), 100, 1e-9)
}

func TestMaxFeasibleServerCap(t *testing.T) {
	offers := []offer{{ServerID: 1, Account: "a1", Amount: 500}}
	for i := 2; i <= 10; i++ {
		offers = append(offers, offer{ServerID: int64(i), Account: fmt.Sprintf("a%d", i), Amount: 100})
	}
	got := maxFeasible(0, 1400, fillAchieved(offers, 0.15, 0.20))
	near(t, "maxFeasible", got, 900/0.85, 1e-3)
}

func TestMaxFeasibleTooFewAccounts(t *testing.T) {
	accounts := []string{"a1", "a1", "a1", "a2", "a2", "a2", "a3", "a3", "a4", "a4"}
	var offers []offer
	for i, a := range accounts {
		offers = append(offers, offer{ServerID: int64(i + 1), Account: a, Amount: 100})
	}
	got := maxFeasible(0, 1000, fillAchieved(offers, 1.0, 0.20))
	if got >= 1e-6 {
		t.Errorf("maxFeasible = %v, want < 1e-6", got)
	}
}

func TestCappedFillAccountCap(t *testing.T) {
	offers := []offer{
		{ServerID: 1, Account: "a1", Amount: 300},
		{ServerID: 2, Account: "a1", Amount: 150},
	}
	for i := 0; i < 8; i++ {
		offers = append(offers, offer{ServerID: int64(10 + i), Account: string(rune('b' + i)), Amount: 100})
	}
	got := maxFeasible(0, 2000, fillAchieved(offers, 0.15, 0.20))
	near(t, "maxFeasible", got, 1000, 1e-3)

	w := cappedFill(offers, 1000, 0.15, 0.20)
	near(t, "a1 server 1", w[0], 100, 1e-6)
	near(t, "a1 server 2", w[1], 100, 1e-6)
	for i := 2; i < len(w); i++ {
		near(t, "other", w[i], 100, 1e-6)
	}
}

func TestCheckLimits(t *testing.T) {
	var ok []Member
	for i := 0; i < 5; i++ {
		ok = append(ok, Member{ServerID: int64(i + 1), Account: string(rune('a' + i)), Weight: 20})
	}
	if err := CheckLimits(ok, 1.0, 0.20, eps); err != nil {
		t.Errorf("5 accounts at 20%%: %v", err)
	}

	bad := []Member{
		{ServerID: 1, Account: "big", Weight: 20.1},
		{ServerID: 2, Account: "b", Weight: 19.975},
		{ServerID: 3, Account: "c", Weight: 19.975},
		{ServerID: 4, Account: "d", Weight: 19.975},
		{ServerID: 5, Account: "e", Weight: 19.975},
	}
	err := CheckLimits(bad, 1.0, 0.20, eps)
	if err == nil || !strings.Contains(err.Error(), "big") {
		t.Errorf("account at 20.1%%: err = %v, want one naming account big", err)
	}

	// A server over the server limit, naming the server.
	srv := []Member{
		{ServerID: 42, Account: "x", Weight: 30},
		{ServerID: 2, Account: "y", Weight: 35},
		{ServerID: 3, Account: "z", Weight: 35},
	}
	err = CheckLimits(srv, 0.30, 1.0, eps)
	if err == nil || !strings.Contains(err.Error(), "server 2") {
		t.Errorf("server over limit: err = %v, want one naming server 2", err)
	}

	// An account made of two servers, each within the server limit.
	two := []Member{
		{ServerID: 1, Account: "a", Weight: 15},
		{ServerID: 2, Account: "a", Weight: 15},
		{ServerID: 3, Account: "b", Weight: 70},
	}
	if err := CheckLimits(two, 0.15, 0.20, eps); err == nil {
		t.Errorf("expected an error for account a (30%%) and server 3 (70%%)")
	}

	if err := CheckLimits(nil, 0.15, 0.20, eps); err != nil {
		t.Errorf("no members: %v", err)
	}
}

func TestLimitsDisabled(t *testing.T) {
	offers := []offer{
		{ServerID: 1, Account: "a", Amount: 60},
		{ServerID: 2, Account: "a", Amount: 50},
	}
	w := cappedFill(offers, 100, 1.0, 1.0)
	near(t, "w0", w[0], 60*100.0/110, 1e-9)
	near(t, "w1", w[1], 50*100.0/110, 1e-9)

	// Offers below the total are not scaled up.
	w = cappedFill([]offer{{ServerID: 1, Account: "a", Amount: 30}, {ServerID: 2, Account: "a", Amount: 20}}, 100, 1.0, 1.0)
	near(t, "w0", w[0], 30, 1e-9)
	near(t, "w1", w[1], 20, 1e-9)

	// No offers, or no total: zeros.
	if w := cappedFill(offers, 0, 1.0, 1.0); sumFloats(w) != 0 || len(w) != 2 {
		t.Errorf("total 0: %v", w)
	}
	if w := cappedFill(nil, 100, 1.0, 1.0); len(w) != 0 {
		t.Errorf("no offers: %v", w)
	}
}

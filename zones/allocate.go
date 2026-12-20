package zones

import (
	"cmp"
	"fmt"
	"maps"
	"math"
	"slices"
	"time"
)

// ZoneResult is the allocation for one country zone.
type ZoneResult struct {
	Name, Continent  string
	Demand, Target   float64
	MinServers       int
	Native, Imported float64       // weight sums
	ImportedFrom     []ImportShare // sorted by source continent, then pass
	Members          []Member      // sorted by ServerID, weight > 0 only, one entry per server
	Satisfied        bool          // Native+Imported >= Coverage×Target(1−eps) and len(Members) >= MinServers
}

// Total is the zone's weight, native and imported.
func (z ZoneResult) Total() float64 { return z.Native + z.Imported }

// Supply is what the servers in one country give outside their own zone.
type Supply struct {
	Lent float64 // weight in other countries' zones
	Idle float64 // spare left after backfill
}

// Result is the allocation for one IP version.
type Result struct {
	IPVersion    IPVersion
	Slot         int64
	Capacity     float64 // C
	Servers      int     // N
	Residual     float64 // spare left after backfill
	Countries    []ZoneResult
	AllCountries []Country           // includes countries without demand, sorted by name
	Continents   map[string][]Member // members of each continent zone, full netspeed
	Global       []Member            // members of "@", full netspeed

	// Supply is keyed by country name, for every country with servers;
	// servers in no country are under "". A server in several countries
	// is split between them as its native offers are, or equally when
	// none of them has demand. Idle adds up to Residual.
	Supply map[string]Supply
}

// Zone returns the country zone called name.
func (r Result) Zone(name string) (ZoneResult, bool) {
	i := slices.IndexFunc(r.Countries, func(z ZoneResult) bool { return z.Name == name })
	if i < 0 {
		return ZoneResult{}, false
	}
	return r.Countries[i], true
}

// sliceSkip is the fraction of a slice (or of the remaining need, if
// smaller) below which a contribution is skipped.
const sliceSkip = 0.1

// maxDemandSum is how far the demand shares may add up above 1.
const maxDemandSum = 1e-4

// splitOffers returns what a server offers to each of its countries:
// its netspeed in proportion to the countries' demand. It is empty when
// all the server's countries have zero demand.
func splitOffers(s Server, demand map[string]float64) map[string]float64 {
	var total float64
	for _, c := range s.Countries {
		total += demand[c]
	}
	out := make(map[string]float64)
	if total <= 0 {
		return out
	}
	for _, c := range s.Countries {
		if d := demand[c]; d > 0 {
			out[c] = float64(s.Netspeed) * d / total
		}
	}
	return out
}

// shortZone is a zone that needs more weight, for ordering the backfill.
type shortZone struct {
	Name                  string
	Total, Target, Demand float64
}

// sortShort orders zones for the backfill: lowest total/target first, then
// larger demand, then name.
func sortShort(zs []shortZone) {
	slices.SortStableFunc(zs, func(a, b shortZone) int {
		return cmp.Or(
			cmp.Compare(a.Total/a.Target, b.Total/b.Target),
			cmp.Compare(b.Demand, a.Demand),
			cmp.Compare(a.Name, b.Name),
		)
	})
}

type nativeOffer struct {
	idx int
	n   float64
}

// zoneState is the allocation state of one demanded country zone.
type zoneState struct {
	name, continent string
	demand, target  float64
	min             int
	m               float64 // slice: target / min
	tol             float64 // eps × target: less weight than this is none

	natives   []nativeOffer // server order
	nativeSet map[int]bool

	w       map[int]float64    // server index to weight
	placed  [2]map[int]float64 // imported weight by scope kind and server index
	acct    map[int]float64    // account index to weight
	total   float64
	members int

	order     []int // overflow candidates, in rank order
	orderDone bool

	// Per scope kind (continent, global): the zone can't use more spare,
	// or can't find new servers.
	sat, countDone scopeFlags
}

// scopeFlags is a flag per scope kind.
type scopeFlags [2]bool

// mark sets the flag for kind. The global scope includes every continent,
// so marking it marks the continent kind too.
func (f *scopeFlags) mark(kind int) {
	f[kind] = true
	if kind == kindGlobal {
		f[kindContinent] = true
	}
}

func (z *zoneState) clone() *zoneState {
	c := *z
	c.w = make(map[int]float64, len(z.w)+8)
	for k, v := range z.w {
		c.w[k] = v
	}
	c.acct = make(map[int]float64, len(z.acct)+8)
	for k, v := range z.acct {
		c.acct[k] = v
	}
	return &c
}

const (
	kindContinent = 0
	kindGlobal    = 1
)

type scope struct {
	kind  int
	zones []*zoneState
	pool  []bool // by server index; nil means everyone
}

type allocator struct {
	cfg     Config
	v       IPVersion
	slot    int64
	servers []Server // sorted by ID
	acctIdx []int    // account index per server
	spare   []float64
	spare0  []float64
	tinyAt  []float64 // spare at or below this counts as none
	idxByID map[int64]int
	C       float64
	zones   []*zoneState // by name
}

// Validate checks the settings. Allocate calls it; callers can call it
// earlier to fail before reading any input.
func (c Config) Validate() error {
	inRange := func(x float64) bool { return x > 0 && x <= 1.5 }
	switch {
	case !inRange(c.Coverage):
		return fmt.Errorf("coverage %v outside (0, 1.5]", c.Coverage)
	case !inRange(c.Keep):
		return fmt.Errorf("keep %v outside (0, 1.5]", c.Keep)
	case c.Coverage > c.Keep:
		return fmt.Errorf("coverage %v above keep %v", c.Coverage, c.Keep)
	case !(c.ServerLimit > 0 && c.ServerLimit <= 1):
		return fmt.Errorf("server limit %v outside (0, 1]", c.ServerLimit)
	case !(c.AccountLimit > 0 && c.AccountLimit <= 1):
		return fmt.Errorf("account limit %v outside (0, 1]", c.AccountLimit)
	case c.MinServersFloor < 1:
		return fmt.Errorf("min servers floor %d below 1", c.MinServersFloor)
	case !(c.MinServersFactor >= 0):
		return fmt.Errorf("min servers factor %v below 0", c.MinServersFactor)
	case c.SlotLength < time.Minute:
		return fmt.Errorf("slot length %v below 1 minute", c.SlotLength)
	case c.SlotLength%time.Second != 0:
		return fmt.Errorf("slot length %v not in whole seconds", c.SlotLength)
	}
	return nil
}

// Allocate decides which servers go into which zones for one IP version and
// one time slot. It is a pure function of its arguments.
func Allocate(in Input, cfg Config, slot int64) (Result, error) {
	if err := cfg.Validate(); err != nil {
		return Result{}, fmt.Errorf("invalid config: %w", err)
	}

	countryByName := make(map[string]Country, len(in.Countries))
	demand := make(map[string]float64, len(in.Countries))
	var demandSum float64
	for _, c := range in.Countries {
		if _, dup := countryByName[c.Name]; dup {
			return Result{}, fmt.Errorf("duplicate country %q", c.Name)
		}
		if math.IsNaN(c.Demand) || c.Demand < 0 {
			return Result{}, fmt.Errorf("country %q has invalid demand %v", c.Name, c.Demand)
		}
		countryByName[c.Name] = c
		demand[c.Name] = c.Demand
		demandSum += c.Demand
	}
	if demandSum > 1+maxDemandSum {
		return Result{}, fmt.Errorf("demand adds up to %v, above 1", demandSum)
	}
	continentKnown := make(map[string]bool, len(in.Continents))
	for _, c := range in.Continents {
		continentKnown[c] = true
	}

	servers := slices.Clone(in.Servers)
	slices.SortFunc(servers, func(a, b Server) int { return cmp.Compare(a.ID, b.ID) })
	a := &allocator{
		cfg:     cfg,
		v:       in.IPVersion,
		slot:    slot,
		servers: servers,
		idxByID: make(map[int64]int, len(servers)),
	}
	acctIdx := make(map[string]int)
	for i, s := range servers {
		if _, dup := a.idxByID[s.ID]; dup {
			return Result{}, fmt.Errorf("duplicate server ID %d", s.ID)
		}
		a.idxByID[s.ID] = i
		if s.Netspeed <= 0 {
			return Result{}, fmt.Errorf("server %d has netspeed %d", s.ID, s.Netspeed)
		}
		for _, c := range s.Countries {
			if _, ok := countryByName[c]; !ok {
				return Result{}, fmt.Errorf("server %d is in country %q, which has no zone in the input", s.ID, c)
			}
		}
		for _, c := range s.Continents {
			if !continentKnown[c] {
				return Result{}, fmt.Errorf("server %d is in continent %q, which has no zone in the input", s.ID, c)
			}
		}
		ai, ok := acctIdx[s.Account]
		if !ok {
			ai = len(acctIdx)
			acctIdx[s.Account] = ai
		}
		a.acctIdx = append(a.acctIdx, ai)
		a.C += float64(s.Netspeed)
	}
	n := len(servers)

	// Targets and minimum server counts.
	byName := make(map[string]*zoneState)
	for _, c := range in.Countries {
		if c.Demand <= 0 {
			continue
		}
		minS := int(math.Ceil(cfg.MinServersFactor*float64(n)*c.Demand - 1e-9))
		minS = max(minS, cfg.MinServersFloor)
		z := &zoneState{
			name:      c.Name,
			continent: c.Continent,
			demand:    c.Demand,
			target:    c.Demand * a.C,
			min:       minS,
			tol:       eps * c.Demand * a.C,
			nativeSet: make(map[int]bool),
			w:         make(map[int]float64),
			acct:      make(map[int]float64),
		}
		z.m = z.target / float64(minS)
		byName[c.Name] = z
		a.zones = append(a.zones, z)
	}
	slices.SortFunc(a.zones, func(x, y *zoneState) int { return cmp.Compare(x.name, y.name) })

	// Native offers, in server order.
	for i, s := range servers {
		for c, amt := range splitOffers(s, demand) {
			z := byName[c]
			z.natives = append(z.natives, nativeOffer{idx: i, n: amt})
			z.nativeSet[i] = true
		}
	}

	// Phase 1: native fill, each zone on its own.
	a.spare = make([]float64, n)
	for i, s := range servers {
		a.spare[i] = float64(s.Netspeed)
	}
	for _, z := range a.zones {
		offers := make([]offer, len(z.natives))
		for k, nv := range z.natives {
			offers[k] = offer{ServerID: servers[nv.idx].ID, Account: servers[nv.idx].Account, Amount: nv.n}
		}
		achieved := func(f float64) float64 {
			return sumFloats(cappedFill(offers, f, cfg.ServerLimit, cfg.AccountLimit))
		}
		f1 := maxFeasible(0, cfg.Keep*z.target, achieved)
		for k, w := range cappedFill(offers, f1, cfg.ServerLimit, cfg.AccountLimit) {
			if w <= 0 {
				continue
			}
			i := z.natives[k].idx
			z.w[i] = w
			z.acct[a.acctIdx[i]] += w
			z.total += w
			z.members++
			a.spare[i] -= w
		}
	}
	a.spare0 = slices.Clone(a.spare)
	a.tinyAt = make([]float64, n)
	for i, s := range servers {
		a.tinyAt[i] = eps * float64(s.Netspeed)
	}

	// Phase 2: backfill.
	if err := a.backfill(countryByName); err != nil {
		return Result{}, err
	}

	// Results.
	res := Result{
		IPVersion:    in.IPVersion,
		Slot:         slot,
		Capacity:     a.C,
		Servers:      n,
		AllCountries: slices.Clone(in.Countries),
		Continents:   make(map[string][]Member, len(in.Continents)),
	}
	slices.SortFunc(res.AllCountries, func(a, b Country) int { return cmp.Compare(a.Name, b.Name) })
	res.Residual = sumFloats(a.spare)
	res.Supply = a.supply(demand)
	type importSource struct {
		continent string
		pass      Pass
	}
	sources := make([][]string, len(servers))
	for _, z := range a.zones {
		imports := make(map[importSource]float64)
		zr := ZoneResult{
			Name:       z.name,
			Continent:  z.continent,
			Demand:     z.demand,
			Target:     z.target,
			MinServers: z.min,
		}
		for i := range servers {
			w := z.w[i]
			if w <= 0 {
				continue
			}
			m := Member{
				ServerID: servers[i].ID,
				IP:       servers[i].IP,
				Account:  servers[i].Account,
				Weight:   w,
				Imported: !z.nativeSet[i],
			}
			if m.Imported {
				zr.Imported += w
				m.ByPass = make(map[Pass]float64, 2)
				if weight := z.placed[kindContinent][i]; weight > 0 {
					m.ByPass[PassContinent] = weight
					imports[importSource{z.continent, PassContinent}] += weight
				}
				if weight := z.placed[kindGlobal][i]; weight > 0 {
					m.ByPass[PassGlobal] = weight
					if sources[i] == nil {
						sources[i] = sourceContinents(servers[i], countryByName)
					}
					share := weight / float64(len(sources[i]))
					for _, source := range sources[i] {
						imports[importSource{source, PassGlobal}] += share
					}
				}
			} else {
				zr.Native += w
			}
			zr.Members = append(zr.Members, m)
		}
		for source, weight := range imports {
			if weight > 0 {
				zr.ImportedFrom = append(zr.ImportedFrom, ImportShare{source.continent, source.pass, weight})
			}
		}
		slices.SortFunc(zr.ImportedFrom, func(a, b ImportShare) int {
			return cmp.Or(cmp.Compare(a.Continent, b.Continent), cmp.Compare(a.Pass, b.Pass))
		})
		if err := CheckLimits(zr.Members, cfg.ServerLimit, cfg.AccountLimit, eps); err != nil {
			return Result{}, fmt.Errorf("zone %s breaks a limit (bug): %w", z.name, err)
		}
		zr.Satisfied = zr.Total() >= cfg.Coverage*zr.Target*(1-eps) && len(zr.Members) >= zr.MinServers
		res.Countries = append(res.Countries, zr)
	}
	for _, c := range in.Continents {
		res.Continents[c] = nil
	}
	for _, s := range servers {
		m := Member{ServerID: s.ID, IP: s.IP, Account: s.Account, Weight: float64(s.Netspeed)}
		for _, c := range s.Continents {
			res.Continents[c] = append(res.Continents[c], m)
		}
		if s.InGlobal {
			res.Global = append(res.Global, m)
		}
	}
	return res, nil
}

func sourceContinents(s Server, countries map[string]Country) []string {
	if len(s.Countries) == 0 {
		return []string{NoContinent}
	}
	continents := make([]string, 0, len(s.Countries))
	for _, c := range s.Countries {
		continents = append(continents, countries[c].Continent)
	}
	slices.Sort(continents)
	return slices.Compact(continents)
}

// supply splits each server's lent weight and idle spare between its
// countries: in proportion to its native offers, or equally when none of
// its countries has demand. Servers in no country count under "". Every
// country with a server has an entry, zero if it gets no share.
func (a *allocator) supply(demand map[string]float64) map[string]Supply {
	lent := make([]float64, len(a.servers))
	for _, z := range a.zones {
		for i, w := range z.w {
			if !z.nativeSet[i] {
				lent[i] += w
			}
		}
	}
	out := make(map[string]Supply)
	add := func(country string, share float64, i int) {
		s := out[country]
		s.Lent += share * lent[i]
		s.Idle += share * a.spare[i]
		out[country] = s
	}
	for i, s := range a.servers {
		// Every country with a server gets an entry, even one that
		// gets no share of it.
		for _, c := range s.Countries {
			if _, ok := out[c]; !ok {
				out[c] = Supply{}
			}
		}
		offers := splitOffers(s, demand)
		switch {
		case len(offers) > 0:
			for c, amt := range offers {
				add(c, amt/float64(s.Netspeed), i)
			}
		case len(s.Countries) > 0:
			for _, c := range s.Countries {
				add(c, 1/float64(len(s.Countries)), i)
			}
		default:
			add("", 1, i)
		}
	}
	return out
}

func sumFloats(ws []float64) float64 {
	var s float64
	for _, w := range ws {
		s += w
	}
	return s
}

func (a *allocator) hasSpare(i int) bool { return a.spare[i] > a.tinyAt[i] }

// orderFor returns the zone's overflow candidates in rank order, computed
// once: servers with spare capacity before the backfill, except the zone's
// natives, ranked with their spare as the rendezvous weight.
func (a *allocator) orderFor(z *zoneState) []int {
	if z.orderDone {
		return z.order
	}
	var cands []candidate
	for i, s := range a.servers {
		if a.spare0[i] <= a.tinyAt[i] || z.nativeSet[i] {
			continue
		}
		cands = append(cands, candidate{ServerID: s.ID, Weight: a.spare0[i]})
	}
	for _, c := range rank(z.name, a.v, a.slot, cands) {
		z.order = append(z.order, a.idxByID[c.ServerID])
	}
	z.orderDone = true
	return z.order
}

func (a *allocator) backfill(countries map[string]Country) error {
	// Scopes: each continent by name, then global.
	seen := make(map[string]bool)
	for _, z := range a.zones {
		seen[z.continent] = true
	}
	names := slices.Sorted(maps.Keys(seen))
	var scopes []*scope
	for _, cn := range names {
		sc := &scope{kind: kindContinent, pool: make([]bool, len(a.servers))}
		for _, z := range a.zones {
			if z.continent == cn {
				sc.zones = append(sc.zones, z)
			}
		}
		for i, s := range a.servers {
			for _, c := range s.Countries {
				if countries[c].Continent == cn {
					sc.pool[i] = true
					break
				}
			}
		}
		scopes = append(scopes, sc)
	}
	scopes = append(scopes, &scope{kind: kindGlobal, zones: a.zones})

	maxRounds := 2*len(countries) + 5
	for round := 0; ; round++ {
		if round > maxRounds {
			return fmt.Errorf("backfill didn't finish in %d rounds (bug)", maxRounds)
		}
		progress := false
		for _, sc := range scopes {
			if a.backfillScope(sc) {
				progress = true
			}
		}
		if !progress {
			return nil
		}
	}
}

// inPool reports whether server i is in the scope's pool.
func (sc *scope) inPool(i int) bool { return sc.pool == nil || sc.pool[i] }

// backfillScope runs one backfill pass over the zones of one scope and
// reports whether any zone gained more than its tolerance.
func (a *allocator) backfillScope(sc *scope) bool {
	cfg := a.cfg
	type need struct {
		z                  *zoneState
		capNeed, countNeed float64
		budget             float64
	}
	needs := make(map[string]*need)
	var short []shortZone
	var sumNeed float64
	for _, z := range sc.zones {
		if z.sat[sc.kind] {
			continue
		}
		nd := &need{z: z}
		nd.capNeed = math.Max(0, cfg.Coverage*z.target-z.total)
		if !z.countDone[sc.kind] {
			nd.countNeed = math.Max(0, float64(z.min-z.members)) * z.m
		}
		if t := nd.capNeed + nd.countNeed; t > z.tol {
			needs[z.name] = nd
			sumNeed += t
			short = append(short, shortZone{Name: z.name, Total: z.total, Target: z.target, Demand: z.demand})
		}
	}
	if len(short) == 0 {
		return false
	}
	var S float64
	for i := range a.servers {
		if sc.inPool(i) {
			S += a.spare[i]
		}
	}
	for _, nd := range needs {
		t := nd.capNeed + nd.countNeed
		if sumNeed <= S {
			nd.budget = t
		} else {
			nd.budget = S * t / sumNeed
		}
	}
	sortShort(short)

	progress := false
	for _, sz := range short {
		nd := needs[sz.Name]
		z := nd.z
		a.compactOrder(z)
		hi := z.total + nd.budget
		f2 := maxFeasible(z.total, hi, func(f float64) float64 {
			z2, _, _ := a.fillTo(z, f, sc)
			return z2.total
		})
		z2, used, newServer := a.fillTo(z, f2, sc)
		if z2.total-z.total > z.tol {
			progress = true
		}
		z.w, z.acct, z.total, z.members = z2.w, z2.acct, z2.total, z2.members
		for i, u := range used {
			a.spare[i] -= u
			if !z.nativeSet[i] && u > 0 {
				// Only the accepted fill contributes to the breakdown.
				if z.placed[sc.kind] == nil {
					z.placed[sc.kind] = make(map[int]float64)
				}
				z.placed[sc.kind][i] += u
			}
		}
		if f2 < hi-z.tol {
			z.sat.mark(sc.kind)
		}
		if nd.countNeed > 0 && !newServer {
			z.countDone.mark(sc.kind)
		}
	}
	return progress
}

// compactOrder drops candidates that have run out of spare capacity, which
// never comes back.
func (a *allocator) compactOrder(z *zoneState) {
	order := a.orderFor(z)
	out := order[:0]
	for _, i := range order {
		if a.hasSpare(i) {
			out = append(out, i)
		}
	}
	z.order = out
}

// fillTo works on a copy of zone z and raises its total to F (or as far as
// it can get) within the limits measured against F. It returns the new
// state, the spare capacity it used per server, and whether it brought in a
// server that wasn't a member of z before.
func (a *allocator) fillTo(z0 *zoneState, F float64, sc *scope) (*zoneState, map[int]float64, bool) {
	cfg := a.cfg
	z := z0.clone()
	used := make(map[int]float64)
	newServer := false

	serverCap := cfg.ServerLimit * F
	acctCap := cfg.AccountLimit * F
	spareOf := func(i int) float64 { return a.spare[i] - used[i] }
	room := func(i int) float64 {
		return math.Min(spareOf(i), math.Min(serverCap-z.w[i], acctCap-z.acct[a.acctIdx[i]]))
	}
	give := func(i int, amt float64) {
		if z.w[i] <= 0 {
			z.members++
			if z0.w[i] <= 0 {
				newServer = true
			}
		}
		z.w[i] += amt
		z.acct[a.acctIdx[i]] += amt
		z.total += amt
		used[i] += amt
	}

	// step gives overflow candidate i one slice towards goal, or less when
	// that is all the goal or the server has left; a contribution below
	// sliceSkip of that is skipped. It reports whether it gave anything.
	step := func(i int, goal float64) bool {
		if !sc.inPool(i) || spareOf(i) <= a.tinyAt[i] {
			return false
		}
		left := goal - z.total
		r := room(i)
		if r <= 0 {
			return false
		}
		amt := math.Min(r, math.Min(z.m, left))
		if amt < sliceSkip*math.Min(z.m, left) {
			return false
		}
		give(i, amt)
		return true
	}

	// Capacity part, up to coverage x target, or F if that's smaller.
	capGoal := math.Min(cfg.Coverage*z.target, F)
	reached := func(goal float64) bool { return z.total >= goal*(1-eps) }
	if !reached(capGoal) {
		for _, nv := range z.natives {
			if reached(capGoal) {
				break
			}
			r := math.Min(nv.n-z.w[nv.idx], room(nv.idx))
			amt := math.Min(r, capGoal-z.total)
			if amt > 0 {
				give(nv.idx, amt)
			}
		}
		for !reached(capGoal) {
			progress := false
			for _, i := range z.order {
				if reached(capGoal) {
					break
				}
				if step(i, capGoal) {
					progress = true
				}
			}
			if !progress {
				break
			}
		}
	}

	// Count part, up to F: servers new to the zone, one contribution each.
	if z.members < z.min && !reached(F) {
		for _, i := range z.order {
			if z.members >= z.min || reached(F) {
				break
			}
			if z.w[i] <= 0 {
				step(i, F)
			}
		}
	}
	return z, used, newServer
}

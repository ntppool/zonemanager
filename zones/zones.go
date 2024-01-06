package zones

type ZoneBuilder struct {
	Basename string
	Filtered bool
	Legacy   bool
}

func NewZone(basename string, filtered, legacy bool) *ZoneBuilder {
	return &ZoneBuilder{
		Basename: basename,
		Filtered: filtered,
		Legacy:   legacy,
	}
}

func (zb *ZoneBuilder) Build() error {

	// fetch country zones from database
	// fetch usage data from clickhouse (data-api?)

}

func GetZones() {

	// for variations:
	// - all servers
	// - "filtered"
	// - legacy: split in numbered zones
	//   - "" - all, 0-3: 25% of servers in all

	// fetch all servers
	// calculate overall global available netspeed
	// calculate available netspeed per zone

	// calculate necessary netspeed and number of servers per zone
	//  - min servers: 20, scaled be at least 30% of available servers
	//    compared to demand / overall available servers

	// fill zones
	// - split country capacity for each server relatively to demand in that zone
	// - no server should be more than 15% of country capacity
	//   - no account should be more than 20% of country capacity
	//   - no asn more than 40% of country capacity

	// - mark zones with "enough" capacity as done
	// - mark remaining "available" netspeed on each server

	// backfill zones without enough capacity
	// - process by "most underserved" first
	//   - for each server with extra capacity
	//   - fill nearby countries proportionally
	//   - minimum fill per server to not make the zones too large?
	//   - minimum based on how many servers are needed?

}

// for vendor zones:
//  - alias to appropriate country zones

package sqlitestore

import "net/url"

// driverQuery adds the options every Career Hub connection needs with the
// ncruces driver. _timefmt=sqlite keeps text that looks like a timestamp as
// text when scanned into an untyped value; the driver's default returns a
// time.Time, which the strict value checks reject.
func driverQuery(q url.Values) url.Values {
	q.Set("_timefmt", "sqlite")
	return q
}

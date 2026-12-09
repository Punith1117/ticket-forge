package venue

import "errors"

var (
	ErrVenueNotFound             = errors.New("venue: venue not found")
	ErrInvalidVenueID            = errors.New("venue: invalid venue id")
	ErrInvalidAvailabilityWindow = errors.New("venue: invalid availability window")
)

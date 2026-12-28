package id

import "github.com/google/uuid"

// New returns a time-ordered UUIDv7 string for B-tree friendly PostgreSQL PKs.
func New() uuid.UUID {
	u, err := uuid.NewV7()
	if err != nil {
		return uuid.New()
	}
	return u
}

func Parse(raw string) (uuid.UUID, error) {
	return uuid.Parse(raw)
}

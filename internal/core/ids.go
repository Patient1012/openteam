// Package core contains the shared domain vocabulary of OpenTeam. It performs
// no I/O and starts no goroutines; adapters and services build on these types.
package core

import (
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

var idCounter atomic.Uint64

// ID is an opaque identifier for a domain object.
type ID string

// NewID returns an ID with a short kind prefix. The counter is seeded from the
// current time so IDs remain unique across restarts without a random source.
func NewID(kind string) ID {
	if idCounter.Load() == 0 {
		idCounter.Store(uint64(time.Now().UnixNano()))
	}
	n := idCounter.Add(1)
	if kind == "" {
		kind = "id"
	}
	return ID(kind + "_" + strconv.FormatUint(n, 36))
}

// String implements fmt.Stringer.
func (id ID) String() string {
	return string(id)
}

// Empty reports whether the ID has no value.
func (id ID) Empty() bool {
	return len(strings.TrimSpace(string(id))) == 0
}

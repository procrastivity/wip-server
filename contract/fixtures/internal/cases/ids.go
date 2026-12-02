package cases

import (
	"crypto/rand"
	"time"

	"github.com/google/uuid"
)

// This file provides the identifier helpers cases need when building
// fixtures and pairing origins. ULIDs match the store/contract alphabet
// ^[0-7][0-9A-HJKMNP-TV-Z]{25}$ (Crockford base32, 48-bit ms timestamp +
// 80-bit randomness).

const ulidAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// NewULID returns a fresh ULID per D44/D51 (time-ordered, monotonic-ish).
func NewULID() string {
	var rnd [10]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		// crypto/rand failure is effectively impossible; fall back to a
		// timestamp-derived value rather than panic mid-case.
		for i := range rnd {
			rnd[i] = byte(time.Now().UnixNano() >> (i % 8))
		}
	}
	ms := uint64(time.Now().UnixMilli())

	var out [26]byte
	idx := 0
	var acc uint8
	var nbits uint
	writeBit := func(bit uint8) {
		acc = (acc << 1) | (bit & 1)
		nbits++
		if nbits == 5 {
			out[idx] = ulidAlphabet[acc]
			idx++
			acc = 0
			nbits = 0
		}
	}
	for i := 47; i >= 0; i-- {
		writeBit(uint8((ms >> uint(i)) & 1))
	}
	for _, b := range rnd {
		for i := 7; i >= 0; i-- {
			writeBit((b >> uint(i)) & 1)
		}
	}
	if nbits > 0 {
		out[idx] = ulidAlphabet[acc<<(5-nbits)]
	}
	return string(out[:])
}

// NewInstallationID returns a UUID for pairing an origin
// (installation_id is uuid-validated server-side, profile §11.6).
func NewInstallationID() string { return uuid.NewString() }

// NewUUID returns a random UUID (creation_key, request ids, ...).
func NewUUID() string { return uuid.NewString() }

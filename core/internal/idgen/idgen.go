// Package idgen provides tkeapi-aligned entity identifier generators.
package idgen

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"sync"
	"time"

	"gorm.io/gorm"
)

const crockfordBase32 = "0123456789abcdefghjkmnpqrstvwxyz"

var (
	ulidMu   sync.Mutex
	lastMS   int64
	lastRand [10]byte
)

// NewULID generates a 26-character lowercase Crockford Base32 ULID
// with same-millisecond monotonic ordering.
func NewULID() string {
	return NewULIDAt(time.Now())
}

// NewULIDAt generates a ULID anchored at the provided timestamp.
func NewULIDAt(t time.Time) string {
	ms := t.UnixMilli()
	if ms < 0 {
		ms = 0
	}

	ulidMu.Lock()
	var rnd [10]byte
	if ms <= lastMS {
		ms = lastMS
		rnd = lastRand
		carry := true
		for i := len(rnd) - 1; i >= 0 && carry; i-- {
			rnd[i]++
			carry = rnd[i] == 0
		}
		if carry {
			ms++
			if _, err := rand.Read(rnd[:]); err != nil {
				fallbackRand(&rnd)
			}
		}
		lastMS = ms
		lastRand = rnd
	} else {
		if _, err := rand.Read(rnd[:]); err != nil {
			fallbackRand(&rnd)
		}
		lastMS = ms
		lastRand = rnd
	}
	ulidMu.Unlock()

	var raw [16]byte
	raw[0] = byte(ms >> 40)
	raw[1] = byte(ms >> 32)
	raw[2] = byte(ms >> 24)
	raw[3] = byte(ms >> 16)
	raw[4] = byte(ms >> 8)
	raw[5] = byte(ms)
	copy(raw[6:], rnd[:])

	return encodeBase32(raw)
}

func fallbackRand(dst *[10]byte) {
	ns := time.Now().UnixNano()
	for i := range dst {
		dst[i] = byte(ns >> ((i % 8) * 8))
	}
}

func encodeBase32(b [16]byte) string {
	var out [26]byte
	// Timestamp (48 bits -> 10 chars)
	out[0] = crockfordBase32[(b[0]&224)>>5]
	out[1] = crockfordBase32[b[0]&31]
	out[2] = crockfordBase32[(b[1]&248)>>3]
	out[3] = crockfordBase32[((b[1]&7)<<2)|((b[2]&192)>>6)]
	out[4] = crockfordBase32[(b[2]&62)>>1]
	out[5] = crockfordBase32[((b[2]&1)<<4)|((b[3]&240)>>4)]
	out[6] = crockfordBase32[((b[3]&15)<<1)|((b[4]&128)>>7)]
	out[7] = crockfordBase32[(b[4]&124)>>2]
	out[8] = crockfordBase32[((b[4]&3)<<3)|((b[5]&224)>>5)]
	out[9] = crockfordBase32[b[5]&31]

	// Randomness (80 bits -> 16 chars)
	out[10] = crockfordBase32[(b[6]&248)>>3]
	out[11] = crockfordBase32[((b[6]&7)<<2)|((b[7]&192)>>6)]
	out[12] = crockfordBase32[(b[7]&62)>>1]
	out[13] = crockfordBase32[((b[7]&1)<<4)|((b[8]&240)>>4)]
	out[14] = crockfordBase32[((b[8]&15)<<1)|((b[9]&128)>>7)]
	out[15] = crockfordBase32[(b[9]&124)>>2]
	out[16] = crockfordBase32[((b[9]&3)<<3)|((b[10]&224)>>5)]
	out[17] = crockfordBase32[b[10]&31]
	out[18] = crockfordBase32[(b[11]&248)>>3]
	out[19] = crockfordBase32[((b[11]&7)<<2)|((b[12]&192)>>6)]
	out[20] = crockfordBase32[(b[12]&62)>>1]
	out[21] = crockfordBase32[((b[12]&1)<<4)|((b[13]&240)>>4)]
	out[22] = crockfordBase32[((b[13]&15)<<1)|((b[14]&128)>>7)]
	out[23] = crockfordBase32[(b[14]&124)>>2]
	out[24] = crockfordBase32[((b[14]&3)<<3)|((b[15]&224)>>5)]
	out[25] = crockfordBase32[b[15]&31]
	return string(out[:])
}

// NewLogID returns a time-sortable chat/sync request log ID ("log_" + 26-char lowercase ULID).
func NewLogID() string {
	return "log_" + NewULID()
}

// NewTaskLogID returns a time-sortable async task / multimedia request log ID ("tsk_" + 26-char lowercase ULID).
func NewTaskLogID() string {
	return "tsk_" + NewULID()
}

// NewSystemOrderNo returns a system wallet / topup order number ("T{YYYYMMDDHHMMSS}R{8hex}").
func NewSystemOrderNo(now time.Time) string {
	if now.IsZero() {
		now = time.Now()
	}
	return fmt.Sprintf("T%sR%s", now.UTC().Format("20060102150405"), randHex8())
}

// NewGiftOrderNo returns a gift / promotional wallet order number ("G{YYYYMMDDHHMMSS}R{8hex}").
func NewGiftOrderNo(now time.Time) string {
	if now.IsZero() {
		now = time.Now()
	}
	return fmt.Sprintf("G%sR%s", now.UTC().Format("20060102150405"), randHex8())
}

func randHex8() string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%08x", time.Now().UnixNano()&0xffffffff)
	}
	return hex.EncodeToString(b[:])
}

func randRange(minVal, maxInclusive int64) (int64, error) {
	span := maxInclusive - minVal + 1
	if span <= 0 {
		return 0, errors.New("invalid random range")
	}
	n, err := rand.Int(rand.Reader, big.NewInt(span))
	if err != nil {
		return 0, fmt.Errorf("read crypto/rand: %w", err)
	}
	return minVal + n.Int64(), nil
}

func allocateUnique(tx *gorm.DB, table, col string, attempts int, gen func() (string, error)) (string, error) {
	if tx == nil {
		return "", errors.New("database handle is required")
	}
	for range attempts {
		candidate, err := gen()
		if err != nil {
			return "", err
		}
		var cnt int64
		if err := tx.Table(table).Where(col+" = ?", candidate).Count(&cnt).Error; err != nil {
			return "", fmt.Errorf("check unique %s.%s: %w", table, col, err)
		}
		if cnt == 0 {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("failed to allocate unique %s.%s after %d attempts", table, col, attempts)
}

// AllocateUserUID allocates a unique 10-digit UID ("100" + 7 random digits, escalating prefix on saturation).
func AllocateUserUID(tx *gorm.DB) (string, error) {
	if tx == nil {
		return "", errors.New("database handle is required")
	}
	for prefix := 100; prefix <= 999; prefix++ {
		for range 64 {
			suffix, err := randRange(0, 9_999_999)
			if err != nil {
				return "", err
			}
			candidate := fmt.Sprintf("%d%07d", prefix, suffix)
			var cnt int64
			if err := tx.Table("users").Where("uid = ?", candidate).Count(&cnt).Error; err != nil {
				return "", fmt.Errorf("check unique users.uid: %w", err)
			}
			if cnt == 0 {
				return candidate, nil
			}
		}
	}
	return "", errors.New("failed to allocate unique users.uid")
}

// AllocateChannelAID allocates a unique 4-digit channel group AID ("1000"-"9999").
func AllocateChannelAID(tx *gorm.DB) (string, error) {
	return allocateUnique(tx, "channels", "group_aid", 64, func() (string, error) {
		n, err := randRange(1000, 9999)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("%04d", n), nil
	})
}

// AllocateChannelConfigYID allocates a unique 5-digit upstream config YID ("30000"-"39999").
func AllocateChannelConfigYID(tx *gorm.DB) (string, error) {
	return allocateUnique(tx, "channel_configs", "yid", 64, func() (string, error) {
		n, err := randRange(0, 9999)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("3%04d", n), nil
	})
}

// AllocateForwardEID allocates a unique 5-digit forward rule EID ("10000"-"19999").
func AllocateForwardEID(tx *gorm.DB) (string, error) {
	return allocateUnique(tx, "forward_rules", "eid", 64, func() (string, error) {
		n, err := randRange(0, 9999)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("1%04d", n), nil
	})
}

// AllocateBillingPID allocates a unique 5-digit billing rule PID ("60000"-"69999").
func AllocateBillingPID(tx *gorm.DB) (string, error) {
	return allocateUnique(tx, "billing_rules", "pid", 64, func() (string, error) {
		n, err := randRange(0, 9999)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("6%04d", n), nil
	})
}

// AllocateModelMID allocates a unique 6-digit model MID ("300000"-"309999" listed, "320000"-"329999" library/copy).
func AllocateModelMID(tx *gorm.DB, isLibrary bool) (string, error) {
	minVal, maxVal := int64(300000), int64(309999)
	if isLibrary {
		minVal, maxVal = 320000, 329999
	}
	return allocateUnique(tx, "model_rule_bindings", "mid", 64, func() (string, error) {
		n, err := randRange(minVal, maxVal)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("%d", n), nil
	})
}

// AllocateRedemptionActivityID allocates a unique 4-digit zero-padded activity ID ("0000"-"9999").
func AllocateRedemptionActivityID(tx *gorm.DB) (string, error) {
	return allocateUnique(tx, "redemption_codes", "activity_id", 64, func() (string, error) {
		n, err := randRange(0, 9999)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("%04d", n), nil
	})
}

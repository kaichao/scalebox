package vpath

import (
	"encoding/binary"
	"hash/fnv"
	"math"
)

// selectTarget chooses a weighted target using rendezvous hashing.
// It preserves the selection behavior of the previous beam-form vpath engine.
func selectTarget(targets []Target, key string) (Target, bool) {
	bestIdx := -1
	bestScore := 0.0

	for i, t := range targets {
		if t.Weight <= 0 {
			continue
		}
		score := -t.Weight / math.Log(hashToUnit(key, i))
		if bestIdx < 0 || score > bestScore {
			bestIdx, bestScore = i, score
		}
	}

	if bestIdx < 0 {
		return Target{}, false
	}
	return targets[bestIdx], true
}

const hashPrecision = 1 << 53

func hashToUnit(key string, idx int) float64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(key))
	var buf [8]byte
	binary.LittleEndian.PutUint64(buf[:], uint64(idx))
	_, _ = h.Write(buf[:])

	return float64(mix64(h.Sum64())>>11) / hashPrecision
}

func mix64(x uint64) uint64 {
	x ^= x >> 30
	x *= 0xbf58476d1ce4e5b9
	x ^= x >> 27
	x *= 0x94d049bb133111eb
	x ^= x >> 31
	return x
}

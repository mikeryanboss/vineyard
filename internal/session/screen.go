package session

import "hash/fnv"

// ScreenHash fingerprints a captured screen. Comparing fingerprints between
// polls is how Vineyard tells a working agent from an idle one: agents animate
// while they work and sit still while they wait.
func ScreenHash(screen string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(screen))
	return h.Sum64()
}

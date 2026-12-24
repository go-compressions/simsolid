package order

const (
	minChunk  = 1 << 10
	chunkMask = 1<<12 - 1 // boundary probability 1/4096 past minChunk
	maxChunk  = 1 << 14

	rows   = 2
	bands  = 32
	hashes = rows * bands
)

// mix is the splitmix64 finaliser.
func mix(x uint64) uint64 {
	x ^= x >> 30
	x *= 0xbf58476d1ce4e5b9
	x ^= x >> 27
	x *= 0x94d049bb133111eb
	return x ^ x>>31
}

var gear = func() (t [256]uint64) {
	for i := range t {
		t[i] = mix(uint64(i) + 0x9e3779b97f4a7c15)
	}
	return t
}()

var seeds = func() (s [hashes]uint64) {
	for i := range s {
		s[i] = mix(uint64(i)*0x9e3779b97f4a7c15 + 1)
	}
	return s
}()

// cut returns the length of the next content-defined chunk of data. The gear
// hash depends on the last 64 bytes only.
func cut(data []byte) int {
	n := min(len(data), maxChunk)
	var h uint64
	for i := 0; i < n; i++ {
		h = h<<1 + gear[data[i]]
		if i+1 >= minChunk && (h>>32)&chunkMask == 0 {
			return i + 1
		}
	}
	return n
}

// signature is a MinHash sketch of the set of chunks of a file.
type signature [hashes]uint64

func sketch(data []byte) signature {
	var s signature
	for i := range s {
		s[i] = ^uint64(0)
	}
	for len(data) > 0 {
		n := cut(data)
		h := uint64(0xcbf29ce484222325)
		for _, b := range data[:n] {
			h = (h ^ uint64(b)) * 0x100000001b3
		}
		data = data[n:]
		for i := range s {
			s[i] = min(s[i], mix(h^seeds[i]))
		}
	}
	return s
}

// matches estimates resemblance: the number of equal MinHash slots.
func matches(a, b *signature) (n int) {
	for i := range a {
		if a[i] == b[i] {
			n++
		}
	}
	return n
}

type bandKey struct {
	band   int
	lo, hi uint64
}

func keys(s *signature) (k [bands]bandKey) {
	for b := range k {
		k[b] = bandKey{b, s[b*rows], s[b*rows+1]}
	}
	return k
}

// BySimilarity walks a greedy nearest-neighbour path over the entries.
// Candidates come from locality-sensitive hashing of the MinHash sketches;
// when the current entry has none left, the walk resumes at the first
// unvisited entry in input order. Entries without content come last.
func BySimilarity(entries []Entry) []Entry {
	sigs := make([]signature, len(entries))
	buckets := map[bandKey][]int{}
	var empty []Entry
	var todo []int
	for i, e := range entries {
		if len(e.Data) == 0 {
			empty = append(empty, e)
			continue
		}
		todo = append(todo, i)
		sigs[i] = sketch(e.Data)
		for _, k := range keys(&sigs[i]) {
			buckets[k] = append(buckets[k], i)
		}
	}
	visited := make([]bool, len(entries))
	out := make([]Entry, 0, len(entries))
	next, cur := 0, -1
	for range todo {
		best, score := -1, 0
		if cur >= 0 {
			for _, k := range keys(&sigs[cur]) {
				live := buckets[k][:0]
				for _, j := range buckets[k] {
					if visited[j] {
						continue
					}
					live = append(live, j)
					if n := matches(&sigs[cur], &sigs[j]); n > score || n == score && j < best {
						best, score = j, n
					}
				}
				buckets[k] = live
			}
		}
		if best < 0 {
			for visited[todo[next]] {
				next++
			}
			best = todo[next]
		}
		visited[best] = true
		out = append(out, entries[best])
		cur = best
	}
	return append(out, empty...)
}

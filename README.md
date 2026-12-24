# simsolid

Go/no-go measurement for "SimSolid", a solid archiver that exploits
near-duplicates across files. No compression codec is written here: existing
tools are measured, plus a reordering step used as a cheap proxy.

## Claim under test

On corpora with near-duplicates across files, an archive can be at least
**10 % smaller** than the best of zpaq, 7z, `xz -9e`, `zstd -19 --long=31`
and lrzip, at equal or better decompression speed. If the best cheap proxy
does not show that gap, the idea is dropped before any codec is written.

## Plan

1. Corpus: consecutive git releases, listed in a manifest (URL, size,
   SHA-256). No corpus or archive is committed.
2. Orderings: (a) release tarballs concatenated, (b) files grouped by path
   across releases, (c) files grouped by content similarity (MinHash over
   content-defined chunks, greedy nearest-neighbour path).
3. Harness `cmd/simbench`: size, single-core compression and decompression
   time, peak RSS and a round-trip check for every tool x ordering; at least
   three interleaved rounds, measured only at 1-minute load <= 8.
4. Verdict.

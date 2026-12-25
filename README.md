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

## Commands

    simbench corpus fetch --manifest corpus/git.json --dir CORPUS
    simbench ordering build --manifest corpus/git.json --dir CORPUS --out INPUTS
    simbench bench run --inputs INPUTS --work WORK --out raw.csv --rounds 3 --max-load 8
    simbench bench report --in raw.csv --csv table.csv --markdown table.md

`bench run` resumes from `--out`; `--cell tool/input` splits the matrix over
parallel jobs, whose raw files `report --in` takes together. `report` refuses
them while any tool and ordering of the matrix has no measurement, or fewer than
three rounds, and names those cells (absent cells first, then short ones); it
also refuses a round given twice.

## Reading the table

- Commands: `zpaq -m4`, `-m5` and `-m59` (`-m5` with 512 MiB blocks), `-t1`;
  `7zz -mx9 -ms=on -mmt=1`; `lrzip -L 9 -N 0 -p 1` (and `-z`, its zpaq back
  end); `xz -9e -T1`; `zstd -19 --long=31 --single-thread`.
- The best baseline is the smallest result on the version-major tar or on the
  extracted tree. "Equal or better decompression speed" means compared with the
  decompression speed of that baseline; the report picks by size only, so the
  speed comparison is made by hand.
- The load is checked before each command; `max load` also records it after the
  decompression, so a row measured on a machine that became busy shows.

Measured so far: [git 2.47.0 to 2.56.0](results/git-2.47-2.56/README.md),
verdict NO-GO.

## Limits of the proxy

- Similarity ordering is blind to small files: content-defined chunks average
  about 5 KiB, and a file of one chunk shares no band with an edited copy of
  itself. Its result is therefore not a bound on what grouping by similarity
  could gain, and a NO-GO from it does not rule out a finer measure.
- The path and similarity tars keep each member's name, release directory
  included, but not the order of the members within the release tarballs, nor
  their global headers and padding. Their member headers are also re-encoded
  by Go's `archive/tar`, so they are not the original bytes (the checksum field
  can differ). An archiver that had to give the tarballs back would have to
  store all of this, and it is not counted here.

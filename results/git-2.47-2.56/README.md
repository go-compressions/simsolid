# git 2.47.0 to 2.56.0: reordering versus the baselines

Verdict: **NO-GO** for this corpus and these orderings. The bar was an
ordering at least 10 % smaller than the best baseline at comparable
decompression speed.

- Smallest baseline: zpaq `-m59` on the version-major tar, 7643443 bytes,
  decompressed in 1308 s (median).
- Smallest reordered result: zpaq `-m59` on the similarity order, 7479713
  bytes, 1309 s. That is 2.1 % smaller. 10 % would need 6879098 bytes or less.
- Around 100 s: lrzip `-z` on the similarity order, 7854673 bytes, against
  8025945 for lrzip `-z` on the version-major tar (2.1 % smaller).
- Under 4 s: no reordered result beats the smallest baseline of that class
  (7z `-mx9` on the extracted tree, 9117240 bytes). The closest is lrzip on
  the similarity order, 9746926 bytes.

Tables: [`ratio.md`](ratio.md) and [`ratio.csv`](ratio.csv). The measured
rounds are in [`raw/`](raw), and `simbench bench report` builds both tables
from them. In the tables, `zpaq` decompression MB/s is rounded to 0 or 1; the
CSV keeps one decimal.

## Conditions

- Host: `offload-ccdps-2`, AMD EPYC 7702, 32 vCPU, 62 GiB, Linux
  6.12.118+deb13-cloud-amd64.
- Tools: zpaq 7.15, 7-Zip 25.01, lrzip 0.651, xz 5.8.1, zstd 1.5.7.
- Three rounds per cell, 28 cells. Times are medians, with minimum and maximum.
- Each command was pinned to one core. Seven jobs ran side by side on seven
  cores, so they shared caches and memory bandwidth.
- A command started only at a 1-minute load of 8 or less. The load reached
  8.6 during some commands, from these seven jobs.

## Limits

- One corpus: ten releases of one source tree.
- The similarity order is a proxy (see the main README). A NO-GO from it does
  not rule out a finer measure, or an archiver that models content itself.
- The tar orderings and the extracted tree have different input sizes, because
  the tree carries no tar headers.
- compsort was not measured.

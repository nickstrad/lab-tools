# Optional — Establish your noise floor

Repeat the same runner once at another time of day; compare each condition separately. Keep the six timing rows locally if you want. Do not change host settings to make the results look cleaner.

For background context, run the previously introduced finite sampler `vmstat -y -w 1 3` from Ubuntu. It reports three one-second host samples; `-y` omits since-boot averages and `-w` widens columns. `getconf _NPROCESSORS_ONLN` gives visible online logical CPU count. See [vmstat](../../../tools/index.md#vmstat) and [getconf](../../../tools/index.md#getconf). These observations are not aligned with an earlier run and cannot prove its cause.

**Go tool idea:** A tiny timing report parser that groups successful rows by workload and condition, checks matching digests, and reports sample count, minimum, median and maximum. Include tests for incomplete trials and mixed timing formats. Preserve raw measurements locally. A three-sample range is not a significance test.

**Blog seed:** Why I benchmark the same code against itself before claiming a performance win. Include the exact workload and units, variability, and one follow-up experiment.

## Chapter 2 — Methodologies

The next chapter moves from observing symptoms to testing explanations. Three verified project choices:

| Project | Suggested fixed operation |
| --- | --- |
| [mini-gateway](https://github.com/nickstrad/mini-gateway) | One query through the pool; examine admission and lease waits |
| [object-store](https://github.com/nickstrad/object-store) | One small object request; examine client and peer latency |
| [systems-trinkets](https://github.com/nickstrad/systems-trinkets) | A bounded queue or cache experiment, subject to source inspection |

The roadmap provisionally retains mini-gateway for continuity. An explicit choice can replace it before the next chapter starts; no response is needed to continue. A small labeled fixture is sufficient when the real service is unavailable. The choice has been offered here and should not be repeatedly requested.

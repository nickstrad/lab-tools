package domain

// Capability names one feature of the repo-interface contract that an
// experiment's command declares it implements (see InterfaceSpec).
type Capability string

// Known repo-interface capabilities.
const (
	CapRun              Capability = "run"
	CapSeededSweep      Capability = "seeded-sweep"
	CapReplayLine       Capability = "replay-line"
	CapPinnedSeeds      Capability = "pinned-seeds"
	CapDeterminismCheck Capability = "determinism-check"
	CapProperty         Capability = "property"
	CapFuzz             Capability = "fuzz"
	CapCorpusExport     Capability = "corpus-export"
	CapRace             Capability = "race"
	CapSoak             Capability = "soak"
	CapBench            Capability = "bench"
	CapSummaryJSON      Capability = "summary-json"
	CapArtifactsDir     Capability = "artifacts-dir"
	CapStopFile         Capability = "stop-file"
	CapScenario         Capability = "scenario"
	CapAssertions       Capability = "assertions"
	CapConfigKnobs      Capability = "config-knobs"
)

// CapabilityStatus says whether labexp acts on a capability today.
type CapabilityStatus string

// Capability statuses. A reserved capability may be declared (and is
// validated and persisted) but labexp does not yet act on it.
const (
	CapabilitySupported CapabilityStatus = "supported"
	CapabilityReserved  CapabilityStatus = "reserved"
)

// Valid reports whether s is a known CapabilityStatus.
func (s CapabilityStatus) Valid() bool {
	return s == CapabilitySupported || s == CapabilityReserved
}

// CapabilityInfo is one registry entry describing a capability.
type CapabilityInfo struct {
	Name     Capability
	Status   CapabilityStatus
	Requires string
}

var capabilityRegistry = []CapabilityInfo{
	{CapRun, CapabilitySupported, "command runs to completion and reports pass/fail via its parser"},
	{CapSeededSweep, CapabilitySupported, "command honours the seed templates; seedMode must be range or loop"},
	{CapReplayLine, CapabilitySupported, "a failing run prints a single-line command that replays it"},
	{CapPinnedSeeds, CapabilitySupported, "known-bad seeds can be pinned and rerun as a regression set"},
	{CapDeterminismCheck, CapabilityReserved, "same seed yields identical output across repeated runs"},
	{CapProperty, CapabilitySupported, "seeded property test; seedMode must be range or loop"},
	{CapFuzz, CapabilitySupported, "native Go fuzz target; command.parser must be go-fuzz"},
	{CapCorpusExport, CapabilitySupported, "writes new corpus entries; needs writableWorkspace and exportPaths"},
	{CapRace, CapabilitySupported, "command is safe and meaningful to run under the race detector"},
	{CapSoak, CapabilitySupported, "long-running time-bounded run; seedMode must be duration or none"},
	{CapBench, CapabilityReserved, "emits Go benchmark output for trend tracking"},
	{CapSummaryJSON, CapabilitySupported, "writes a JSON summary to LABEXP_SUMMARY_PATH; command.parser must be custom-json"},
	{CapArtifactsDir, CapabilitySupported, "writes artifacts under LABEXP_ARTIFACT_DIR"},
	{CapStopFile, CapabilityReserved, "exits cleanly when LABEXP_STOP_FILE appears; backend must be k8s-scenario"},
	{CapScenario, CapabilitySupported, "runs as a k3s scenario driver; backend must be k8s-scenario"},
	{CapAssertions, CapabilityReserved, "runtime assertions can be switched on/off; requires an assertions block"},
	{CapConfigKnobs, CapabilityReserved, "exposes tunable config knobs; requires a non-empty knobs list"},
}

// Capabilities returns a fresh copy of the ordered capability registry.
func Capabilities() []CapabilityInfo {
	out := make([]CapabilityInfo, len(capabilityRegistry))
	copy(out, capabilityRegistry)
	return out
}

// LookupCapability returns the registry entry for name, if known.
func LookupCapability(name string) (CapabilityInfo, bool) {
	for _, c := range capabilityRegistry {
		if string(c.Name) == name {
			return c, true
		}
	}
	return CapabilityInfo{}, false
}

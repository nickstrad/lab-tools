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

// Capability statuses (labexp/INTERFACE.md section 9). Every status may be
// declared by a manifest and is validated and persisted:
//   - supported: labexp acts on it today;
//   - declared: labexp validates and records the declaration in every run's
//     manifest snapshot but does not yet act on it (enforcement is a named
//     build item);
//   - reserved: specified, with no labexp-side behaviour yet.
const (
	CapabilitySupported CapabilityStatus = "supported"
	CapabilityDeclared  CapabilityStatus = "declared"
	CapabilityReserved  CapabilityStatus = "reserved"
)

// Valid reports whether s is a known CapabilityStatus.
func (s CapabilityStatus) Valid() bool {
	return s == CapabilitySupported || s == CapabilityDeclared || s == CapabilityReserved
}

// CapabilityInfo is one registry entry describing a capability.
type CapabilityInfo struct {
	Name     Capability
	Status   CapabilityStatus
	Requires string
}

var capabilityRegistry = []CapabilityInfo{
	{CapRun, CapabilitySupported, "a command plus a parser; exit 0 green, 1 check failed, 2 setup error"},
	{CapSeededSweep, CapabilitySupported, "command honours the seed templates; seedMode must be range or loop"},
	{CapReplayLine, CapabilitySupported, "each failing seed prints a single-line \"REPLAY: <command>\""},
	{CapPinnedSeeds, CapabilitySupported, "testdata/seeds.txt pins run before the swept range; failures print a PIN: line"},
	{CapDeterminismCheck, CapabilityReserved, "each seed runs twice and digests are compared; same seed+config+commit, same result"},
	{CapProperty, CapabilitySupported, "seeded property test; seedMode must be range or loop"},
	{CapFuzz, CapabilitySupported, "native Go fuzz target; command.parser must be go-fuzz"},
	{CapCorpusExport, CapabilitySupported, "writes new corpus entries; needs writableWorkspace and exportPaths"},
	{CapRace, CapabilitySupported, "command is safe and meaningful to run under the race detector"},
	{CapSoak, CapabilitySupported, "long-running time-bounded run; seedMode must be duration or none"},
	{CapBench, CapabilityReserved, "assertions-off performance item reporting metrics in its summary"},
	{CapSummaryJSON, CapabilitySupported, "writes a JSON summary to LABEXP_SUMMARY_PATH; command.parser must be custom-json"},
	{CapArtifactsDir, CapabilitySupported, "writes diagnostic files under the {{.ArtifactDir}} template path"},
	{CapStopFile, CapabilitySupported, "timed scenario drivers exit cleanly when LABEXP_STOP_FILE appears; backend must be k8s-scenario"},
	{CapScenario, CapabilitySupported, "runs as a k3s scenario driver; backend must be k8s-scenario"},
	{CapAssertions, CapabilitySupported, "declares the assertions mode and switch; labexp applies \"on\" to every run and records it; requires an assertions block"},
	{CapConfigKnobs, CapabilityDeclared, "declares tunable knobs with allowed values or ranges; requires a non-empty knobs list"},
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

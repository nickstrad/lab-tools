package domain

import "testing"

func TestFailureClassValidity(t *testing.T) {
	for _, c := range []FailureClass{ClassTest, ClassPanic, ClassCrash, ClassExit, ClassTimeout, ClassTimeoutHard, ClassOOM, InfraClass("build"), InfraClass("lease_expired")} {
		if !c.Valid() || c.Validate() != nil {
			t.Errorf("%q should be valid", c)
		}
	}
	if ClassNone.Valid() || ClassNone.Validate() != nil {
		t.Error("the empty class is not a class but is accepted by Validate")
	}
	for _, bad := range []FailureClass{"infra/", "infra/Build", "infra/a b", "tests", "infra", "INFRA/x"} {
		if bad.Valid() || bad.Validate() == nil {
			t.Errorf("%q should be invalid", bad)
		}
	}
	if !InfraClass("setup").IsInfra() || ClassPanic.IsInfra() {
		t.Error("IsInfra")
	}
}

func TestRunValidateRejectsClassOnPassedRun(t *testing.T) {
	run := Run{ExperimentID: 1, Attempt: 1, Backend: BackendLocal, Status: RunPassed, ArtifactDir: "/x", FailureClass: ClassTest}
	if run.Validate() == nil {
		t.Fatal("a passed run with a failure class must be invalid")
	}
	run.FailureClass = ClassNone
	if err := run.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestFingerprintNoteValidate(t *testing.T) {
	ok := FingerprintNote{ExperimentID: 1, Fingerprint: "abc", State: NoteTriaging}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, n := range []FingerprintNote{
		{ExperimentID: 0, Fingerprint: "abc", State: NoteOpen},
		{ExperimentID: 1, Fingerprint: " ", State: NoteOpen},
		{ExperimentID: 1, Fingerprint: "abc", State: "done"},
		{ExperimentID: 1, Fingerprint: "abc", State: NoteFixedIn},
		{ExperimentID: 1, Fingerprint: "abc", State: NoteDupOf, Ref: " "},
	} {
		if n.Validate() == nil {
			t.Errorf("%+v should be invalid", n)
		}
	}
	if err := (FingerprintNote{ExperimentID: 1, Fingerprint: "abc", State: NoteDupOf, Ref: "def"}).Validate(); err != nil {
		t.Error(err)
	}
}

func TestFailedSeedValidateAndParseResultCap(t *testing.T) {
	if (FailedSeed{Seed: -1}).Validate() == nil {
		t.Error("negative seed must be invalid")
	}
	p := ParseResult{}
	for i := 0; i <= MaxFailedSeeds; i++ {
		p.FailedSeeds = append(p.FailedSeeds, FailedSeed{Seed: int64(i)})
	}
	if p.Validate() == nil {
		t.Error("too many failed seeds must be invalid")
	}
	p.FailedSeeds = p.FailedSeeds[:2]
	clone := p.Clone()
	clone.FailedSeeds[0].Seed = 99
	if p.FailedSeeds[0].Seed == 99 {
		t.Error("Clone must deep-copy FailedSeeds")
	}
}

package controller_test

import (
	"iris/internal/controller"
	"testing"
)

func TestM12EconomicNetBenefitAndSensitivity(t *testing.T) {
	// Scenario A: Cold archival 10 MiB JSON retained 180 days with infrequent reads -> positive net benefit
	coldAssumptions := controller.EconomicAssumptions{
		ProviderName:             "example-s3-compat",
		StorageClass:             "standard-ia",
		StorageCostPerGiBMonth:   0.0125,
		RetrievalCostPerGiB:      0.01,
		ExternalEgressPerGiB:     0.09,
		RequestCostPer1000:       0.005,
		ComputeCostPerCPUHour:    0.04,
		RetentionDays:            180,
		ExpectedReadsPerMonth:    1,
		MinBillableObjectBytes:   128 << 10,
		MinStorageDurationDays:   30,
		TransitionDuplicateHours: 24,
		MetadataOverheadBytes:    1024,
	}
	evalCold := controller.EvaluateNetBenefit(10<<20, 1<<20, 0, 0.25, 0.05, coldAssumptions)
	if !evalCold.Eligible || evalCold.Outcome != controller.OutcomeAcceptCandidate || evalCold.NetBenefitUSD <= 0 {
		t.Fatalf("expected cold 10MiB->1MiB to be economically attractive, got %+v", evalCold)
	}
	if evalCold.ExternalEgressTotalUSD <= 0 {
		t.Fatalf("expected external egress cost tracked on original bytes, got %+v", evalCold)
	}

	// Scenario B: Tiny 10 KiB file inside Glacier/IA 128 KiB minimum billable object class -> ZERO physical billing savings!
	// CPU + extra PUT request costs exceed 0 physical billing savings -> ECONOMICALLY_UNATTRACTIVE!
	evalMinBill := controller.EvaluateNetBenefit(10*1024, 2*1024, 0, 0.05, 0.02, coldAssumptions)
	if evalMinBill.Eligible || evalMinBill.Outcome != controller.OutcomeEconomicallyUnattractive {
		t.Fatalf("expected ECONOMICALLY_UNATTRACTIVE when below provider min_billable_object_bytes (128 KiB), got %+v", evalMinBill)
	}

	// Scenario C: Tiny marginal savings with expensive CPU decode under heavy hot read load -> unattractive
	hotAssumptions := coldAssumptions
	hotAssumptions.ExpectedReadsPerMonth = 5000
	evalHotCPU := controller.EvaluateNetBenefit(512<<10, 490<<10, 0, 0.5, 0.2, hotAssumptions)
	if evalHotCPU.Eligible || evalHotCPU.Outcome != controller.OutcomeEconomicallyUnattractive {
		t.Fatalf("expected high decompression CPU over 5000 reads/mo to outweigh marginal savings, got %+v", evalHotCPU)
	}
}


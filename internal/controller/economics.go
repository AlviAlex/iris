package controller

import (
	"fmt"
	"math"
)

const bytesPerGiB = float64(1024 * 1024 * 1024)

// EconomicAssumptions parameterizes provider/workload pricing and lifecycle assumptions.
// IRIS never invents universal cloud rates: callers must supply explicit assumptions matching
// their storage provider, class, retention duration, and access pattern.
type EconomicAssumptions struct {
	ProviderName             string  `json:"provider_name"`
	StorageClass             string  `json:"storage_class"`
	StorageCostPerGiBMonth   float64 `json:"storage_cost_per_gib_month"`
	RetrievalCostPerGiB      float64 `json:"retrieval_cost_per_gib"`       // Physical object-store read fee per GiB stored
	ExternalEgressPerGiB     float64 `json:"external_egress_per_gib"`     // Paid on reconstructed original bytes delivered to clients
	RequestCostPer1000       float64 `json:"request_cost_per_1000"`
	ComputeCostPerCPUHour    float64 `json:"compute_cost_per_cpu_hour"`
	RetentionDays            float64 `json:"retention_days"`
	ExpectedReadsPerMonth    float64 `json:"expected_reads_per_month"`
	MinBillableObjectBytes   int64   `json:"min_billable_object_bytes"`   // Provider minimum billable object size (e.g. 128 KiB archive classes)
	MinStorageDurationDays   float64 `json:"min_storage_duration_days"`   // Provider minimum billed retention days (e.g. 30/90/180 days)
	TransitionDuplicateHours float64 `json:"transition_duplicate_hours"`  // Original-first + retired recovery period overlap
	MetadataOverheadBytes    int64   `json:"metadata_overhead_bytes"`
}

// EconomicEvaluation reports the itemized net cost/benefit breakdown for a verified candidate.
type EconomicEvaluation struct {
	Eligible                 bool        `json:"eligible"`
	Outcome                  OutcomeCode `json:"outcome"`
	OriginalSize             int64       `json:"original_size"`
	CandidateStoredSize      int64       `json:"candidate_stored_size"`
	SideInfoAndMetadataBytes int64       `json:"side_info_and_metadata_bytes"`
	PhysicalStorageSavedUSD  float64     `json:"physical_storage_saved_usd"`
	PhysicalRetrievalDiffUSD float64     `json:"physical_retrieval_diff_usd"`
	ExternalEgressTotalUSD   float64     `json:"external_egress_total_usd"` // Equal for identity & compressed (always reconstructed original)
	CompressionComputeUSD    float64     `json:"compression_compute_usd"`
	DecompressionComputeUSD  float64     `json:"decompression_compute_usd"`
	TransitionDuplicateUSD   float64     `json:"transition_duplicate_usd"`
	ExtraRequestCostUSD      float64     `json:"extra_request_cost_usd"`
	NetBenefitUSD            float64     `json:"net_benefit_usd"`
	Reason                   string      `json:"reason"`
}

// EvaluateNetBenefit calculates explicit net economic benefit over a defined retention period.
// Notice: external network egress ALWAYS operates on original reconstructed bytes and is therefore
// excluded from "savings" while physical object-store retrieval depends on stored representation size.
func EvaluateNetBenefit(
	origBytes, storedPayloadBytes, sideInfoBytes int64,
	encodeCPUSeconds, decodeCPUSeconds float64,
	a EconomicAssumptions,
) EconomicEvaluation {
	completeCandBytes := storedPayloadBytes + sideInfoBytes + a.MetadataOverheadBytes
	eval := EconomicEvaluation{
		Outcome:                  OutcomeEconomicallyUnattractive,
		OriginalSize:             origBytes,
		CandidateStoredSize:      storedPayloadBytes,
		SideInfoAndMetadataBytes: sideInfoBytes + a.MetadataOverheadBytes,
	}

	if origBytes <= 0 || completeCandBytes >= origBytes {
		eval.Outcome = OutcomeExpansion
		if completeCandBytes == origBytes {
			eval.Outcome = OutcomeIdentityBetter
		}
		eval.Reason = fmt.Sprintf("no net physical byte reduction (%d -> %d incl. side-info/metadata)", origBytes, completeCandBytes)
		return eval
	}

	billDays := math.Max(a.RetentionDays, a.MinStorageDurationDays)
	if billDays <= 0 {
		billDays = 30.0
	}
	months := billDays / 30.0

	billOrig := origBytes
	if a.MinBillableObjectBytes > 0 && billOrig < a.MinBillableObjectBytes {
		billOrig = a.MinBillableObjectBytes
	}
	billCand := completeCandBytes
	if a.MinBillableObjectBytes > 0 && billCand < a.MinBillableObjectBytes {
		billCand = a.MinBillableObjectBytes
	}

	physSavedBytes := billOrig - billCand
	storageSavedUSD := (float64(physSavedBytes) / bytesPerGiB) * a.StorageCostPerGiBMonth * months

	totalReads := a.ExpectedReadsPerMonth * (a.RetentionDays / 30.0)
	if totalReads < 0 {
		totalReads = 0
	}

	// Physical object-store GET transfers stored bytes; external client egress ALWAYS transfers reconstructed original bytes.
	physRetrievalSavedUSD := totalReads * (float64(origBytes-storedPayloadBytes) / bytesPerGiB) * a.RetrievalCostPerGiB
	externalEgressUSD := totalReads * (float64(origBytes) / bytesPerGiB) * a.ExternalEgressPerGiB

	encComputeUSD := (encodeCPUSeconds / 3600.0) * a.ComputeCostPerCPUHour
	decComputeUSD := totalReads * (decodeCPUSeconds / 3600.0) * a.ComputeCostPerCPUHour

	dupMonths := (a.TransitionDuplicateHours / 24.0) / 30.0
	transitionDupUSD := (float64(completeCandBytes) / bytesPerGiB) * a.StorageCostPerGiBMonth * dupMonths

	// Extra PUT + read-back verification + candidate manifest request overhead
	extraReqsUSD := (3.0 / 1000.0) * a.RequestCostPer1000

	net := storageSavedUSD + physRetrievalSavedUSD - encComputeUSD - decComputeUSD - transitionDupUSD - extraReqsUSD

	eval.PhysicalStorageSavedUSD = storageSavedUSD
	eval.PhysicalRetrievalDiffUSD = physRetrievalSavedUSD
	eval.ExternalEgressTotalUSD = externalEgressUSD
	eval.CompressionComputeUSD = encComputeUSD
	eval.DecompressionComputeUSD = decComputeUSD
	eval.TransitionDuplicateUSD = transitionDupUSD
	eval.ExtraRequestCostUSD = extraReqsUSD
	eval.NetBenefitUSD = net

	if net > 0 {
		eval.Eligible = true
		eval.Outcome = OutcomeAcceptCandidate
		eval.Reason = fmt.Sprintf("net benefit +$%.6f USD over %.1f days (%s/%s)", net, billDays, a.ProviderName, a.StorageClass)
	} else {
		eval.Eligible = false
		eval.Outcome = OutcomeEconomicallyUnattractive
		eval.Reason = fmt.Sprintf("net benefit $%.6f USD <= 0 (provider=%s, class=%s, min_billable=%dB)",
			net, a.ProviderName, a.StorageClass, a.MinBillableObjectBytes)
	}
	return eval
}


package controller

import "fmt"

// OutcomeCode provides standardized structured classification for Optimization Controller decisions.
type OutcomeCode string

const (
	OutcomeAcceptCandidate        OutcomeCode = "ACCEPT_CANDIDATE"
	OutcomeIdentityBetter         OutcomeCode = "IDENTITY_BETTER"
	OutcomeUnsupported            OutcomeCode = "UNSUPPORTED"
	OutcomeUnsafe                 OutcomeCode = "UNSAFE"
	OutcomeExpansion              OutcomeCode = "EXPANSION"
	OutcomeEconomicallyUnattractive OutcomeCode = "ECONOMICALLY_UNATTRACTIVE"
	OutcomeResourceLimitExceeded  OutcomeCode = "RESOURCE_LIMIT_EXCEEDED"
)

// EvaluateCandidateSize enforces complete representation-size comparison including sidecar / splice / dictionary overhead.
func EvaluateCandidateSize(origSize, payloadBytes, sidecarOverheadBytes, minSavedBytes int64) (OutcomeCode, string) {
	completeSize := payloadBytes + sidecarOverheadBytes
	if completeSize > origSize {
		return OutcomeExpansion, fmt.Sprintf("complete candidate size (%d = payload %d + overhead %d) > original (%d); retaining identity",
			completeSize, payloadBytes, sidecarOverheadBytes, origSize)
	}
	saved := origSize - completeSize
	if saved == 0 || saved <= minSavedBytes {
		return OutcomeIdentityBetter, fmt.Sprintf("complete candidate size (%d bytes) fails net savings requirement (saved=%d <= min=%d); keeping identity",
			completeSize, saved, minSavedBytes)
	}
	return OutcomeAcceptCandidate, fmt.Sprintf("complete candidate size %d bytes saves %d bytes", completeSize, saved)
}

func boundedTrialLimit(res ResourceSnapshot, candidateCount int) int {
	limit := 3
	switch res.MemoryPressure {
	case PressureHigh:
		limit = 1
	case PressureModerate:
		limit = 2
	}
	if res.PendingJobs > 10 && limit > 1 {
		limit = 1
	}
	if candidateCount > 0 && candidateCount < limit {
		return candidateCount
	}
	if limit < 1 {
		return 1
	}
	return limit
}


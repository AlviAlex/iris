package dispatcher

import (
	"fmt"
	"iris/internal/detector"
	"iris/internal/engines/contract"
)

// TargetPath identifies which canonical IRIS execution path owns a logical object.
type TargetPath string

const (
	PathText     TargetPath = "text"
	PathImage    TargetPath = "image"
	PathVideo    TargetPath = "video"
	PathGeneric  TargetPath = "generic"
	PathIdentity TargetPath = "identity"
)

// DispatchDecision records the routing outcome and selected processing module (or nil for identity).
type DispatchDecision struct {
	Path   TargetPath
	Engine contract.Engine
	Reason string
}

// Dispatcher routes Analyzer DetectionResult values to one of the three mandatory engines
// (Text, Image, Video), the shared Generic Binary capability, or Identity fallback.
type Dispatcher struct {
	text    contract.Engine
	image   contract.Engine
	video   contract.Engine
	generic contract.Engine
}

// New constructs a Dispatcher with explicit independent engine instances and shared generic capability.
func New(textEngine, imageEngine, videoEngine, genericCap contract.Engine) *Dispatcher {
	return &Dispatcher{
		text:    textEngine,
		image:   imageEngine,
		video:   videoEngine,
		generic: genericCap,
	}
}

// Route selects the responsible processing path without ever forcing unknown, ambiguous, or malformed
// inputs into specialized engines.
func (d *Dispatcher) Route(det detector.DetectionResult) DispatchDecision {
	switch det.Outcome {
	case detector.OutcomeMalformed:
		return DispatchDecision{
			Path:   PathIdentity,
			Reason: fmt.Sprintf("malformed input (%s): %s", det.Format, det.OutcomeReason),
		}
	case detector.OutcomeAmbiguous:
		return DispatchDecision{
			Path:   PathIdentity,
			Reason: fmt.Sprintf("ambiguous input (%s): %s", det.Format, det.OutcomeReason),
		}
	case detector.OutcomeUnsupported:
		return DispatchDecision{
			Path:   PathIdentity,
			Reason: fmt.Sprintf("unsupported input (%s): %s", det.Format, det.OutcomeReason),
		}
	}

	switch det.Category {
	case detector.CategoryText:
		if d.text != nil && d.text.Supports(det) {
			return DispatchDecision{Path: PathText, Engine: d.text, Reason: "routed to Text Engine"}
		}
	case detector.CategoryImage:
		if d.image != nil && d.image.Supports(det) {
			return DispatchDecision{Path: PathImage, Engine: d.image, Reason: "routed to Image Engine"}
		}
	case detector.CategoryVideo:
		if d.video != nil && d.video.Supports(det) {
			return DispatchDecision{Path: PathVideo, Engine: d.video, Reason: "routed to Video Engine"}
		}
	case detector.CategoryBinary:
		if d.generic != nil && d.generic.Supports(det) {
			return DispatchDecision{Path: PathGeneric, Engine: d.generic, Reason: "routed to Shared Generic Binary Capability"}
		}
	case detector.CategoryDocument:
		if det.Format == "pdf" && d.generic != nil && d.generic.Supports(det) {
			return DispatchDecision{Path: PathGeneric, Engine: d.generic, Reason: "routed PDF document to Shared Generic Binary Capability"}
		}
	case detector.CategoryArchive:
		if det.Format == "zip" && d.generic != nil && d.generic.Supports(det) {
			return DispatchDecision{Path: PathGeneric, Engine: d.generic, Reason: "routed Store ZIP archive to Shared Generic Binary Capability"}
		}
	}

	return DispatchDecision{
		Path:   PathIdentity,
		Reason: fmt.Sprintf("no eligible engine for format=%q category=%q; retaining identity", det.Format, det.Category),
	}
}

// ResolveEngine returns the engine or shared generic capability responsible for inverse reconstruction
// of an existing representation engine identifier.
func (d *Dispatcher) ResolveEngine(engineName string) (contract.Engine, bool) {
	switch TargetPath(engineName) {
	case PathText:
		return d.text, d.text != nil
	case PathImage:
		return d.image, d.image != nil
	case PathVideo:
		return d.video, d.video != nil
	case PathGeneric:
		return d.generic, d.generic != nil
	default:
		return nil, false
	}
}


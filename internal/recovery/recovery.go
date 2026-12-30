package recovery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iris/internal/catalog"
	"iris/internal/storage"
	"time"
)

// ReconcileOptions controls crash-recovery reconciliation behavior.
type ReconcileOptions struct {
	// ObservedObjectKeys lists physical/manifest keys observed in ObjectStore (e.g., from a bucket/dir scan).
	// Unreferenced keys are treated as crash-orphans and NEVER auto-activated.
	ObservedObjectKeys []string
	DryRun             bool
}

// ReconciliationReport summarizes findings and actions from a reconciliation run.
type ReconciliationReport struct {
	CheckedObjects            int      `json:"checked_objects"`
	ExpiredReadLeasesPurged   int64    `json:"expired_read_leases_purged"`
	OrphanedKeysFound         []string `json:"orphaned_keys_found,omitempty"`
	OrphanedKeysDeleted       []string `json:"orphaned_keys_deleted,omitempty"`
	QuarantinedObjects        []string `json:"quarantined_objects,omitempty"`
	GarbageCollectedKeys      []string `json:"garbage_collected_keys,omitempty"`
}

// Service implements crash reconciliation, safe representation retirement, and lease-aware garbage collection.
type Service struct {
	catalog *catalog.Store
	store   storage.ObjectStore
}

// New creates a new Recovery & Reconciliation Service.
func New(cat *catalog.Store, store storage.ObjectStore) *Service {
	return &Service{
		catalog: cat,
		store:   store,
	}
}

// Reconcile validates active catalog objects against operation_journal commit evidence and ObjectStore.
// It NEVER activates an uncommitted representation from manifest existence alone; ambiguous/corrupt
// catalog state is quarantined and recorded in operation_journal.
func (s *Service) Reconcile(ctx context.Context, opts ReconcileOptions) (ReconciliationReport, error) {
	var rep ReconciliationReport

	if err := s.catalog.ReclaimExpiredJobLeases(ctx); err != nil {
		return rep, fmt.Errorf("reclaim expired job leases: %w", err)
	}
	purged, err := s.catalog.PurgeExpiredReadLeases(ctx)
	if err != nil {
		return rep, fmt.Errorf("purge expired read leases: %w", err)
	}
	rep.ExpiredReadLeasesPurged = purged

	objects, err := s.catalog.ListObjects(ctx)
	if err != nil {
		return rep, fmt.Errorf("list catalog objects: %w", err)
	}

	for _, item := range objects {
		rep.CheckedObjects++
		obj := item.LogicalObject
		active := item.ActiveRepresentation
		if active == nil {
			s.quarantineObject(ctx, obj.ID, "", obj.Generation, "missing active representation record")
			rep.QuarantinedObjects = append(rep.QuarantinedObjects, obj.ID)
			continue
		}

		// Verify physical object exists in ObjectStore.
		if _, err := s.store.Stat(ctx, active.PhysicalObjectKey); err != nil {
			reason := fmt.Sprintf("active physical object %q unreachable: %v", active.PhysicalObjectKey, err)
			s.quarantineObject(ctx, obj.ID, active.ID, obj.Generation, reason)
			rep.QuarantinedObjects = append(rep.QuarantinedObjects, obj.ID)
			continue
		}

		// Verify committed journal evidence exists for this active representation.
		journal, err := s.catalog.ListJournalByObject(ctx, obj.ID)
		if err != nil {
			return rep, fmt.Errorf("read journal for %s: %w", obj.ID, err)
		}
		if !hasCommittedActivation(journal, active.ID) {
			reason := fmt.Sprintf("active representation %s lacks committed journal activation evidence", active.ID)
			s.quarantineObject(ctx, obj.ID, active.ID, obj.Generation, reason)
			rep.QuarantinedObjects = append(rep.QuarantinedObjects, obj.ID)
			continue
		}
	}

	// Check observed ObjectStore keys: unreferenced keys are crash-orphans, never activated.
	for _, key := range opts.ObservedObjectKeys {
		referenced, err := s.catalog.HasRepresentationForPhysicalKey(ctx, key)
		if err != nil {
			return rep, err
		}
		if referenced {
			continue
		}
		leased, err := s.catalog.HasActiveReadLeaseForKey(ctx, key)
		if err != nil {
			return rep, err
		}
		if leased {
			continue
		}
		rep.OrphanedKeysFound = append(rep.OrphanedKeysFound, key)
		if !opts.DryRun {
			if err := s.store.Delete(ctx, key); err == nil || errors.Is(err, storage.ErrObjectNotFound) {
				rep.OrphanedKeysDeleted = append(rep.OrphanedKeysDeleted, key)
			}
		}
	}

	if !opts.DryRun {
		gcKeys, err := s.CollectGarbage(ctx)
		if err != nil {
			return rep, err
		}
		rep.GarbageCollectedKeys = gcKeys
	}

	return rep, nil
}

// CollectGarbage idempotently deletes eligible pending_deletions keys that have zero active read leases.
func (s *Service) CollectGarbage(ctx context.Context) ([]string, error) {
	if _, err := s.catalog.PurgeExpiredReadLeases(ctx); err != nil {
		return nil, fmt.Errorf("purge expired read leases: %w", err)
	}
	eligible, err := s.catalog.ListEligiblePendingDeletions(ctx)
	if err != nil {
		return nil, fmt.Errorf("list eligible pending deletions: %w", err)
	}

	var deleted []string
	for _, item := range eligible {
		// Double-check lease state before deleting.
		leased, err := s.catalog.HasActiveReadLeaseForKey(ctx, item.PhysicalKey)
		if err != nil {
			return deleted, err
		}
		if leased {
			continue
		}
		err = s.store.Delete(ctx, item.PhysicalKey)
		if err != nil && !errors.Is(err, storage.ErrObjectNotFound) {
			return deleted, fmt.Errorf("gc delete %q: %w", item.PhysicalKey, err)
		}
		if err := s.catalog.MarkPendingDeletionCompleted(ctx, item); err != nil {
			return deleted, fmt.Errorf("mark gc complete for %q: %w", item.PhysicalKey, err)
		}
		deleted = append(deleted, item.PhysicalKey)
	}
	return deleted, nil
}

// RetireSuperseded moves eligible superseded representations to 'retired' and queues safe GC.
func (s *Service) RetireSuperseded(ctx context.Context, objectID string, keepIdentity bool, gracePeriod time.Duration) (int, error) {
	keys, err := s.catalog.RetireSupersededRepresentations(ctx, objectID, keepIdentity, gracePeriod)
	if err != nil {
		return 0, err
	}
	return len(keys), nil
}

func (s *Service) quarantineObject(ctx context.Context, objectID, repID string, gen int64, reason string) {
	details, _ := json.Marshal(map[string]string{"reason": reason})
	_ = s.catalog.AppendJournal(ctx, catalog.OpQuarantine, objectID, repID, gen, "", string(details))
}

func hasCommittedActivation(entries []catalog.JournalEntry, repID string) bool {
	for _, e := range entries {
		if (e.OpType == catalog.OpUploadCommit || e.OpType == catalog.OpCandidateActivate) && e.RepresentationID == repID {
			return true
		}
	}
	return false
}


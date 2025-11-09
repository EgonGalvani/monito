package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"sync"
	"sync/atomic"

	sm "github.com/grafana/synthetic-monitoring-agent/pkg/pb/synthetic_monitoring"
)

// ErrNotFound is returned when an entity cannot be located in the store.
var ErrNotFound = errors.New("store: not found")

// Change describes an update that needs to be propagated to probes.
type Change struct {
	Checks  []*sm.CheckChange
	Tenants []*sm.Tenant
}

// DataFile is the on-disk representation loaded via Load.
type DataFile struct {
	Tenants    []*sm.Tenant      `json:"tenants"`
	Probes     []*sm.Probe       `json:"probes"`
	ProbeToken map[string]string `json:"probeTokens"`
	Checks     []*sm.Check       `json:"checks"`
}

// Store keeps the synthetic monitoring configuration in memory and
// coordinates change notifications.
type Store struct {
	mu            sync.RWMutex
	tenants       map[int64]*sm.Tenant
	probes        map[int64]*sm.Probe
	tokens        map[string]int64
	checks        map[int64]*sm.Check
	checksByProbe map[int64]map[int64]struct{}

	nextTenantID int64
	nextProbeID  int64
	nextCheckID  int64

	watchersMu    sync.RWMutex
	watchers      map[int64]map[int64]chan Change
	nextWatcherID int64
}

// New creates an empty store instance.
func New() *Store {
	return &Store{
		tenants:       make(map[int64]*sm.Tenant),
		probes:        make(map[int64]*sm.Probe),
		tokens:        make(map[string]int64),
		checks:        make(map[int64]*sm.Check),
		checksByProbe: make(map[int64]map[int64]struct{}),
		watchers:      make(map[int64]map[int64]chan Change),
	}
}

// Load populates the store with the contents of the JSON file specified by path.
func (s *Store) Load(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("opening data file: %w", err)
	}
	defer f.Close()

	var data DataFile
	if err := json.NewDecoder(f).Decode(&data); err != nil {
		return fmt.Errorf("decoding data file: %w", err)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	// reset state
	s.tenants = make(map[int64]*sm.Tenant)
	s.probes = make(map[int64]*sm.Probe)
	s.tokens = make(map[string]int64)
	s.checks = make(map[int64]*sm.Check)
	s.checksByProbe = make(map[int64]map[int64]struct{})

	for _, tenant := range data.Tenants {
		t := *tenant
		s.tenants[t.Id] = &t
		if t.Id > s.nextTenantID {
			s.nextTenantID = t.Id
		}
	}

	for _, tenant := range data.Tenants {
		s.broadcastTenantLocked(tenant)
	}

	for _, probe := range data.Probes {
		p := *probe
		s.probes[p.Id] = &p
		if p.Id > s.nextProbeID {
			s.nextProbeID = p.Id
		}
	}

	for probeIDStr, token := range data.ProbeToken {
		s.tokens[token] = parseInt64(probeIDStr)
	}

	for _, check := range data.Checks {
		c := *check
		s.checks[c.Id] = &c
		for _, probeID := range c.Probes {
			s.addProbeCheckLocked(probeID, c.Id)
		}
		if c.Id > s.nextCheckID {
			s.nextCheckID = c.Id
		}
	}

	return nil
}

func parseInt64(v string) int64 {
	var id int64
	fmt.Sscan(v, &id)
	return id
}

// AuthenticateProbe resolves the probe ID associated with the provided token string.
func (s *Store) AuthenticateProbe(token string) (int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	probeID, ok := s.tokens[token]
	if !ok {
		return 0, ErrNotFound
	}
	return probeID, nil
}

// GetProbe returns the probe metadata for the specified ID.
func (s *Store) GetProbe(id int64) (*sm.Probe, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	probe, ok := s.probes[id]
	if !ok {
		return nil, ErrNotFound
	}
	copy := *probe
	return &copy, nil
}

// GetTenant returns a tenant by ID.
func (s *Store) GetTenant(id int64) (*sm.Tenant, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	tenant, ok := s.tenants[id]
	if !ok {
		return nil, ErrNotFound
	}
	copy := *tenant
	return &copy, nil
}

// UpsertTenant creates or updates a tenant definition.
func (s *Store) UpsertTenant(ctx context.Context, tenant *sm.Tenant) error {
	if tenant == nil {
		return errors.New("nil tenant")
	}

	_ = ctx

	s.mu.Lock()
	defer s.mu.Unlock()

	if tenant.Id == 0 {
		s.nextTenantID++
		tenant.Id = s.nextTenantID
	}

	copy := *tenant
	s.tenants[tenant.Id] = &copy

	// Notify all probes for this tenant.
	affected := make(map[int64]struct{})
	for probeID, probe := range s.probes {
		if probe.TenantId == tenant.Id {
			affected[probeID] = struct{}{}
		}
	}

	s.notifyLocked(affected, Change{Tenants: []*sm.Tenant{&copy}})
	return nil
}

// DeleteTenant removes a tenant and associated checks and probes.
func (s *Store) DeleteTenant(ctx context.Context, tenantID int64) error {
	_ = ctx

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, exists := s.tenants[tenantID]; !exists {
		return ErrNotFound
	}

	delete(s.tenants, tenantID)

	affected := make(map[int64]struct{})
	for probeID, probe := range s.probes {
		if probe.TenantId == tenantID {
			affected[probeID] = struct{}{}
			delete(s.probes, probeID)
			for checkID := range s.checksByProbe[probeID] {
				s.removeProbeCheckLocked(probeID, checkID)
			}
			delete(s.checksByProbe, probeID)
			for token, id := range s.tokens {
				if id == probeID {
					delete(s.tokens, token)
				}
			}
		}
	}

	for checkID, check := range s.checks {
		if check.TenantId == tenantID {
			delete(s.checks, checkID)
			for _, probeID := range check.Probes {
				affected[probeID] = struct{}{}
				s.removeProbeCheckLocked(probeID, checkID)
			}
		}
	}

	s.notifyLocked(affected, Change{})
	return nil
}

// ListChecksForProbe returns the checks assigned to the given probe.
func (s *Store) ListChecksForProbe(probeID int64) ([]*sm.Check, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	ids, ok := s.checksByProbe[probeID]
	if !ok {
		return []*sm.Check{}, nil
	}
	checks := make([]*sm.Check, 0, len(ids))
	for checkID := range ids {
		if check, exists := s.checks[checkID]; exists {
			copy := *check
			checks = append(checks, &copy)
		}
	}
	// ensure consistent ordering
	sort.Slice(checks, func(i, j int) bool { return checks[i].Id < checks[j].Id })
	return checks, nil
}

// ListTenants returns all tenants stored.
func (s *Store) ListTenants() []*sm.Tenant {
	s.mu.RLock()
	defer s.mu.RUnlock()

	result := make([]*sm.Tenant, 0, len(s.tenants))
	for _, tenant := range s.tenants {
		copy := *tenant
		result = append(result, &copy)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Id < result[j].Id })
	return result
}

// ListProbes returns all probes stored.
func (s *Store) ListProbes() []*sm.Probe {
	s.mu.RLock()
	defer s.mu.RUnlock()

	result := make([]*sm.Probe, 0, len(s.probes))
	for _, probe := range s.probes {
		copy := *probe
		result = append(result, &copy)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Id < result[j].Id })
	return result
}

// ListChecks returns all checks stored.
func (s *Store) ListChecks() []*sm.Check {
	s.mu.RLock()
	defer s.mu.RUnlock()

	result := make([]*sm.Check, 0, len(s.checks))
	for _, check := range s.checks {
		copy := *check
		result = append(result, &copy)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Id < result[j].Id })
	return result
}

// UpsertCheck stores or replaces the provided check and notifies probes impacted by the change.
func (s *Store) UpsertCheck(ctx context.Context, check *sm.Check) error {
	if check == nil {
		return errors.New("nil check")
	}

	_ = ctx

	s.mu.Lock()
	defer s.mu.Unlock()

	if check.Id == 0 {
		s.nextCheckID++
		check.Id = s.nextCheckID
	}

	old, exists := s.checks[check.Id]
	copy := *check
	s.checks[check.Id] = &copy

	updatedProbes := make(map[int64]struct{})
	for _, probeID := range check.Probes {
		s.addProbeCheckLocked(probeID, check.Id)
		updatedProbes[probeID] = struct{}{}
	}

	if exists {
		for _, probeID := range old.Probes {
			if _, still := updatedProbes[probeID]; !still {
				s.removeProbeCheckLocked(probeID, check.Id)
				updatedProbes[probeID] = struct{}{}
			}
		}
	}

	s.notifyLocked(updatedProbes, Change{
		Checks: []*sm.CheckChange{{
			Operation: map[bool]sm.CheckOperation{true: sm.CheckOperation_CHECK_UPDATE, false: sm.CheckOperation_CHECK_ADD}[exists],
			Check:     copy,
		}},
	})
	return nil
}

// DeleteCheck removes a check and broadcasts a delete change.
func (s *Store) DeleteCheck(ctx context.Context, id int64) error {
	_ = ctx

	s.mu.Lock()
	defer s.mu.Unlock()

	check, exists := s.checks[id]
	if !exists {
		return ErrNotFound
	}

	delete(s.checks, id)

	affected := make(map[int64]struct{})
	for _, probeID := range check.Probes {
		s.removeProbeCheckLocked(probeID, id)
		affected[probeID] = struct{}{}
	}

	s.notifyLocked(affected, Change{
		Checks: []*sm.CheckChange{{
			Operation: sm.CheckOperation_CHECK_DELETE,
			Check:     sm.Check{Id: id},
		}},
	})
	return nil
}

// SubscribeRegisters returns a channel receiving updates for the specified probe.
func (s *Store) Subscribe(probeID int64) (chan Change, func()) {
	ch := make(chan Change, 32)
	id := atomic.AddInt64(&s.nextWatcherID, 1)

	s.watchersMu.Lock()
	defer s.watchersMu.Unlock()

	if _, exists := s.watchers[probeID]; !exists {
		s.watchers[probeID] = make(map[int64]chan Change)
	}
	s.watchers[probeID][id] = ch

	cancel := func() {
		s.watchersMu.Lock()
		defer s.watchersMu.Unlock()
		if watcherSet, exists := s.watchers[probeID]; exists {
			delete(watcherSet, id)
			if len(watcherSet) == 0 {
				delete(s.watchers, probeID)
			}
		}
		close(ch)
	}

	return ch, cancel
}

func (s *Store) notifyLocked(probes map[int64]struct{}, change Change) {
	if len(probes) == 0 {
		return
	}

	s.watchersMu.RLock()
	defer s.watchersMu.RUnlock()

	for probeID := range probes {
		watchers, exists := s.watchers[probeID]
		if !exists {
			continue
		}
		for _, ch := range watchers {
			select {
			case ch <- change:
			default:
				// drop when subscriber is slow to avoid blocking the store.
			}
		}
	}
}

func (s *Store) addProbeCheckLocked(probeID, checkID int64) {
	if _, exists := s.checksByProbe[probeID]; !exists {
		s.checksByProbe[probeID] = make(map[int64]struct{})
	}
	s.checksByProbe[probeID][checkID] = struct{}{}
}

func (s *Store) removeProbeCheckLocked(probeID, checkID int64) {
	if checks, exists := s.checksByProbe[probeID]; exists {
		delete(checks, checkID)
		if len(checks) == 0 {
			delete(s.checksByProbe, probeID)
		}
	}
}

func (s *Store) broadcastTenantLocked(tenant *sm.Tenant) {
	if tenant == nil {
		return
	}
	affected := make(map[int64]struct{})
	for probeID, probe := range s.probes {
		if probe.TenantId == tenant.Id {
			affected[probeID] = struct{}{}
		}
	}
	s.notifyLocked(affected, Change{Tenants: []*sm.Tenant{tenant}})
}

// UpsertProbe stores a probe definition and token.
func (s *Store) UpsertProbe(ctx context.Context, probe *sm.Probe, token string) error {
	if probe == nil {
		return errors.New("nil probe")
	}

	_ = ctx

	s.mu.Lock()
	defer s.mu.Unlock()

	if probe.Id == 0 {
		s.nextProbeID++
		probe.Id = s.nextProbeID
	}

	copy := *probe
	s.probes[probe.Id] = &copy

	if token != "" {
		for existingToken, id := range s.tokens {
			if id == probe.Id {
				delete(s.tokens, existingToken)
			}
		}
		s.tokens[token] = probe.Id
	}

	return nil
}

// DeleteProbe removes a probe and its token mapping.
func (s *Store) DeleteProbe(ctx context.Context, probeID int64) error {
	_ = ctx

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, exists := s.probes[probeID]; !exists {
		return ErrNotFound
	}

	delete(s.probes, probeID)

	for token, id := range s.tokens {
		if id == probeID {
			delete(s.tokens, token)
		}
	}

	for checkID := range s.checksByProbe[probeID] {
		s.removeProbeCheckLocked(probeID, checkID)
	}

	delete(s.checksByProbe, probeID)

	s.notifyLocked(map[int64]struct{}{probeID: {}}, Change{})
	return nil
}
